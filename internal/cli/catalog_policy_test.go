//go:build catalogcheck

package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// The reviewed rows were recorded by running these probes against release
// 2.0.0 (2aad2c3). Never regenerate them as part of catalog generation.
// Exercise App.Run with a mock transport, including the guards after request
// preparation. Only the cases come from the registry and raw route inventory.
func TestCatalogPolicy(t *testing.T) {
	table, err := os.ReadFile("testdata/catalog-policy.tsv")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for _, row := range strings.Split(strings.TrimSpace(string(table)), "\n")[1:] {
		name, _, _ := strings.Cut(row, "\t")
		want[name] = row
	}
	template := New(BuildInfo{Version: "test"})
	template.Registry.ensureAPICommands()
	for _, c := range catalogPolicyCases(t) {
		expected := want[c.name]
		delete(want, c.name)
		t.Run(c.name, func(t *testing.T) {
			if got := c.observe(t, template); got != expected {
				t.Errorf("policy differs from reviewed behavior:\nwant %s\n got %s", expected, got)
			}
		})
	}
	for name := range want {
		t.Errorf("missing command or route: %s", name)
	}
}

type policyCase struct {
	name  string
	args  []string
	input string
	write bool
}

func catalogPolicyCases(t *testing.T) []policyCase {
	var cases []policyCase
	add := func(c policyCase, operation string) {
		switch operation {
		case "createInvoice":
			for label, fields := range map[string]string{
				"draft": "", "null": `,"scheduled_issue_at":null`,
				"issue": `,"issue":{}`, "scheduled": `,"scheduled_issue_at":"2099-01-01T00:00:00Z"`,
			} {
				body := `{"type":"order","order_id":"ord_fixture"` + fields + "}"
				cases = append(cases, policyCase{c.name + " " + label, append(slices.Clone(c.args), "--input", body), "", true})
			}
			return
		case "revokeAPIKey":
			for _, id := range []string{"key_active", "key_other"} {
				args := slices.Clone(c.args)
				args[2] = strings.ReplaceAll(args[2], "fixture", id)
				cases = append(cases, policyCase{c.name + " " + id, args, "", true})
			}
			return
		case "authorizePartnerInstall":
			for _, mode := range []string{"test", "live"} {
				args := slices.Clone(c.args)
				args[2] += "?state=fixture&mode=" + mode
				cases = append(cases, policyCase{c.name + " " + mode, args, "", true})
			}
		}
		cases = append(cases, c)
	}
	for _, cmd := range NewRegistry().Commands {
		if cmd.Local || cmd.Name == "api" || cmd.Name == "listen" {
			continue
		}
		if cmd.OperationID == "payOrder" {
			for label, token := range map[string]string{"bare": "pm_fixture", "mapped": "pi_fixture=pm_fixture"} {
				add(policyCase{cmd.Name + " " + label, []string{"orders", "pay", "ord_fixture", "--payment-source-token", token}, "", true}, cmd.OperationID)
			}
			continue
		}
		if cmd.OperationID == "createInvoice" || cmd.OperationID == "revokeAPIKey" {
			args := slices.Clone(cmd.Path[1:])
			if cmd.OperationID == "revokeAPIKey" {
				args = append(args, "fixture")
			}
			add(policyCase{cmd.Name, args, "", true}, cmd.OperationID)
			continue
		}
		if cmd.OperationID == "releaseLicenseKeyActivation" {
			add(policyCase{cmd.Name, []string{"license-key-activations", "release", "lka_fixture", "--key", testLicenseValue, "--product-ids", testLicenseProduct}, "", true}, cmd.OperationID)
			continue
		}
		args := exhaustiveRemoteInvocation(cmd)
		args = args[:slices.Index(args, "--output")]
		input := jsonString(t, exhaustiveInputBody(t, cmd))
		for _, path := range append([][]string{cmd.Path}, cmd.AliasPaths...) {
			add(policyCase{strings.Join(path[1:], "."), append(slices.Clone(path[1:]), args[len(cmd.Path)-1:]...), input, cmd.Mutation}, cmd.OperationID)
		}
	}
	param := regexp.MustCompile(`\{[^}]+\}`)
	for path, methods := range loadOperationMetadata().Paths {
		for method, op := range methods {
			method = strings.ToUpper(method)
			args := []string{"api", method, param.ReplaceAllString(path, "fixture")}
			add(policyCase{"api " + method + " " + path, args, "", method != "GET" || op.OperationID == "authorizePartnerInstall"}, op.OperationID)
		}
	}
	for _, method := range []string{"GET", "POST", "DELETE"} {
		add(policyCase{"api " + method + " (unknown)", []string{"api", method, "/v1/unknown-fixture"}, "", method != "GET"}, "")
	}
	file := filepath.Join(t.TempDir(), "keys.txt")
	if err := os.WriteFile(file, []byte("fixture-license\n"), 0600); err != nil {
		t.Fatal(err)
	}
	add(policyCase{"license-key-pools.add-keys file", []string{"license-key-pools", "add-keys", "pool_fixture", "--file", file, "--seller-authorization-confirmed"}, "", true}, "")
	add(policyCase{"webhook-endpoints.update edit", strings.Fields("webhook-endpoints update whep_fixture --add-enabled-events refund.succeeded"), "", true}, "")
	slices.SortFunc(cases, func(a, b policyCase) int { return strings.Compare(a.name, b.name) })
	return cases
}

type policyResult struct {
	code, key  string
	mode       string
	scopes     []string
	requests   []string
	authorized bool
}

// Requests and key behavior use the first accepted credential. "auth+" marks
// an auth-context read before the resource request. Probe each credential with
// all prerequisites satisfied, then omit just one guard at a time.
func (c policyCase) observe(t *testing.T, template *App) string {
	app, out, stderr := testAppFromTemplate(t, "http://127.0.0.1:1", template)
	t.Setenv("FLINT_WORKLOAD_IDENTITY_ID", "")
	t.Setenv("FLINT_CHALLENGE_TOKEN", "fixture")
	var all []string
	for _, s := range loadOperationMetadata().FlintScopes {
		all = append(all, s.Name)
	}
	clock := time.Now()
	app.Now = func() time.Time { return clock }
	primary := ""
	run := func(credential, env string, scopes []string, omit string) policyResult {
		t.Helper()
		clock = clock.Add(time.Hour) // let the previous auth-context cache expire
		apiKey, token := "", credential
		if credential == "key" {
			apiKey, token = "flint_live_fixture", ""
			if env == "sandbox" {
				apiKey = "flint_test_fixture"
			}
		}
		t.Setenv("FLINT_API_KEY", apiKey)
		t.Setenv("FLINT_ACCESS_TOKEN", token)
		args := slices.Clone(c.args)
		// Keep confirmation probes independent of the acknowledgement.
		// Buyer routes cannot verify either the token or the mock mode.
		acknowledge := env == "live" || env == "unverified" && primary != "" || env == "sandbox" && credential != "key" && credential != ""
		if acknowledge && omit != "--live" && !strings.HasSuffix(c.name, "/oauth/authorize test") {
			args = append(args, "--live")
		}
		if c.write && omit != "--confirm" {
			args = append(args, "--confirm")
		}
		if c.write && omit != "--idempotency-key" {
			args = append(args, "--idempotency-key", "fixture-action")
		}
		got := policyResult{code: "ok", key: "none"}
		app.HTTPClient = &http.Client{Transport: listenRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			path := r.URL.Path
			if r.URL.Query().Get("expand") == "payment_intents" || path == "/v1/oauth/authorize" {
				path = r.URL.RequestURI()
			}
			got.requests = append(got.requests, r.Method+" "+path)
			got.authorized = r.Header.Get("Authorization") != ""
			if path == "/v1/auth-context" {
				if env == "unverified" {
					return outcomeResponse(401, "req_auth", `{"error":{"code":"INVALID_TOKEN","message":"not introspectable"}}`), nil
				}
				authType := "api_key"
				if credential == "fcat_fixture" {
					authType = "cli_login"
				}
				return outcomeResponse(200, "req_auth", fmt.Sprintf(`{"data":{"auth_type":%q,"api_key_id":"key_active","merchant_id":"mer_fixture","sandbox_id":"test_fixture","environment":%q,"scopes":%s}}`, authType, env, jsonString(t, scopes))), nil
			}
			if k := r.Header.Get("Idempotency-Key"); k != "" {
				got.key = "generated"
				if k == "fixture-action" {
					got.key = "caller"
				}
			}
			resp := outcomeResponse(200, "req_fixture", `{"data":{"version":1,"enabled_events":[],"payment_intents":[{"payment_intent_id":"pi_fixture","status":"requires_confirmation"}],"additions":[{"outcome":"created"}]}}`)
			resp.Header.Set("Content-Type", r.Header.Get("Accept"))
			return resp, nil
		})}
		stderr.Reset()
		app.Stdin = strings.NewReader(c.input)
		exit, body := runJSON(t, app, out, args...)
		if exit == 0 {
			if len(got.requests) == 0 {
				// Partner status reports the local target without introspection.
				if credential == "fpat_fixture" && (c.name == "auth.status" || c.name == "whoami") {
					got.authorized = true
				} else {
					t.Fatalf("no requests for %v", args)
				}
			}
			return got
		}
		got.code, _ = lookupPathValue(body, "error.code").(string)
		switch got.code {
		case "CONFIRMATION_REQUIRED", "PRODUCTION_CONFIRMATION_REQUIRED", "UNVERIFIED_ENVIRONMENT_CONFIRMATION_REQUIRED":
			if exit != 4 || omit != "--confirm" {
				t.Fatal(out.String())
			}
			if strings.Contains(out.String(), "This is the API key Flint is using") {
				got.code += "/self"
			}
		case "INSUFFICIENT_SCOPE":
			if exit != 3 {
				t.Fatal(out.String())
			}
			var req struct {
				Mode   string
				Scopes []string
			}
			raw := jsonString(t, lookupPathValue(body, "error.details.0.scope_requirement"))
			if err := json.Unmarshal([]byte(raw), &req); err != nil || len(req.Scopes) == 0 {
				t.Fatal(raw)
			}
			got.mode, got.scopes = req.Mode, req.Scopes
		case "MERCHANT_CREDENTIAL_REQUIRED", "BUYER_CREDENTIAL_REQUIRED", "PARTNER_ACCESS_NOT_ALLOWED", "API_KEY_REQUIRED",
			"LIVE_ACKNOWLEDGEMENT_REQUIRED", "LIVE_MODE_REQUIRED", "CREDENTIAL_MODE_MISMATCH", "INVALID_TOKEN":
			if exit != 3 {
				t.Fatal(out.String())
			}
		case "IDEMPOTENCY_KEY_REQUIRED":
			if exit != 2 || omit != "--idempotency-key" || len(got.requests) != 0 {
				t.Fatal(out.String(), got.requests)
			}
		default:
			t.Fatalf("%v (%s/%s) exit=%d: %s %s", args, credential, env, exit, out, stderr)
		}
		if len(got.requests) > 0 && (len(got.requests) != 1 || got.requests[0] != "GET /v1/auth-context") {
			t.Fatalf("%v refused with %s after %v", args, got.code, got.requests)
		}
		return got
	}
	var accepted, refused []string
	var success policyResult
	for _, cred := range []struct{ name, token string }{
		{"key", "key"}, {"login", "fcat_fixture"}, {"workload", "fwat_fixture"}, {"partner", "fpat_fixture"},
		{"customer", "flint_cses_fixture"}, {"checkout", "ckat_v1.fixture"}, {"opaque", "opaque"}, {"anonymous", ""},
	} {
		r := run(cred.token, "live", all, "")
		if r.code != "ok" {
			refused = append(refused, cred.name+"="+r.code)
			continue
		}
		if !r.authorized && cred.token != "" {
			continue
		}
		if len(accepted) == 0 {
			success, primary = r, cred.token
		}
		name := cred.name
		if len(r.requests) == 0 {
			name = "local+" + name
		} else if len(r.requests) > 1 && r.requests[0] == "GET /v1/auth-context" {
			name = "auth+" + name
		}
		accepted = append(accepted, name)
	}
	if len(accepted) == 0 {
		t.Fatalf("no accepted credential: %v", c.args)
	}
	key := success.key
	if c.write {
		without := run(primary, "live", all, "--idempotency-key")
		if without.code == "IDEMPOTENCY_KEY_REQUIRED" {
			key = "required/" + key
		} else if without.code != "ok" {
			t.Fatal(without)
		} else if without.key != key {
			key = without.key + "/" + key
		}
	}
	live := run(primary, "live", all, "--confirm")
	sandbox := run(primary, "sandbox", all, "--confirm")
	unverified := run("opaque", "unverified", all, "--confirm")
	ack := run(primary, "live", all, "--live")
	limited := run(primary, "live", nil, "")
	if limited.code != "ok" && limited.code != "INSUFFICIENT_SCOPE" {
		t.Fatal(limited)
	}
	scopes := "none"
	if len(limited.scopes) > 0 {
		scopes = limited.mode + ":" + strings.Join(limited.scopes, ",")
	}
	if len(limited.scopes) > 1 {
		// Check grants as well as error output. Each alternative must work
		// for any, and each omission must be denied for all.
		for i, scope := range limited.scopes {
			granted, want := []string{scope}, "ok"
			if limited.mode == "all" {
				granted, want = slices.Delete(slices.Clone(limited.scopes), i, i+1), "INSUFFICIENT_SCOPE"
			}
			if r := run(primary, "live", granted, ""); r.code != want {
				t.Fatalf("scope rule %s with grants %v: got %s, want %s", scopes, granted, r.code, want)
			}
		}
	}
	if c.name == "refunds.create" || c.name == "api POST /v1/refunds" {
		partner := run("fpat_fixture", "live", all, "--confirm")
		login := run("fcat_fixture", "live", []string{"commerce.refunds.read"}, "")
		refused = append(refused, "partner-no-confirm="+partner.code, "login-read-only="+login.code)
	}
	if len(refused) == 0 {
		refused = append(refused, "none")
	}
	return strings.Join([]string{c.name, strings.Join(success.requests, " > "), key, live.code, sandbox.code, unverified.code, ack.code, strings.Join(accepted, ","), scopes, strings.Join(refused, ",")}, "\t")
}
