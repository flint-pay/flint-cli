package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestDescribeOffline(t *testing.T) {
	app, stdout, stderr := testApp(t, "http://127.0.0.1:1")
	app.HTTPClient = &http.Client{Transport: listenRoundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("describe sent a request")
		return nil, nil
	})}
	for _, target := range [][]string{{"refunds", "create"}, {"refunds.create"}, {"createRefund"}} {
		stdout.Reset()
		args := append([]string{"describe", "--output", "json"}, target...)
		if code := app.Run(args); code != ExitOK {
			t.Fatalf("%v exited %d: %s %s", args, code, stdout, stderr)
		}
		var out struct{ Data commandDescription }
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		d := out.Data
		if d.Method != "POST" || d.Path != "/v1/refunds" || d.Idempotency != "required" ||
			d.Scope == nil || !d.Irreversible || len(d.ConfirmIn) != 3 ||
			!strings.Contains(d.Example, "--idempotency-key") || !strings.Contains(d.Example, "--dry-run=client") ||
			len(d.RequiredBody) == 0 || len(d.Required) == 0 || d.BodyNotes == "" {
			t.Fatalf("incomplete description: %s", stdout)
		}
	}
	stdout.Reset()
	if code := app.Run([]string{"describe", "orders", "create"}); code != ExitOK {
		t.Fatalf("human describe exited %d: %s", code, stderr)
	}
	text := strings.TrimSpace(stdout.String())
	if !strings.Contains(text, "Required body fields line_items") || !strings.HasSuffix(text, "--dry-run=client") {
		t.Fatal(text)
	}
	stdout.Reset()
	if code := app.Run([]string{"describe", "createCustomer", "-o", "json"}); code != ExitOK {
		t.Fatalf("customer description exited %d: %s", code, stderr)
	}
	var customer struct{ Data commandDescription }
	if err := json.Unmarshal(stdout.Bytes(), &customer); err != nil {
		t.Fatal(err)
	}
	const prefix = "flint customers create --input '"
	const suffix = "' --dry-run=client"
	example := customer.Data.Example
	if !strings.HasPrefix(example, prefix) || !strings.HasSuffix(example, suffix) {
		t.Fatalf("expected an inline JSON dry-run example, got %q", example)
	}
	body := strings.TrimSuffix(strings.TrimPrefix(example, prefix), suffix)
	if code := app.Run([]string{"customers", "create", "--input", body, "--dry-run=client", "-o", "json"}); code != ExitOK {
		t.Fatalf("example exited %d: %s", code, stdout)
	}

	for _, target := range []string{"unknown", "orders", "orders.create extra"} {
		if code := app.Run([]string{"describe", target}); code != ExitUsage {
			t.Fatalf("describe %q exited %d, want %d", target, code, ExitUsage)
		}
	}
}

func TestDescribeFlagsMatchExecution(t *testing.T) {
	app, _, _ := testApp(t, "http://127.0.0.1:1")
	app.HTTPClient = &http.Client{Transport: listenRoundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("safety checks sent a request")
		return nil, nil
	})}
	for _, cmd := range app.Registry.Commands {
		d, _, err := describeOperation(cmd.OperationID)
		if err != nil {
			t.Fatal(err)
		}
		d.Environment = cmd.EnvironmentAffinity
		d.describeSafety(cmd)
		if cmd.Mutation && d.Effect != "write" {
			t.Errorf("%s has write effects but describes %s", cmd.Name, d.Effect)
		}
		confirm := slices.Contains(d.KeyFlags, "--confirm")
		if confirm || slices.Contains(d.KeyFlags, "--idempotency-key KEY") && cmd.CanonicalName != "api" {
			for _, flag := range d.KeyFlags {
				name := strings.TrimPrefix(strings.Fields(flag)[0], "--")
				if name != "confirm" && name != "idempotency-key" || cmd.CanonicalName == "api" {
					continue
				}
				opts := defaultOptions()
				opts.Raw[name] = []string{"true"}
				opts.Clear = cmd.CanonicalName == "history"
				if e := validateOptions(cmd, &opts, false); e != nil && e.Code == "UNSUPPORTED_FLAG" && strings.HasPrefix(e.Message, "--"+name) {
					t.Errorf("%s advertises unsupported %s: %v", cmd.Name, flag, e)
				}
			}
		}
		if cmd.Local || cmd.OperationID == "" {
			continue
		}
		for _, env := range []string{"sandbox", "live", environmentUnverified} {
			e := app.confirmCommand(cmd, AuthContext{Environment: env}, Options{NoInput: true})
			if got, want := slices.Contains(d.ConfirmIn, env), e != nil && e.ExitCode == ExitConfirmation; got != want {
				t.Errorf("%s confirmation in %s = %v, want %v", cmd.Name, env, got, want)
			}
		}
		explicit, e := requestIdempotencyKey(cmd, Options{IdempotencyKey: "describe-fixture"})
		if e != nil {
			t.Fatal(e)
		}
		key, e := requestIdempotencyKey(cmd, Options{})
		want := "none"
		switch {
		case e != nil && e.Code == "IDEMPOTENCY_KEY_REQUIRED":
			want = "required"
		case key != "" && explicit == "describe-fixture":
			want = "optional"
		}
		if d.Idempotency != want && !(cmd.CanonicalName == "listen" && d.Idempotency == "internal" && want == "none") {
			t.Errorf("%s idempotency = %s, execution = %s", cmd.Name, d.Idempotency, want)
		}
		var live bool
		if cmd.AuthRequired && d.RequiredMode != "test" {
			e := validateCredentialIntentForCommand(AuthContext{Environment: "live"}, Options{}, "", "", cmd.EnvironmentAffinity)
			live = e != nil && e.Code == "LIVE_ACKNOWLEDGEMENT_REQUIRED"
		}
		if slices.Contains(d.KeyFlags, "--live") != live {
			t.Errorf("%s --live differs from credential policy", cmd.Name)
		}
	}
	for _, tc := range []struct {
		args []string
		code string
	}{
		{[]string{"trigger", "--list", "--live"}, "TEST_MODE_REQUIRED"},
		{[]string{"listen", "--forward-to", "http://127.0.0.1:1", "--live"}, "TEST_MODE_REQUIRED"},
		{[]string{"listen", "--idempotency-key", "listen-key"}, "UNSUPPORTED_FLAG"},
		{[]string{"listen", "--confirm"}, "UNSUPPORTED_FLAG"},
		{[]string{"history", "--clear"}, "CONFIRMATION_REQUIRED"},
	} {
		_, value := runJSON(t, app, app.Stdout.(*bytes.Buffer), tc.args...)
		if code, _ := lookupPath(value, "error.code"); code != tc.code {
			t.Errorf("%v = %v, want %s", tc.args, code, tc.code)
		}
	}
}

func TestDescribeCompositeAndRawInputs(t *testing.T) {
	app, stdout, _ := testApp(t, "http://127.0.0.1:1")
	app.HTTPClient = &http.Client{Transport: listenRoundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("describe sent a request")
		return nil, nil
	})}
	describe := func(id string) commandDescription {
		t.Helper()
		stdout.Reset()
		if code := app.Run([]string{"describe", id, "--output", "json"}); code != ExitOK {
			t.Fatalf("%s exited %d: %s", id, code, stdout)
		}
		var value struct{ Data commandDescription }
		if err := json.Unmarshal(stdout.Bytes(), &value); err != nil {
			t.Fatal(err)
		}
		return value.Data
	}
	invoice := describe("invoices.create")
	if invoice.Irreversible || !strings.Contains(invoice.ConfirmWhen, "issue or scheduled_issue_at") ||
		!createsUnscheduledInvoiceDraft(&Command{OperationID: invoiceCreateOperation}, preparedRequest{BodyValue: map[string]any{}}) {
		t.Fatal(invoice)
	}
	listen, trigger := describe("listen"), describe("trigger")
	if listen.Effect != "write" || listen.Idempotency != "internal" || !slices.Contains(listen.KeyFlags, "--forward-to URL") ||
		trigger.Effect != "write" || !slices.Contains(trigger.KeyFlags, "--idempotency-key KEY") || slices.Contains(trigger.KeyFlags, "--live") {
		t.Fatalf("listen=%+v trigger=%+v", listen, trigger)
	}
	for _, id := range []string{"createDemoSession", "resetDemoSession"} {
		d := describe(id)
		if !slices.Contains(d.RequiredHeaders, challengeTokenHeader) || !slices.Contains(d.RequiredEnv, challengeTokenEnvironment) {
			t.Fatalf("%s: %+v", id, d)
		}
	}
	for _, tc := range []struct {
		id, route string
		required  []string
	}{
		{"exchangeOAuthToken", "/v1/oauth/token", []string{"grant_type"}},
		{"listCLIContexts", "/v1/oauth/contexts", []string{"client_id", "refresh_token"}},
		{"authorizeCLIDevice", "/v1/oauth/device/authorize", []string{"client_id", "scope"}},
		{"reauthorizeCLIDevice", "/v1/oauth/device/reauthorize", []string{"client_id", "refresh_token", "scope", "session_mode"}},
		{"revokeOAuthToken", "/v1/oauth/revoke", []string{"token"}},
	} {
		d := describe(tc.id)
		if !slices.Equal(d.RequiredBody, tc.required) || !strings.HasPrefix(d.Example, "flint api post "+tc.route+" --input '") {
			t.Fatalf("%s: %+v", tc.id, d)
		}
		prefix := "flint api post " + tc.route + " --input '"
		body := strings.TrimSuffix(strings.TrimPrefix(d.Example, prefix), "' --dry-run=client")
		t.Setenv("FLINT_API_KEY", "")
		if code := app.Run([]string{"api", "post", tc.route, "--input", body, "--dry-run=client", "--output", "json"}); code != ExitOK {
			t.Fatalf("%s example exited %d: %s", tc.id, code, stdout)
		}
	}
}
