package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// An access token's environment is invisible locally. Live OAuth tokens must
// get the same gates as live API keys, and tokens the API will not describe
// must not be treated as sandbox for sensitive writes.
func TestAccessTokenWritesUseIntrospectedOrUnverifiedEnvironment(t *testing.T) {
	createIntent := []string{"payment-intents", "create", "--idempotency-key", "saved-test-action-1", "--amount", "500", "--currency", "USD", "--payment-options", "card", "--output", "json"}
	for _, scenario := range []struct {
		name       string
		authStatus int
		authBody   string
		args       []string
		wantExit   int
		wantCode   string
		wantWrite  bool
	}{
		{"live oauth token needs --live", 200, `{"data":{"auth_type":"oauth","environment":"live","merchant_id":"mer_1","scopes":["payments.payment_intents.write"]}}`, createIntent, ExitAuth, "LIVE_ACKNOWLEDGEMENT_REQUIRED", false},
		{"live oauth token needs confirmation", 200, `{"data":{"auth_type":"oauth","environment":"live","merchant_id":"mer_1","scopes":["payments.payment_intents.write"]}}`, append(append([]string{}, createIntent...), "--live"), ExitConfirmation, "PRODUCTION_CONFIRMATION_REQUIRED", false},
		{"sandbox oauth token writes", 200, `{"data":{"auth_type":"oauth","environment":"sandbox","merchant_id":"mer_1","scopes":["payments.payment_intents.write"]}}`, createIntent, ExitOK, "", true},
		{"unverifiable token needs confirmation", 401, `{"error":{"type":"authentication_error","code":"UNAUTHORIZED","message":"no"}}`, append(append([]string{}, createIntent...), "--live"), ExitConfirmation, "UNVERIFIED_ENVIRONMENT_CONFIRMATION_REQUIRED", false},
		{"unverifiable token confirmed", 401, `{"error":{"type":"authentication_error","code":"UNAUTHORIZED","message":"no"}}`, append(append([]string{}, createIntent...), "--live", "--confirm"), ExitOK, "", true},
		{"unverifiable token ordinary write", 401, `{"error":{"type":"authentication_error","code":"UNAUTHORIZED","message":"no"}}`, []string{"customers", "create", "--email", "a@example.com", "--live", "--output", "json"}, ExitOK, "", true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			wrote := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.Header.Get("Authorization"); got != "Bearer partner_token" {
					t.Errorf("Authorization = %q", got)
				}
				if r.URL.Path == "/v1/auth-context" {
					w.WriteHeader(scenario.authStatus)
					fmt.Fprint(w, scenario.authBody)
					return
				}
				if r.Method == http.MethodPost {
					wrote = true
				}
				w.WriteHeader(http.StatusCreated)
				fmt.Fprint(w, `{"data":{"id":"x"}}`)
			}))
			defer server.Close()
			app, out, _ := testApp(t, server.URL)
			t.Setenv("FLINT_ACCESS_TOKEN", "partner_token")
			t.Setenv("FLINT_API_KEY", "")
			app.LoadCredential = func(string) (string, error) { t.Error("unexpected keychain lookup"); return "", nil }
			exit := app.Run(scenario.args)
			if exit != scenario.wantExit {
				t.Fatalf("exit=%d want %d: %s", exit, scenario.wantExit, out)
			}
			if wrote != scenario.wantWrite {
				t.Fatalf("write sent=%v want %v", wrote, scenario.wantWrite)
			}
			if scenario.wantCode != "" {
				var envelope struct {
					Error struct{ Code string } `json:"error"`
				}
				if err := json.Unmarshal([]byte(strings.TrimSpace(out.String())), &envelope); err != nil || envelope.Error.Code != scenario.wantCode {
					t.Fatalf("code=%q want %q: %s", envelope.Error.Code, scenario.wantCode, out)
				}
			}
		})
	}
}

func TestLiveAcknowledgementBeforeResourceRequests(t *testing.T) {
	for _, tc := range []struct {
		name, key, token string
		args             []string
		unverified       bool
	}{
		{"api key", "flint_live_fixture", "", []string{"orders", "list"}, false},
		{"login", "", "fcat_fixture", []string{"orders", "list"}, false},
		{"workload", "", "fwat_fixture", []string{"api", "GET", "/v1/orders"}, false},
		{"partner", "", "fpat_fixture", []string{"orders", "list", "--merchant", "mer_target", "--sandbox", "test_target"}, true},
		{"customer", "", "flint_cses_fixture", []string{"me", "orders", "list"}, true},
		{"checkout", "", "ckat_v1.fixture", []string{"api", "GET", "/v1/orders/ord_fixture"}, true},
		{"opaque", "", "future_token", []string{"api", "GET", "/v1/unknown-fixture"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, out, _ := testApp(t, "http://127.0.0.1:1")
			t.Setenv("FLINT_API_KEY", tc.key)
			t.Setenv("FLINT_ACCESS_TOKEN", tc.token)
			t.Setenv("FLINT_LIVE", "true")
			calls := 0
			app.HTTPClient = &http.Client{Transport: listenRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				if !tc.unverified && r.URL.Path == "/v1/auth-context" {
					return outcomeResponse(200, "req_auth", authContextJSON("live")), nil
				}
				calls++
				return outcomeResponse(200, "req_target", `{"data":[]}`), nil
			})}
			exit, body := runJSON(t, app, out, tc.args...)
			if exit != ExitAuth || lookupPathValue(body, "error.code") != "LIVE_ACKNOWLEDGEMENT_REQUIRED" || !strings.Contains(out.String(), "--live") || calls != 0 || tc.unverified && !strings.Contains(out.String(), "can't tell") {
				t.Fatalf("exit=%d requests=%d %s", exit, calls, out)
			}
			exit, _ = runJSON(t, app, out, append(tc.args, "--live")...)
			if exit != ExitOK || calls != 1 {
				t.Fatalf("exit=%d requests=%d %s", exit, calls, out)
			}
		})
	}
}

func TestLivePreviewChecksAccessBeforePaymentLookup(t *testing.T) {
	app, out, _ := testApp(t, "http://127.0.0.1:1")
	t.Setenv("FLINT_API_KEY", "flint_live_fixture")
	app.HTTPClient = &http.Client{Transport: listenRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/v1/auth-context" {
			t.Errorf("preview sent %s before live acknowledgement", r.URL.Path)
		}
		return outcomeResponse(200, "req_auth", authContextJSON("live")), nil
	})}
	exit, body := runJSON(t, app, out, "orders", "pay", "ord_fixture", "--payment-source-token", "pm_fixture", "--idempotency-key", "saved-action", "--preview")
	if exit != ExitAuth || lookupPathValue(body, "error.code") != "LIVE_ACKNOWLEDGEMENT_REQUIRED" {
		t.Fatalf("exit=%d %s", exit, out)
	}
}

func TestLiveInitNextSteps(t *testing.T) {
	app, out, _ := testApp(t, "http://127.0.0.1:1")
	t.Setenv("FLINT_API_KEY", "flint_live_fixture")
	app.HTTPClient = &http.Client{Transport: listenRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/v1/auth-context" {
			t.Fatalf("unexpected request: %s", r.URL.Path)
		}
		return outcomeResponse(200, "req_auth", authContextJSON("live")), nil
	})}
	exit, body := runJSON(t, app, out, "init", "--live")
	steps, _ := lookupPathValue(body, "data.next_steps").([]any)
	if exit != ExitOK || len(steps) != 3 {
		t.Fatalf("exit=%d %s", exit, out)
	}
	inputs := strings.NewReplacer(
		"order.json", `{"line_items":[{"type":"custom","name":"T-shirt","quantity":1,"unit_price_money":{"amount":2500,"currency":"USD"},"fulfillment":{"requirement":"none"}}]}`,
		`"$IDEMPOTENCY_KEY"`, "saved-payment-key",
	)
	for _, step := range steps {
		command, _ := lookupPathValue(step, "command").(string)
		if !strings.HasSuffix(command, " --live") {
			t.Fatalf("missing --live in %q", command)
		}
		args := strings.Fields(inputs.Replace(command))[1:]
		if exit, _ := runJSON(t, app, out, append(args, "--dry-run=client")...); exit != ExitOK {
			t.Fatalf("%s: exit=%d %s", command, exit, out)
		}
	}
}

func TestLiveCredentialAllowsDiagnosticsAndOfflineCommands(t *testing.T) {
	app, out, _ := testApp(t, "http://127.0.0.1:1")
	t.Setenv("FLINT_API_KEY", "flint_live_fixture")
	app.HTTPClient = &http.Client{Transport: listenRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v1/openapi.json":
			resp := outcomeResponse(200, "req_schema", "{}")
			resp.Header.Set("Flint-Version", "2026-02-01")
			return resp, nil
		case "/v1/auth-context":
			return outcomeResponse(200, "req_auth", authContextJSON("live")), nil
		default:
			t.Fatalf("unexpected request: %s", r.URL.Path)
			return nil, nil
		}
	})}
	if exit, _ := runJSON(t, app, out, "doctor"); exit != ExitOK {
		t.Fatalf("exit=%d %s", exit, out)
	}
	app.HTTPClient = &http.Client{Transport: listenRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("offline command sent %s", r.URL.Path)
		return nil, nil
	})}
	for _, args := range [][]string{{"version"}, {"customers", "create", "--email", "buyer@example.com", "--dry-run=client"}, {"history"}} {
		if exit, _ := runJSON(t, app, out, args...); exit != ExitOK {
			t.Fatalf("%v exit=%d %s", args, exit, out)
		}
	}
}
