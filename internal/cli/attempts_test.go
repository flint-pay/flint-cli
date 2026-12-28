package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// Count at the server. Wrapping RoundTrip alone misses net/http's internal
// retries. Prime the connection, lose the first write after reading its body,
// then give any resend a definite, fresh refusal.
func TestWriteAttemptsOnReusedConnection(t *testing.T) {
	for _, major := range []int{1, 2} {
		for _, tc := range []struct{ name, method, path, key, body string }{
			{"payment", "POST", "/v1/orders/ord_fixture/pay", "pay:fixture", `{"action":"pay"}`},
			{"empty", "DELETE", "/v1/customers/cus_fixture/addresses/addr_fixture", "delete:fixture", ""},
			{"bodyless post", "POST", "/v1/api-keys/key_fixture/revoke", "revoke:fixture", ""},
			{"keyless", "POST", "/v1/oauth/revoke", "", "token=fixture"},
		} {
			t.Run(fmt.Sprintf("HTTP%d/%s", major, tc.name), func(t *testing.T) {
				type connectionKey struct{}
				var writes atomic.Int32
				var prime atomic.Value
				server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					emptyPost := tc.method == "POST" && tc.body == "" && r.Method == "POST"
					if emptyPost {
						if r.Header.Get("Content-Length") != "0" || len(r.TransferEncoding) != 0 {
							t.Errorf("bodyless POST: headers=%v transfer=%v", r.Header, r.TransferEncoding)
						}
					} else if r.ProtoMajor != major {
						t.Errorf("negotiated %s", r.Proto)
					}
					if r.Method == "GET" {
						prime.Store(r.RemoteAddr)
						fmt.Fprint(w, `{"data":[]}`)
						return
					}
					body, err := io.ReadAll(r.Body)
					if err != nil || string(body) != tc.body || r.Method != tc.method || r.URL.Path != tc.path || r.Header.Get("Idempotency-Key") != tc.key {
						t.Errorf("changed request: %s %s %q %v", r.Method, r.URL, body, err)
					}
					if writes.Add(1) == 1 {
						if !emptyPost && r.RemoteAddr != prime.Load() {
							t.Error("first write did not reuse the primed connection")
						}
						conn := r.Context().Value(connectionKey{}).(net.Conn)
						if r.ProtoMajor == 2 {
							// GOAWAY with last stream ID 1 (the priming GET).
							// A rewindable stream 3 would be silently retried.
							_, err := conn.Write([]byte{0, 0, 8, 7, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0})
							if err != nil {
								t.Error(err)
							}
						}
						conn.Close()
						return
					}
					w.WriteHeader(http.StatusTooManyRequests)
					fmt.Fprint(w, refusal("RATE_LIMIT_EXCEEDED", "not_applied", "none"))
				}))
				server.Config.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
					return context.WithValue(ctx, connectionKey{}, c)
				}
				server.EnableHTTP2 = major == 2
				server.StartTLS()
				defer server.Close()
				app, _, _ := testApp(t, server.URL)
				app.HTTPClient = server.Client()
				if _, e := app.doRequest(t.Context(), server.URL, "", "GET", "/v1/orders", nil, "", false); e != nil {
					t.Fatal(e)
				}
				_, e := app.doRequestWithin(t.Context(), 10*time.Second, server.URL, "", tc.method, tc.path, []byte(tc.body), tc.key, false)
				want := int32(2)
				if tc.key == "" {
					want = 1
				}
				if e == nil || e.ExitCode != 7 || !e.unanswered || writes.Load() != want || e.idempotencyKey != tc.key || mcpObject(e.Details)["attempt_count"] != int(want) || (tc.key != "" && e.HTTPStatus != 429) {
					t.Fatalf("writes=%d want %d, failure=%+v", writes.Load(), want, e)
				}
			})
		}
	}
}

func TestOutcomeAcrossAttempts(t *testing.T) {
	for _, first := range []string{"lost", "refused", "confirmed"} {
		for _, last := range []string{"success", "fresh", "false", "TRUE", "duplicate", "comma", "replayed", "replayed unknown", "dial", "interrupt", "cut off"} {
			t.Run(first+"/"+last, func(t *testing.T) {
				app, _, _ := testApp(t, "")
				synctest.Test(t, func(t *testing.T) {
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					attempts := 0
					app.HTTPClient = &http.Client{Transport: listenRoundTripFunc(func(req *http.Request) (*http.Response, error) {
						attempts++
						if attempts == 1 {
							if last == "interrupt" {
								time.AfterFunc(time.Millisecond, cancel)
							}
							if first == "lost" {
								return nil, io.EOF
							}
							outcome := "unknown"
							if first == "confirmed" {
								outcome = "not_applied"
							}
							return outcomeResponse(503, "", refusal("CONFLICT", outcome, "same_request")), nil
						}
						switch last {
						case "success":
							return outcomeResponse(201, "", `{"data":{}}`), nil
						case "dial":
							return nil, &net.OpError{Op: "dial", Err: errors.New("offline")}
						case "cut off":
							return outcomeResponse(200, "", `{"data":`), nil
						}
						outcome := "not_applied"
						if last == "replayed unknown" {
							outcome = "unknown"
						}
						r := outcomeResponse(403, "", refusal("FORBIDDEN", outcome, "none"))
						switch last {
						case "replayed", "replayed unknown":
							r.Header.Set("Idempotency-Replayed", "true")
						case "false", "TRUE":
							r.Header.Set("Idempotency-Replayed", last)
						case "duplicate":
							r.Header.Add("Idempotency-Replayed", "true")
							r.Header.Add("Idempotency-Replayed", "true")
						case "comma":
							r.Header.Set("Idempotency-Replayed", "true, false")
						}
						return r, nil
					})}
					reply, e := app.doRequestWithin(ctx, 30*time.Second, "https://api.example.com", "", "POST", "/v1/refunds", []byte(`{}`), "saved-refund", false)
					if last == "success" {
						if e != nil || reply == nil {
							t.Fatal(e)
						}
						return
					}
					unknown := last != "replayed" && (first != "confirmed" || last == "replayed unknown" || last == "cut off")
					unanswered := unknown && (first == "lost" || last == "cut off")
					if e == nil || (e.ExitCode == 7) != unknown || e.unanswered != unanswered || e.idempotencyKey != "saved-refund" || (last == "interrupt" && attempts != 1) {
						t.Fatalf("attempts=%d want unknown=%t unanswered=%t: %+v", attempts, unknown, unanswered, e)
					}
					if !unknown && (last == "replayed" || last == "fresh") && e.ExitCode != ExitAuth {
						t.Fatal(e)
					}
					env := mcpCLIErrorEnvelope(e)
					if lookupPathValue(env, "cli.outcome") != e.outcome() || lookupPathValue(env, "cli.unanswered") != unanswered || lookupPathValue(env, "cli.exit_code") != e.ExitCode {
						t.Fatal(env)
					}
				})
			})
		}
	}
}

func TestOutcomeBeforeDispatchAndOnReads(t *testing.T) {
	for _, tc := range []struct {
		method, key string
		dispatched  bool
	}{
		{"POST", "bad\nkey", false},
		{"POST", "valid", true},
		{"GET", "", true},
		{"HEAD", "", true},
	} {
		t.Run(tc.method+"/"+tc.key, func(t *testing.T) {
			app, _, _ := testApp(t, "")
			synctest.Test(t, func(t *testing.T) {
				var called bool
				app.HTTPClient = &http.Client{Transport: listenRoundTripFunc(func(*http.Request) (*http.Response, error) {
					called = true
					if tc.method == "POST" {
						return nil, &net.OpError{Op: "dial", Err: errors.New("offline")}
					}
					return nil, io.EOF
				})}
				_, e := app.doRequest(t.Context(), "https://example.org", "", tc.method, "/v1/customers", nil, tc.key, false)
				if e == nil || e.ExitCode != 5 || e.outcome() != "not_applied" || e.unanswered || called != tc.dispatched || e.retryCommand != "" {
					t.Fatalf("dispatched=%t, error=%+v", called, e)
				}
			})
		})
	}
}

func TestRecoveryCommandProtectsSensitiveInputs(t *testing.T) {
	for _, tc := range []struct{ path, body string }{
		{"/v1/customer-sessions/refresh", `{"refresh_token":"private-fixture"}`},
		{"/v1/customers", `{"nested":{"verification_code":"private-fixture"}}`},
		{"/v1/onboarding/verify-email", `{"verification_code":"private-fixture"}`},
		{"/v1/future?token=private-fixture", `{"unknown":"private-fixture"}`},
		{"/v1/customers", `{"name":"private-fixture` + strings.Repeat("x", 8192) + `"}`},
	} {
		policy := terminalPolicy{opts: &Options{Live: true, Merchant: "mer_test", Sandbox: "test_fixture"}}
		command := policy.recoveryCommand("", "POST", tc.path, "--original", []byte(tc.body))
		if strings.Contains(command, "private-fixture") || !strings.HasSuffix(command, "--input -") || !strings.Contains(command, "'--idempotency-key=--original' --confirm --live --merchant mer_test --sandbox test_fixture") {
			t.Fatalf("unsafe replay of %s: %s", tc.path, command)
		}
	}
}

func TestUncertainConflictCannotChangeKey(t *testing.T) {
	app, out, _ := testApp(t, "https://example.org")
	writes := 0
	app.HTTPClient = &http.Client{Transport: listenRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v1/auth-context" {
			return outcomeResponse(200, "", exhaustiveAuthContextJSON("sandbox")), nil
		}
		if r.Method == "GET" {
			return outcomeResponse(200, "", `{"data":{"webhook_endpoint_id":"whep_test","version":2,"enabled_events":[]}}`), nil
		}
		writes++
		return outcomeResponse(409, "", `{"error":{"code":"VERSION_CONFLICT"}}`), nil
	})}
	exit, result := runJSON(t, app, out, "webhook-endpoints", "update", "whep_test", "--add-enabled-events", "refund.succeeded", "--idempotency-key", "array-edit")
	if exit != 7 || writes != 1 || lookupPathValue(result, "error.details.idempotency_key") != "array-edit" || lookupPathValue(result, "error.unanswered") != true {
		t.Fatalf("exit=%d writes=%d result=%v", exit, writes, result)
	}
}

func TestLocalFailureAfterLostWrite(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/oauth/token" {
			t.Error(r.URL.Path)
		}
		writeExchange(w, 1)
	}))
	defer server.Close()
	base := server.URL
	app := federationApp(t, base)
	writes := 0
	app.HTTPClient = &http.Client{Transport: listenRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		writes++
		t.Setenv("FLINT_WORKLOAD_IDENTITY_ID", "")
		return nil, io.EOF
	})}
	_, e := app.doRequest(t.Context(), base, workloadCredential, "POST", "/v1/customers", []byte("{}"), "saved-action", false)
	if e == nil || e.Code != "FEDERATION_SOURCE_UNAVAILABLE" || e.ExitCode != 7 || !e.unanswered || writes != 1 || e.idempotencyKey != "saved-action" {
		t.Fatalf("writes=%d error=%+v", writes, e)
	}
	envelope := mcpCLIErrorEnvelope(e)
	if lookupPathValue(envelope, "error.details.0.retry_command") != nil || lookupPathValue(envelope, "cli.retry_command") != e.retryCommand || !strings.Contains(e.retryCommand, "--idempotency-key saved-action") {
		t.Fatal(envelope)
	}
}

func TestAnsweredRefusalAdviceComesFirst(t *testing.T) {
	app, _, stderr := testApp(t, "")
	const step = "Use a valid credential."
	refused := fixtureRefusal("INVALID_CREDENTIAL", "unknown", "none")
	refused["remediation"].(map[string]any)["next_steps"] = step
	app.HTTPClient = &http.Client{Transport: listenRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		w.WriteHeader(401)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": refused})
		return w.Result(), nil
	})}
	_, e := app.doRequest(t.Context(), "https://example.org", "", "POST", "/v1/customers", []byte("{}"), "saved-action", false)
	if e == nil || e.ExitCode != 7 || e.unanswered {
		t.Fatal(e)
	}
	app.writeError(e, defaultOptions())
	text := stderr.String()
	env := terminalErrorEnvelope(t, e)
	if strings.Count(text, step) != 1 || !strings.HasPrefix(text, "Fixture refusal.") || strings.Index(text, step) >= strings.Index(text, "outcome is unknown") ||
		lookupPathValue(env, "error.remediation.next_steps") != step || lookupPathValue(env, "error.remediation.retry") != "none" || !strings.HasPrefix(fmt.Sprint(lookupPathValue(env, "error.message")), "Fixture refusal.") {
		t.Fatal(text, env)
	}
}

func TestRecoveryKeepsSecretOutputFlags(t *testing.T) {
	for _, session := range []bool{true, false} {
		for _, reveal := range []bool{true, false} {
			opts := Options{Reveal: reveal}
			want := "--reveal"
			if !reveal {
				opts.SecretsFile = "private.json"
				want = "--secrets-file private.json"
			}
			policy := terminalPolicy{opts: &opts, sessionToken: session}
			cmd := policy.recoveryCommand("", "POST", "/v1/api-keys", "save", []byte("{}"))
			if !strings.Contains(cmd, want) {
				t.Fatal(cmd)
			}
		}
	}
}
