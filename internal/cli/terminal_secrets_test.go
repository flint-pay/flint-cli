package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func secretTestApp(t *testing.T, reply func(*http.Request) *http.Response) (*App, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	app, out, stderr := testApp(t, "http://127.0.0.1:1")
	app.HTTPClient = &http.Client{Transport: listenRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v1/auth-context" {
			return outcomeResponse(200, "req_auth", authContextJSON("sandbox")), nil
		}
		return reply(r), nil
	})}
	return app, out, stderr
}

func keyArgs(flags ...string) []string {
	return append([]string{"api-keys", "create", "--name", "example", "--access", "read_only", "--confirm", "--idempotency-key", "same-action"}, flags...)
}

const issuedKey = "key_one_time_fixture"
const keyReply = `{"data":{"api_key_id":"key_fixture","secret_key":"` + issuedKey + `","echo":"copy of ` + issuedKey + `","other_id":"` + issuedKey + `","future_token":"opaque-new-field"},"meta":{"trace_id":"` + issuedKey + `"}}`

func TestTerminalSecretsOutputAndReplay(t *testing.T) {
	for _, flags := range [][]string{
		{}, {"-o", "json", "--debug"}, {"--jq", ".data.secret_key"}, {"--select", "secret_key,api_key_id", "-o", "json"}, {"--field", "api_key_id", "--quiet"},
	} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			app, out, stderr := secretTestApp(t, func(r *http.Request) *http.Response {
				if r.Header.Get("Idempotency-Key") != "same-action" {
					t.Error("missing replay key")
				}
				return outcomeResponse(200, "req_key", keyReply)
			})
			for i := 1; i <= 2; i++ {
				if exit := app.Run(keyArgs(flags...)); exit != 0 {
					t.Fatalf("exit %d: %s %s", exit, out, stderr)
				}
				files, _ := filepath.Glob(filepath.Join(app.ConfigDir, "secrets", "*.json"))
				if len(files) != i {
					t.Fatalf("expected %d saved results, got %d", i, len(files))
				}
				for _, path := range files {
					var record secretRecord
					raw, err := os.ReadFile(path)
					if err != nil || json.Unmarshal(raw, &record) != nil || record.Operation != "createAPIKey" || record.ResourceID != "key_fixture" || record.CreatedAt.IsZero() || len(record.Fields) != 1 || record.Fields["/data/secret_key"] != issuedKey || !strings.Contains(stderr.String(), path) {
						t.Fatalf("unexpected handoff: %s %v %s", raw, err, stderr)
					}
					for name, perm := range map[string]os.FileMode{path: 0600, filepath.Dir(path): 0700} {
						if info, err := os.Stat(name); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != perm {
							t.Errorf("permissions for %s", name)
						}
					}
				}
			}
			history, _ := os.ReadFile(filepath.Join(app.ConfigDir, "history.json"))
			if strings.Contains(out.String()+stderr.String()+string(history), issuedKey) || strings.Contains(out.String()+stderr.String(), "opaque-new-field") || !strings.Contains(out.String(), mcpRedacted) && !containsString(flags, "--field") {
				t.Fatalf("unsafe output: %s %s %s", out, stderr, history)
			}
		})
	}
}

func TestTerminalSecretFieldPreflight(t *testing.T) {
	app, out, stderr := testApp(t, "http://127.0.0.1:1")
	app.HTTPClient = &http.Client{Transport: listenRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("preflight sent %s", r.URL.Path)
		return nil, nil
	})}
	for _, args := range [][]string{
		keyArgs("--field", "secret_key"),
		{"api", "post", "/v1/gift-cards", "--field", "code"},
		{"api", "get", "/v1/future", "--field", "new.refresh_token"},
		{"api", "get", "/v1/files/file_test", "--field", "upload.url"},
		{"license-keys", "rotate-key", "lk_fixture", "--field", "key"},
	} {
		out.Reset()
		stderr.Reset()
		if exit := app.Run(args); exit != ExitUsage || !strings.Contains(stderr.String(), "--reveal") || out.Len() != 0 {
			t.Errorf("%v: %d %s %s", args, exit, out, stderr)
		}
	}
}

func TestTerminalExplicitSecrets(t *testing.T) {
	app, out, stderr := secretTestApp(t, func(r *http.Request) *http.Response { return outcomeResponse(200, "req_key", keyReply) })
	if exit := app.Run(keyArgs("--reveal", "--field", "secret_key")); exit != 0 || out.String() != issuedKey+"\n" || stderr.Len() != 0 {
		t.Fatalf("reveal: %d %s %s", exit, out, stderr)
	}
	history, _ := os.ReadFile(filepath.Join(app.ConfigDir, "history.json"))
	if bytes.Contains(history, []byte(issuedKey)) {
		t.Error("history contains a revealed key")
	}
	out.Reset()
	path := filepath.Join(t.TempDir(), "handoff.json")
	if exit := app.Run(keyArgs("--secrets-file", path, "--jq", ".data.future_token")); exit != 0 || !strings.Contains(out.String(), mcpRedacted) {
		t.Fatalf("file: %d %s %s", exit, out, stderr)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(raw, []byte(issuedKey)) || !bytes.Contains(raw, []byte("opaque-new-field")) {
		t.Errorf("explicit file: %s %v", raw, err)
	}
	if _, err := os.Stat(filepath.Join(app.ConfigDir, "secrets")); !os.IsNotExist(err) {
		t.Errorf("unexpected automatic file")
	}
}

func TestTerminalSecretsRefusedOrOmitted(t *testing.T) {
	for _, status := range []int{400, 200} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			app, out, stderr := secretTestApp(t, func(r *http.Request) *http.Response {
				reply := `{"data":{"api_key_id":"key_replayed","secret_key":null}}`
				if status == 400 {
					reply = `{"error":{"type":"invalid_request_error","code":"REJECTED","message":"invalid opaque-secret","details":[{"future_token":"opaque-secret"}],"remediation":{"next_actions":[{"reason_message":"copy opaque-secret"}]}}}`
				}
				return outcomeResponse(status, "req_response", reply)
			})
			for _, output := range []string{"human", "json"} {
				path := filepath.Join(t.TempDir(), "new.json")
				exit := app.Run(keyArgs("--secrets-file", path, "--output", output, "--debug"))
				if (status == 200) != (exit == 0) || strings.Contains(out.String()+stderr.String(), "opaque-secret") {
					t.Fatalf("exit=%d %s %s", exit, out, stderr)
				}
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("left behind %s", path)
				}
			}
		})
	}
}

func TestTerminalSecretsDestinationSafety(t *testing.T) {
	app, out, stderr := secretTestApp(t, func(*http.Request) *http.Response { t.Fatal("sent after failed preflight"); return nil })
	dir := t.TempDir()
	file := filepath.Join(dir, "existing")
	if err := os.WriteFile(file, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	destinations := []string{file, filepath.Join(dir, "missing", "result.json")}
	if err := os.Symlink(file, filepath.Join(dir, "link")); err == nil {
		destinations = append(destinations, filepath.Join(dir, "link"))
	}
	for _, path := range destinations {
		if exit := app.Run(keyArgs("--secrets-file", path)); exit != ExitAuth {
			t.Errorf("exit=%d %s %s", exit, out, stderr)
		}
	}
	if data, _ := os.ReadFile(file); string(data) != "original" {
		t.Error("overwrote destination")
	}
	if runtime.GOOS != "windows" {
		state := filepath.Join(app.ConfigDir, "secrets")
		if err := os.Mkdir(state, 0500); err != nil {
			t.Fatal(err)
		}
		if exit := app.Run(keyArgs()); exit != ExitAuth {
			t.Fatalf("read-only state exit=%d", exit)
		}
	}
}

func TestTerminalSecretsConcurrentReservation(t *testing.T) {
	var calls atomic.Int32
	reply := func(*http.Request) *http.Response {
		calls.Add(1)
		return outcomeResponse(200, "req_key", keyReply)
	}
	first, _, _ := secretTestApp(t, reply)
	second, _, _ := secretTestApp(t, reply)
	path := filepath.Join(t.TempDir(), "one.json")
	var wg sync.WaitGroup
	for _, app := range []*App{first, second} {
		wg.Go(func() { app.Run(keyArgs("--secrets-file", path)) })
	}
	wg.Wait()
	raw, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(raw, []byte(issuedKey)) || calls.Load() != 1 {
		t.Errorf("calls=%d file=%s err=%v", calls.Load(), raw, err)
	}
}

func TestTerminalSecretsInterruptedAndFailedWrite(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	app, out, stderr := secretTestApp(t, func(r *http.Request) *http.Response {
		cancel()
		if r.Context().Err() != nil {
			t.Error("interrupted response read")
		}
		return outcomeResponse(200, "req_key", keyReply)
	})
	app.Context = ctx
	path := filepath.Join(t.TempDir(), "secret.json")
	app.credentialStore = "original"
	app.Run(keyArgs("--secrets-file", path))
	if app.credentialStore != "original" || app.Context != ctx {
		t.Fatal("interrupted output changed the caller's state")
	}
	if raw, err := os.ReadFile(path); err != nil || !bytes.Contains(raw, []byte(issuedKey)) || strings.Contains(out.String()+stderr.String(), issuedKey) {
		t.Errorf("interrupted save: %v %s %s", err, out, stderr)
	}
	target, err := app.reserveSecrets(filepath.Join(t.TempDir(), "broken"))
	if err != nil {
		t.Fatal(err)
	}
	defer target.close()
	_ = target.file.Close() // Force a post-response I/O error independent of platform.
	var result any
	if err := json.Unmarshal([]byte(keyReply), &result); err != nil {
		t.Fatal(err)
	}
	masked := app.terminalResponse(&Command{OperationID: "createAPIKey"}, Options{secrets: target}, result)
	if lookupPathValue(masked, "data.secret_key") != mcpRedacted || !strings.Contains(stderr.String(), issuedKey) || !strings.Contains(stderr.String(), "could not save") || strings.Contains(stderr.String(), "opaque-new-field") {
		t.Errorf("incorrect emergency handoff: %s", stderr)
	}
}

func TestTerminalSecretsStream(t *testing.T) {
	const private = "opaque-stream-fixture"
	app, out, stderr := secretTestApp(t, func(r *http.Request) *http.Response {
		next := ""
		if r.URL.Query().Get("page_token") == "" {
			next = "second"
		}
		return outcomeResponse(200, "req_page", fmt.Sprintf(`{"data":[{"customer_id":"cus_fixture","future_secret":%q}],"next_page_token":%q}`, private, next))
	})
	for _, args := range [][]string{
		{"customers", "list", "--all", "-o", "json"},
		{"customers", "list", "--all", "-o", "ndjson"},
		{"api", "GET", "/v1/future", "--paginate"},
	} {
		out.Reset()
		if exit := app.Run(args); exit != 0 || strings.Count(out.String(), mcpRedacted) != 2 || strings.Contains(out.String()+stderr.String(), private) {
			t.Errorf("%v: %d %s %s", args, exit, out, stderr)
		}
	}
	for _, output := range []string{"human", "ndjson", "json"} {
		out.Reset()
		opts := defaultOptions()
		opts.Output = output
		event := listenEventFrame("whev_fixture", "customer.created", `{"data":{"future_token":"`+private+`"}}`)
		if e := app.consumeListenStream(t.Context(), strings.NewReader(event), opts, "", listenDeliverySource{}, &listenStreamState{}); e != nil || !strings.Contains(out.String(), mcpRedacted) || strings.Contains(out.String(), private) {
			t.Errorf("listen %v: %s %s", e, out, stderr)
		}
	}
}

func TestTerminalSecretsFollow(t *testing.T) {
	base := time.Now().UTC().Truncate(time.Second)
	app, out, stderr := secretTestApp(t, func(r *http.Request) *http.Response {
		response := outcomeResponse(200, "req_log", fmt.Sprintf(`{"data":[{"api_request_log_id":"rlog_fixture","created_at":%q,"future_token":"opaque-follow","error_summary":"opaque-follow"}]}`, base.Format(time.RFC3339)))
		response.Header.Set("Date", base.Format(http.TimeFormat))
		return response
	})
	for _, output := range []string{"human", "ndjson", "json"} {
		out.Reset()
		fakeFollowClock(app, base, 1)
		if exit := app.Run([]string{"api-request-logs", "list", "--created-after", base.Add(-time.Minute).Format(time.RFC3339), "--follow", "--max-events", "1", "-o", output}); exit != 0 || strings.Contains(out.String()+stderr.String(), "opaque-follow") || !strings.Contains(out.String(), mcpRedacted) {
			t.Errorf("follow %d %s %s", exit, out, stderr)
		}
	}
}

func TestTerminalSecretShareableLinks(t *testing.T) {
	const link = "https://example.com/pay?token=public-link"
	for _, tc := range []struct {
		field string
		args  []string
	}{
		{"url", []string{"checkout-sessions", "create", "--quick-pay-name", "Fixture", "--amount", "1000", "--currency", "USD"}},
		{"public_url", []string{"invoices", "create", "--order-id", "ord_fixture", "--idempotency-key", "invoice-test"}},
		{"url", []string{"orders", "access-links", "create", "ord_fixture"}},
	} {
		t.Run(strings.Join(tc.args[:2], "."), func(t *testing.T) {
			app, out, stderr := secretTestApp(t, func(*http.Request) *http.Response {
				return outcomeResponse(200, "req_link", fmt.Sprintf(`{"data":{%q:%q,"future_token":"private-value"}}`, tc.field, link))
			})
			for _, flags := range [][]string{nil, {"-o", "json"}, {"--select", tc.field, "-o", "json"}, {"--field", tc.field}, {"--jq", ".data." + tc.field}} {
				out.Reset()
				if exit := app.Run(append(tc.args, flags...)); exit != 0 || !strings.Contains(out.String(), link) || strings.Contains(out.String()+stderr.String(), "private-value") {
					t.Errorf("%v exit=%d: %s %s", flags, exit, out, stderr)
				}
			}
		})
	}
}

func TestTerminalSecretLicenseReveal(t *testing.T) {
	app, out, stderr := secretTestApp(t, func(*http.Request) *http.Response {
		return outcomeResponse(200, "req_license", `{"data":{"key":"`+testLicenseValue+`","future_secret":"fixture-hidden"}}`)
	})
	for _, args := range [][]string{{"license-keys", "reveal", "lk_fixture", "--confirm"}, {"license-keys", "rotate-key", "lk_fixture", "--confirm", "--idempotency-key", "rotate-fixture"}} {
		out.Reset()
		if exit := app.Run(args); exit != 0 || strings.Contains(out.String(), testLicenseValue) != (args[1] == "reveal") || strings.Contains(out.String()+stderr.String(), "fixture-hidden") {
			t.Errorf("exit=%d: %s %s", exit, out, stderr)
		}
	}
}

func TestSessionRefreshNeedsLiveAcknowledgement(t *testing.T) {
	calls := 0
	app, out, stderr := secretTestApp(t, func(r *http.Request) *http.Response {
		calls++
		if r.Header.Get("Authorization") != "" || r.URL.Path != "/v1/customer-sessions/refresh" {
			t.Errorf("unexpected request to %s", r.URL.Path)
		}
		return outcomeResponse(200, "req_session", `{"data":{"secret":"session-fixture"}}`)
	})
	t.Setenv("FLINT_API_KEY", "")
	for i, args := range [][]string{{"customer-sessions", "refresh"}, {"api", "POST", "/v1/customer-sessions/refresh"}} {
		args = append(args, "--idempotency-key", "refresh-fixture", "--input", `{"refresh_token":"refresh-fixture"}`)
		if exit, body := runJSON(t, app, out, args...); exit != ExitAuth || lookupPathValue(body, "error.code") != "LIVE_ACKNOWLEDGEMENT_REQUIRED" || calls != i {
			t.Errorf("missing acknowledgement: %d %s %s", exit, out, stderr)
		}
		if exit, body := runJSON(t, app, out, append(args, "--live")...); exit != 0 || lookupPathValue(body, "data.secret") != mcpRedacted || calls != i+1 {
			t.Errorf("with --live: %d %s %s", exit, out, stderr)
		}
	}
}

func TestTerminalSecretRequestEcho(t *testing.T) {
	for _, format := range []string{"human", "json"} {
		app, out, stderr := secretTestApp(t, func(*http.Request) *http.Response {
			return outcomeResponse(400, "req_invalid", `{"error":{"code":"REJECTED","message":"invalid `+testLicenseValue+`","remediation":{"next_steps":"replace `+testLicenseValue+`"}}}`)
		})
		args := []string{"license-keys", "validate", "--key", testLicenseValue, "--product-ids", testLicenseProduct, "-o", format, "--debug"}
		if exit := app.Run(args); exit != ExitUnknown || strings.Contains(out.String()+stderr.String(), testLicenseValue) || !strings.Contains(out.String()+stderr.String(), mcpRedacted) {
			t.Fatalf("echoed request in %s: %d %s %s", format, exit, out, stderr)
		}
	}
}

func TestTerminalSecretListLinks(t *testing.T) {
	const link = "https://example.com/checkout?token=shareable"
	app, out, stderr := secretTestApp(t, func(r *http.Request) *http.Response {
		return outcomeResponse(200, "req_links", `{"data":[{"checkout_session_id":"cs_fixture","url":"`+link+`","future_api_key":"hidden-fixture"}]}`)
	})
	for _, args := range [][]string{{"checkout-sessions", "list", "--output", "ndjson"}, {"checkout-sessions", "list", "--all", "--field", "url"}} {
		out.Reset()
		if exit := app.Run(args); exit != 0 || !strings.Contains(out.String(), link) || strings.Contains(out.String()+stderr.String(), "hidden-fixture") {
			t.Errorf("exit=%d: %s %s", exit, out, stderr)
		}
	}
}

func TestTerminalSecretRefusalRemovesReservation(t *testing.T) {
	app, out, stderr := secretTestApp(t, func(*http.Request) *http.Response {
		t.Fatal("sent a refused request")
		return nil
	})
	t.Setenv("FLINT_API_KEY", "")
	path := filepath.Join(t.TempDir(), "session.json")
	if exit := app.Run([]string{"customer-sessions", "refresh", "--input", `{"refresh_token":"refresh-fixture"}`, "--idempotency-key", "fixture", "--secrets-file", path}); exit != ExitAuth || !strings.Contains(stderr.String(), "--live") {
		t.Fatalf("exit=%d: %s %s", exit, out, stderr)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("refused request left a file: %v", err)
	}
}

func TestTerminalSecretHandoffInCI(t *testing.T) {
	for _, name := range []string{"CI", "FLINT_CLI_CONTAINER"} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			app, out, stderr := secretTestApp(t, func(*http.Request) *http.Response {
				calls++
				return outcomeResponse(200, "req_demo", `{"data":{"demo_session_id":"demo_fixture","api_key":{"secret_key":"`+issuedKey+`"}}}`)
			})
			t.Setenv(name, "true")
			args := []string{"demo-sessions", "create"}
			if exit := app.Run(args); exit != ExitAuth || calls != 0 || !strings.Contains(stderr.String(), "--secrets-file") || !strings.Contains(stderr.String(), "--reveal") {
				t.Fatalf("default exit=%d calls=%d %s", exit, calls, stderr)
			}
			path := filepath.Join(t.TempDir(), "demo.json")
			if exit := app.Run(append(args, "--secrets-file", path)); exit != 0 || calls != 1 || strings.Contains(out.String()+stderr.String(), issuedKey) {
				t.Fatalf("explicit exit=%d calls=%d %s", exit, calls, stderr)
			}
			if raw, err := os.ReadFile(path); err != nil || !bytes.Contains(raw, []byte(issuedKey)) {
				t.Fatalf("missing demo key: %v", err)
			}
			if exit := app.Run(append(args, "--reveal")); exit != 0 || calls != 2 || !strings.Contains(out.String(), issuedKey) {
				t.Fatalf("reveal exit=%d calls=%d %s", exit, calls, stderr)
			}
		})
	}
}

func TestTerminalSecretLinkedConfig(t *testing.T) {
	app, _, stderr := secretTestApp(t, func(*http.Request) *http.Response { return outcomeResponse(200, "req_key", keyReply) })
	home := t.TempDir()
	app.ConfigDir = filepath.Join(home, "linked")
	if err := os.Symlink(t.TempDir(), app.ConfigDir); err != nil {
		t.Skip("symlinks unavailable")
	}
	if exit := app.Run(keyArgs()); exit != 0 || !strings.Contains(stderr.String(), "saved secrets") {
		t.Fatalf("linked config: %d %s", exit, stderr)
	}
	app.ConfigDir = t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(app.ConfigDir, "secrets")); err != nil {
		t.Fatal(err)
	}
	if exit := app.Run(keyArgs()); exit != ExitAuth {
		t.Errorf("linked secret directory exit=%d", exit)
	}
}

func TestTerminalSecretConditionalIssuance(t *testing.T) {
	const card = "gc_fixture_card"
	refund := `{"data":{"refund_id":"ref_fixture","tender_allocations":[{"gift_card_id":"` + card + `"}]`
	body := refund + "}}"
	app, out, stderr := secretTestApp(t, func(*http.Request) *http.Response { return outcomeResponse(200, "req_refund", body) })
	// An ordinary file blocks creation of the automatic directory on every OS.
	if err := os.WriteFile(filepath.Join(app.ConfigDir, "secrets"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"refunds", "create", "--order-id", "ord_fixture", "--refund-type", "full", "--confirm", "--idempotency-key", "refund-fixture", "--field", "tender_allocations.0.gift_card_id"}
	if exit := app.Run(args); exit != 0 || out.String() != card+"\n" || stderr.Len() != 0 {
		t.Fatalf("no code: %d %s %s", exit, out, stderr)
	}
	out.Reset()
	body = refund + `,"gift_card_codes":[{"gift_card_id":"` + card + `","code":"private-fixture"}]}}`
	if exit := app.Run(args); exit != 0 || out.String() != card+"\n" || !strings.Contains(stderr.String(), "private-fixture") || !strings.Contains(stderr.String(), "could not save") {
		t.Fatalf("conditional code: %d %s %s", exit, out, stderr)
	}
}

func TestTerminalSecretReadDoesNotReserve(t *testing.T) {
	app, out, stderr := secretTestApp(t, func(*http.Request) *http.Response {
		return outcomeResponse(200, "req_read", `{"data":[{"tax_calculation_callback_id":"tcb_fixture","secret":"read-fixture"}]}`)
	})
	t.Setenv("CI", "true")
	for _, flags := range [][]string{nil, {"--secrets-file", filepath.Join(t.TempDir(), "missing", "never.json")}} {
		exit, body := runJSON(t, app, out, append([]string{"tax-calculation-callbacks", "list"}, flags...)...)
		if exit != 0 || lookupPathValue(body, "data.0.secret") != mcpRedacted || stderr.Len() != 0 {
			t.Fatalf("read exit=%d %s %s", exit, out, stderr)
		}
	}
	if _, err := os.Stat(filepath.Join(app.ConfigDir, "secrets")); !os.IsNotExist(err) {
		t.Error("read reserved a file")
	}
}

func TestTerminalSecretUnknownRawWrite(t *testing.T) {
	app, out, stderr := secretTestApp(t, func(r *http.Request) *http.Response {
		if r.URL.Query().Get("token") != "private-query" {
			t.Error("query not sent")
		}
		return outcomeResponse(200, "req_raw", `{"data":{"signing_secret":"hidden-fixture","refresh_token":"refresh-fixture"}}`)
	})
	args := []string{"api", "POST", "/v1/new-route?token=private-query", "--confirm", "--debug", "-o", "json"}
	if exit := app.Run(args); exit != 0 || strings.Contains(out.String()+stderr.String(), "private-query") || strings.Contains(out.String()+stderr.String(), "hidden-fixture") || strings.Count(out.String(), mcpRedacted) != 2 {
		t.Fatalf("raw exit=%d %s %s", exit, out, stderr)
	}
	files, _ := filepath.Glob(filepath.Join(app.ConfigDir, "secrets", "*.json"))
	if len(files) != 1 || !strings.Contains(stderr.String(), files[0]) {
		t.Fatalf("missing saved path: %s", stderr)
	}
	if b, err := os.ReadFile(files[0]); err != nil || !bytes.Contains(b, []byte("hidden-fixture")) || !bytes.Contains(b, []byte("refresh-fixture")) {
		t.Error("missing raw credentials")
	}
	app.ConfigDir = t.TempDir()
	if err := os.WriteFile(filepath.Join(app.ConfigDir, "secrets"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if exit := app.Run(args); exit != 0 || !strings.Contains(stderr.String(), "hidden-fixture") || !strings.Contains(stderr.String(), "refresh-fixture") {
		t.Fatalf("missing emergency values: %d %s", exit, stderr)
	}
}

func TestTerminalSecretAppliedWriteErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.json")
	app, out, stderr := secretTestApp(t, func(*http.Request) *http.Response {
		// Move the directory entry after reservation. The open descriptor
		// alone cannot deliver the file at the requested path.
		if err := os.Rename(path, path+".moved"); err != nil {
			t.Skip("cannot move open file on this platform")
		}
		return outcomeResponse(200, "req_key", keyReply)
	})
	if exit := app.Run(keyArgs("--secrets-file", path)); exit == 0 || exit == ExitUsage || !strings.Contains(stderr.String(), "request succeeded") || !strings.Contains(stderr.String(), "Do not send it again") || !strings.Contains(stderr.String(), issuedKey) {
		t.Fatalf("write exit=%d %s %s", exit, out, stderr)
	}
}

func TestTerminalSecretAppliedWriteField(t *testing.T) {
	app, out, stderr := secretTestApp(t, func(*http.Request) *http.Response {
		return outcomeResponse(200, "req_key", `{"data":{"api_key_id":"key_fixture","name":"whsec_synthetic_credential"}}`)
	})
	if exit := app.Run(keyArgs("--field", "name")); exit == 0 || exit == ExitUsage || out.Len() != 0 || !strings.Contains(stderr.String(), "request succeeded") {
		t.Fatalf("field exit=%d %s %s", exit, out, stderr)
	}
}

func TestTerminalSecretSigningCommand(t *testing.T) {
	app, out, stderr := secretTestApp(t, func(*http.Request) *http.Response {
		return outcomeResponse(200, "req_sign", `{"data":{"body":"signed-fixture","headers":{"Authorization":"private-fixture"},"future_token":"hidden-fixture"}}`)
	})
	args := []string{"webhook-endpoints", "sign-delivery", "whep_fixture", "--webhook-event-id", "whev_fixture"}
	if exit, body := runJSON(t, app, out, args...); exit != 0 || lookupPathValue(body, "data.body") != "signed-fixture" || lookupPathValue(body, "data.headers.Authorization") != "private-fixture" || lookupPathValue(body, "data.future_token") != mcpRedacted {
		t.Fatalf("sign exit=%d %s %s", exit, out, stderr)
	}
	if exit, body := runJSON(t, app, out, append(args, "--field", "headers")...); exit != 0 || body["Authorization"] != "private-fixture" {
		t.Fatalf("headers exit=%d %s %s", exit, out, stderr)
	}
}

func TestTerminalSecretMessageAndPublicFields(t *testing.T) {
	for _, operation := range []string{"createMerchantAccountSession", "createReaderConnectionSession"} {
		inner := map[string]any{"components": []any{"balances"}, "location_id": "loc_fixture", "launch_token_expires_at": "2027-01-01T00:00:00Z", "client_secret": "private-fixture"}
		data := copyMap(inner)
		delete(data, "client_secret")
		data["client_session"] = map[string]any{"stripe": inner}
		data["private-fixture-label"] = "copied private-fixture"
		got, _ := maskResponse(operation, map[string]any{"data": data}, true)
		result := mcpObject(resourceRoot(got))
		if result["private-fixture-label"] != "copied "+mcpRedacted || result["location_id"] != inner["location_id"] || result["launch_token_expires_at"] != inner["launch_token_expires_at"] || fmt.Sprint(result["components"]) != "[balances]" {
			t.Errorf("public fields changed: %v", result)
		}
	}
	result := maskAPIError(map[string]any{"error": map[string]any{"message": "Replace whsec_fixture and try again."}}, nil, "", nil)
	if got := lookupPathValue(result, "error.message"); got != "Replace "+mcpRedacted+" and try again." {
		t.Errorf("message: %v", got)
	}
}

func TestMCPSecretRefundHistory(t *testing.T) {
	app, _, _ := secretTestApp(t, func(*http.Request) *http.Response {
		return outcomeResponse(200, "req_refund", `{"data":{"refund_id":"ref_fixture","gift_card_codes":[{"gift_card_id":"gc_new","code":"gc_private_code"}]}}`)
	})
	result := mcpCall(t, app, defaultOptions(), "flint_write", map[string]any{
		"operation": "refunds.create", "confirm": true, "idempotency_key": "fixture",
		"arguments": map[string]any{"order_id": "ord_fixture", "refund_type": "full"},
	})
	if result["isError"] == true || strings.Contains(mcpResultText(result), "gc_private_code") {
		t.Fatal("expected masked refund")
	}
	history, err := app.loadHistory()
	if err != nil || len(history.Entries) != 2 || history.Entries[0].ID != "ref_fixture" || history.Entries[1].ID != "gc_new" {
		t.Fatalf("unexpected refund history: %v %v", history, err)
	}
}

func TestTerminalSecretRefundJQ(t *testing.T) {
	const reply = `{"data":{"refund_id":"ref_fixture","gift_card_codes":[{"gift_card_id":"gc_fixture","code":"private-fixture"}]}}`
	app, out, stderr := secretTestApp(t, func(*http.Request) *http.Response {
		return outcomeResponse(200, "req_refund", reply)
	})
	args := []string{"refunds", "create", "--order-id", "ord_fixture", "--refund-type", "full", "--confirm", "--idempotency-key", "refund-fixture"}
	if exit := app.Run(append(args, "--jq", ".data.gift_card_codes[0].code", "-o", "json")); exit != 0 || strings.TrimSpace(out.String()) != `"[REDACTED]"` || strings.Contains(stderr.String(), "private-fixture") {
		t.Fatalf("masked result: %d %s %s", exit, out, stderr)
	}
	path := filepath.Join(t.TempDir(), "refund.json")
	exit, body := runJSON(t, app, out, append(args, "--secrets-file", path, "--jq", `error("send again")`)...)
	if exit != ExitUnknown || lookupPathValue(body, "error.details.request_succeeded") != true ||
		lookupPathValue(body, "error.outcome") != "unknown" || lookupPathValue(body, "error.unanswered") != false || lookupPathValue(body, "error.retryable") != false ||
		lookupPathValue(body, "error.details.resource_id") != "ref_fixture" ||
		lookupPathValue(body, "error.details.secrets_file") != path ||
		lookupPathValue(body, "error.details.idempotency_key") != "refund-fixture" ||
		!strings.Contains(out.String(), "request succeeded") || !strings.Contains(out.String(), "Do not send it again") ||
		strings.Contains(out.String(), "send again") || strings.Contains(out.String()+stderr.String(), "private-fixture") {
		t.Fatalf("applied refund: %d %s %s", exit, out, stderr)
	}
	if raw, err := os.ReadFile(path); err != nil || !bytes.Contains(raw, []byte("private-fixture")) {
		t.Fatalf("lost saved code: %v", err)
	}
}

func TestTerminalSecretRawWriteOutputFailure(t *testing.T) {
	for _, flag := range []string{"--field", "--select", "--jq"} {
		t.Run(flag, func(t *testing.T) {
			calls := 0
			app, out, stderr := secretTestApp(t, func(*http.Request) *http.Response {
				calls++
				return outcomeResponse(200, "req_fixture", `{"data":{"widget_id":"widget_example","signing_secret":"private-fixture"}}`)
			})
			selector := "widget_iid"
			if flag == "--jq" {
				selector = `error("fixture")`
			}
			args := []string{"api", "POST", "/v1/future", "--confirm", flag, selector}
			if exit := app.Run(args); exit != ExitUnknown || calls != 1 || out.Len() != 0 ||
				strings.Contains(stderr.String(), "private-fixture") || !strings.Contains(stderr.String(), "request succeeded") ||
				!strings.Contains(stderr.String(), "Do not send it again") || !strings.Contains(stderr.String(), "widget_example") ||
				!strings.Contains(stderr.String(), "Saved secrets") {
				t.Fatalf("applied raw write: %d %s %s", exit, out, stderr)
			}
		})
	}
}

func TestTerminalSecretConditionalPreflight(t *testing.T) {
	app, _, _ := testApp(t, "http://127.0.0.1:1")
	t.Setenv("CI", "true")
	for _, tc := range []struct {
		args   string
		refuse bool
	}{
		{"tax-calculation-callbacks delete tcb_example", false},
		{"api DELETE /v1/tax-calculation-callbacks/tcb_example", false},
		{"webhook-endpoints create --url https://example.com", false},
		{"webhook-endpoints create --signing-methods jwt", false},
		{"webhook-endpoints create --signing-methods jwt,hmac", true},
		{"webhook-endpoints update whep_example --signing-methods jwt --signing-methods hmac", true},
		{"webhook-endpoints update whep_example --add-signing-methods hmac", true},
		{"webhook-endpoints update whep_example --remove-signing-methods hmac", false},
		{"webhook-endpoints update whep_example --input " + `{"signing_methods":["hmac"]}` + " --signing-methods jwt", false},
		{"webhook-endpoints update whep_example --input " + `{"signing_methods":["jwt"]}` + " --signing-methods hmac", true},
		{"api PATCH /v1/webhook-endpoints/whep_example --input " + `{"signing_methods":["hmac"]}`, true},
		{"api POST /v1/webhook-endpoints --input " + `{"signing_methods":["jwt"]}`, false},
		{"sandboxes create --name demo", false},
		{"sandboxes create --name demo --issue-test-key false", false},
		{"sandboxes create --name demo --issue-test-key true --access read_only", true},
		{"api POST /v1/sandboxes --input " + `{"issue_test_key":true}`, true},
		{"api POST /v1/sandboxes --input " + `{"issue_test_key":false}`, false},
		{"api POST /v1/sandboxes --input missing.json", true},
		{"refunds create --order-id ord_fixture --refund-type full", true},
	} {
		t.Run(tc.args, func(t *testing.T) {
			cmd, opts, _, err := parseInvocation(app.Registry, strings.Fields(tc.args))
			if err != nil {
				t.Fatal(err)
			}
			err = app.prepareSecrets(resolveAPICommand(cmd, opts), &opts)
			defer opts.secrets.close()
			if (err != nil) != tc.refuse || err != nil && err.Code != "SECRETS_DESTINATION_REQUIRED" {
				t.Fatalf("refuse=%v, got %v", tc.refuse, err)
			}
		})
	}
}

func TestTerminalSecretPreflightReusesInput(t *testing.T) {
	sent := 0
	app, out, stderr := secretTestApp(t, func(r *http.Request) *http.Response {
		sent++
		var body map[string]any
		dec := json.NewDecoder(r.Body)
		dec.UseNumber()
		if err := dec.Decode(&body); err != nil || lookupPathValue(body, "signing_methods.0") != "jwt" || body["expected_version"] != json.Number("9007199254740993") {
			t.Errorf("unexpected request: %v, %v", body, err)
		}
		return outcomeResponse(200, "req_fixture", `{"data":{"webhook_endpoint_id":"whep_example"}}`)
	})
	t.Setenv("FLINT_CLI_CONTAINER", "true")
	args := []string{"webhook-endpoints", "update", "whep_example", "--input", "-", "--idempotency-key", "fixture-key"}
	for _, method := range []string{"hmac", "jwt"} {
		app.Stdin = strings.NewReader(fmt.Sprintf(`{"expected_version":9007199254740993,"signing_methods":[%q]}`, method))
		exit := app.Run(args)
		if method == "hmac" && (exit != ExitAuth || sent != 0) || method == "jwt" && (exit != 0 || sent != 1) {
			t.Fatalf("%s: %d %d %s %s", method, exit, sent, out, stderr)
		}
	}
}

func TestTerminalJQPreflight(t *testing.T) {
	app, out, _ := testApp(t, "http://127.0.0.1:1")
	app.HTTPClient = &http.Client{Transport: listenRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("invalid jq sent %s", r.URL.Path)
		return nil, nil
	})}
	for _, args := range [][]string{
		{"subscriptions", "cancel", "sub_9", "--confirm", "--jq", "["},
		{"api", "POST", "/v1/future", "--confirm", "--jq", "["},
		keyArgs("--reveal", "--jq", "missing_function"),
	} {
		exit, body := runJSON(t, app, out, args...)
		if exit != ExitUsage || lookupPathValue(body, "error.param") != "jq" || lookupPathValue(body, "error.details.idempotency_key") != nil || strings.Contains(out.String(), "request succeeded") {
			t.Errorf("invalid jq: %d %s", exit, out)
		}
	}
}

func TestTerminalAppliedWriteResourceID(t *testing.T) {
	for _, tc := range []struct {
		args  []string
		reply string
		want  any
	}{
		{[]string{"subscriptions", "cancel", "sub_9"}, `{"data":{"subscription_id":"sub_9","checkout_session_id":"cs_related","customer_id":"cus_related"}}`, "sub_9"},
		{[]string{"api", "POST", "/v1/subscriptions/sub_9/cancel"}, `{"data":{"subscription_id":"sub_9","checkout_session_id":"cs_related"}}`, "sub_9"},
		{[]string{"subscriptions", "cancel", "sub_9"}, `{"data":{"checkout_session_id":"cs_related"}}`, nil},
		{[]string{"api", "POST", "/v1/future"}, `{"data":{"checkout_session_id":"cs_related","widget_id":"widget_example"}}`, nil},
	} {
		app, out, _ := secretTestApp(t, func(*http.Request) *http.Response {
			return outcomeResponse(200, "req_fixture", tc.reply)
		})
		exit, body := runJSON(t, app, out, append(tc.args, "--confirm", "--jq", `error("fixture")`)...)
		if exit != ExitUnknown || lookupPathValue(body, "error.details.resource_id") != tc.want ||
			strings.Contains(out.String(), "cs_related") || strings.Contains(out.String(), "Resource ID:") != (tc.want != nil) {
			t.Errorf("%v: %d %s", tc.args, exit, out)
		}
	}
}

func TestTerminalRevealedKeyJQRecovery(t *testing.T) {
	for _, format := range []string{"human", "json"} {
		t.Run(format, func(t *testing.T) {
			app, out, stderr := secretTestApp(t, func(r *http.Request) *http.Response {
				if r.Header.Get("Idempotency-Key") != "same-action" {
					t.Fatal("missing recovery key")
				}
				return outcomeResponse(200, "req_key", keyReply)
			})
			exit := app.Run(keyArgs("--reveal", "--jq", "error(.data.secret_key)", "--output", format))
			text := out.String() + stderr.String()
			if exit != ExitUnknown || strings.Contains(text, issuedKey) || !strings.Contains(text, "same-action") ||
				!strings.Contains(text, "idempotency key") || !strings.Contains(text, "recover the one-time secret") ||
				!strings.Contains(text, "without --jq") || !strings.Contains(text, "request succeeded") {
				t.Fatalf("recovery: %d %s", exit, text)
			}
		})
	}
}

func TestTerminalJQRecoveryAfterVersionConflict(t *testing.T) {
	var keys []string
	app, out, _ := secretTestApp(t, func(r *http.Request) *http.Response {
		if r.Method == "GET" {
			return outcomeResponse(200, "req_read", fmt.Sprintf(`{"data":{"version":%d,"signing_methods":["jwt"]}}`, len(keys)+1))
		}
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		if len(keys) == 1 {
			return outcomeResponse(409, "req_conflict", refusal("VERSION_CONFLICT", "not_applied", "after_refresh"))
		}
		return outcomeResponse(200, "req_updated", `{"data":{"webhook_endpoint_id":"whep_example","secret":"private-fixture"}}`)
	})
	exit, body := runJSON(t, app, out, "webhook-endpoints", "update", "whep_example", "--add-signing-methods", "hmac", "--idempotency-key", "first-attempt", "--reveal", "--jq", "error(.data.secret)")
	if exit != ExitUnknown || len(keys) != 2 || keys[0] == keys[1] || keys[1] == "" ||
		lookupPathValue(body, "error.details.idempotency_key") != keys[1] || strings.Contains(out.String(), "private-fixture") ||
		!strings.Contains(out.String(), "recover the one-time secret") {
		t.Fatalf("wrong recovery key: %d %v %s", exit, keys, out)
	}
}
