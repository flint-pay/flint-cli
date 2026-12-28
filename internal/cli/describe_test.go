package cli

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"regexp"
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
		d, err := describeCommand(cmd, cmd.OperationID)
		if err != nil {
			t.Fatal(err)
		}
		checkDescribeFlags(t, app.Registry, cmd, d)
		if cmd.Mutation && d.Effect != "write" {
			t.Errorf("%s has write effects but describes %s", cmd.Name, d.Effect)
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
	for _, name := range []string{"init", "auth.token", "auth.import"} {
		if d := describe(name); !strings.Contains(d.LiveRule, "--live") || !slices.Contains(d.KeyFlags, "--live") {
			t.Errorf("%s missing live guidance: %s", name, d.text())
		}
	}
	if history := describe("history"); !strings.Contains(history.ConfirmWhen, "--clear requires --confirm") {
		t.Fatal(history.text())
	}
	if pay := describe("orders.pay"); !strings.Contains(pay.text(), "Required body fields action") {
		t.Fatal(pay.text())
	}
	preview := describe("previewPartnerInstallAuthorization")
	if !slices.Equal(preview.RequiredQuery, []string{"client_id", "mode", "redirect_uri"}) ||
		!slices.Contains(preview.OptionalQuery, "code_challenge") ||
		!strings.Contains(preview.text(), "Required query parameters client_id, mode, redirect_uri") {
		t.Fatal(preview.text())
	}
	invoice := describe("invoices.create")
	if invoice.Irreversible || !strings.Contains(invoice.ConfirmWhen, "issue or scheduled_issue_at") ||
		!createsUnscheduledInvoiceDraft(&Command{OperationID: "createInvoice"}, preparedRequest{BodyValue: map[string]any{}}) {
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
		if !slices.Equal(d.RequiredBody, tc.required) || !strings.Contains(d.text(), "Required form fields "+strings.Join(tc.required, ", ")) ||
			!strings.HasPrefix(d.Example, "flint api post "+tc.route+" --input '") {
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

func TestDescribeBuyerExamples(t *testing.T) {
	app, stdout, stderr := testApp(t, "http://127.0.0.1:1")
	app.HTTPClient = &http.Client{Transport: listenRoundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("buyer dry run sent a request")
		return nil, nil
	})}
	for _, cmd := range app.Registry.Commands {
		if cmd.Audience != "buyer" {
			continue
		}
		d, err := describeCommand(cmd, cmd.OperationID)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(d.RequiredEnv, "FLINT_ACCESS_TOKEN") || !strings.Contains(d.text(), "FLINT_ACCESS_TOKEN (buyer credential") ||
			!strings.HasPrefix(d.Example, "FLINT_ACCESS_TOKEN=replace-with-") {
			t.Errorf("%s: missing buyer credential in %s", cmd.Name, d.text())
		}
		for _, requirement := range cmd.Security {
			for scheme := range requirement {
				name := map[string]string{
					"CustomerSessionBearer":    "customer session secret",
					"CheckoutSessionBearer":    "checkout session token",
					"InvoiceAccessTokenBearer": "invoice access token",
				}[scheme]
				if name == "" || !strings.Contains(strings.Join(d.Required, " "), name) {
					t.Errorf("%s: missing %s in %v", cmd.Name, scheme, d.Required)
				}
			}
		}
		if !cmd.Mutation {
			continue
		}
		words := mcpFallbackWords(d.Example)
		if !slices.Contains(words, "--dry-run=client") {
			t.Fatalf("%s: expected a client dry run, got %q", cmd.Name, d.Example)
		}
		useExhaustiveCredential(t, cmd)
		stdout.Reset()
		stderr.Reset()
		if code := app.Run(words[slices.Index(words, "flint")+1:]); code != ExitOK {
			t.Errorf("%s example exited %d: %s %s", cmd.Name, code, stdout, stderr)
		}
	}
}

var describedFlag = regexp.MustCompile(`--[a-z][a-z0-9-]*`)

func checkDescribeFlags(t *testing.T, registry *Registry, cmd *Command, d commandDescription) {
	t.Helper()
	// The example can include an environment assignment or shell redirection.
	words := mcpFallbackWords(d.Example)
	args := words[slices.Index(words, "flint")+1:]
	if i := slices.Index(args, "<"); i >= 0 {
		args = args[:i]
	}
	parsed, options, _, err := parseInvocation(registry, args)
	if err != nil || parsed == nil || parsed.CanonicalName != cmd.CanonicalName {
		t.Errorf("%s: cannot parse example %q as %s: %v", d.OperationID, d.Example, cmd.Name, err)
		return
	}
	// The generic api example is a read. Use a write for its mutation flags.
	if d.Command == "flint api" {
		args = []string{"api", "post", "/v1/refunds"}
	}
	for _, flag := range describedFlag.FindAllString(d.text(), -1) {
		name := flag[2:]
		if len(options.Raw[name]) > 0 {
			continue // Already exercised in the example.
		}
		value := "true"
		for _, arg := range cmd.Arguments {
			if arg.Flag == flag {
				value = exhaustiveArgumentValues(arg)[0]
			}
		}
		switch flag {
		case "--max-events", "--page-size":
			value = "1"
		case "--for":
			value = "1s"
		case "--dry-run":
			value = "client"
		}
		argv := append(slices.Clone(args), flag+"="+value)
		if cmd.Name == "history" && flag == "--confirm" {
			argv = append(argv, "--clear")
		}
		got, opts, _, e := parseInvocation(registry, argv)
		if e != nil || got == nil || got.CanonicalName != cmd.CanonicalName || len(opts.Raw[name]) == 0 {
			t.Errorf("%s %s advertises %s but %v failed: %v", cmd.Name, d.OperationID, flag, argv, e)
		}
	}
}

func TestDescribeEveryOperation(t *testing.T) {
	// Read the source directly, without the catalog, schema reader or CLI
	// argument inference. Count each field at most once per alternative.
	type schema struct {
		Ref                 string `json:"$ref"`
		Required            []string
		AllOf, OneOf, AnyOf []schema
	}
	var doc struct {
		Components struct{ Schemas map[string]schema }
		Paths      map[string]map[string]struct {
			OperationID string
			RequestBody struct {
				Content map[string]struct{ Schema schema }
			}
		}
	}
	source, err := os.ReadFile("../spec/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(source, &doc); err != nil {
		t.Fatal(err)
	}
	var required func(schema) map[string]bool
	required = func(s schema) map[string]bool {
		fields := map[string]bool{}
		for _, name := range s.Required {
			fields[name] = true
		}
		if s.Ref != "" {
			target, ok := doc.Components.Schemas[strings.TrimPrefix(s.Ref, "#/components/schemas/")]
			if !ok {
				t.Fatalf("unknown reference %s", s.Ref)
			}
			maps.Copy(fields, required(target))
		}
		for _, part := range s.AllOf {
			maps.Copy(fields, required(part))
		}
		for _, branches := range [][]schema{s.OneOf, s.AnyOf} {
			count := map[string]int{}
			for _, branch := range branches {
				for name := range required(branch) {
					count[name]++
				}
			}
			for name, n := range count {
				if n == len(branches) {
					fields[name] = true
				}
			}
		}
		return fields
	}

	app, stdout, _ := testApp(t, "http://127.0.0.1:1")
	api, _ := app.Registry.ByName("api")
	for _, methods := range doc.Paths {
		for _, op := range methods {
			stdout.Reset()
			if exit := app.Run([]string{"describe", op.OperationID, "-o", "json"}); exit != ExitOK {
				t.Fatalf("%s exited %d: %s", op.OperationID, exit, stdout)
			}
			var result struct{ Data commandDescription }
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			d := result.Data
			media, ok := op.RequestBody.Content[d.BodyMediaType]
			if !ok && len(op.RequestBody.Content) != 0 {
				t.Errorf("%s: missing or unknown body media type %q", op.OperationID, d.BodyMediaType)
			}
			want := slices.Sorted(maps.Keys(required(media.Schema)))
			if d.OperationID != op.OperationID || !slices.Equal(d.RequiredBody, want) {
				t.Errorf("%s: described %s required fields %v, want %v", op.OperationID, d.OperationID, d.RequiredBody, want)
			}
			if d.Command == "" {
				checkDescribeFlags(t, app.Registry, api, d)
			}
		}
	}
}
