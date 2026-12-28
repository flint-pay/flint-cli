package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestMCPAgentsCannotReplaceServerSelections(t *testing.T) {
	server, api := newMCPTestAPI(t, "sandbox")
	app, _, _ := testApp(t, server.URL)
	for _, control := range []string{"profile", "merchant"} {
		input := map[string]any{"operation": "customers.list", control: "other"}
		result := mcpCall(t, app, defaultOptions(), "flint_read", input)
		if result["isError"] != true {
			t.Fatalf("%s accepted: %#v", control, result)
		}
	}
	if len(api.seen()) != 0 {
		t.Fatal(api.seen())
	}
	guarded := mcpCall(t, app, mcpServeOptions(t, "--merchant", "mer_other"), "flint_read", map[string]any{"operation": "customers.list"})
	if !strings.Contains(mcpResultText(guarded), "MERCHANT_GUARD_MISMATCH") {
		t.Fatal(mcpResultText(guarded))
	}
}

func TestMCPHidesCommandsThatRewriteTheHumansSetup(t *testing.T) {
	app, _, _ := testApp(t, "")
	for _, name := range []string{"config.set", "config.unset", "auth.logout"} {
		if _, _, e := app.mcpResolveOperation(name, app.mcpPolicy(defaultOptions())); e == nil {
			t.Errorf("exposed %s", name)
		}
	}
	// Signup would replace the profile's saved credential with a new account's.
	app.LoadCredential = func(string) (string, error) { return "flint_test_existing", nil }
	app.StoreCredential = func(string, string) error { t.Error("signup replaced a saved credential"); return nil }
	result := mcpCall(t, app, mcpServeOptions(t), "signup", map[string]any{"email": "dev@example.com", "first_name": "Ada", "last_name": "Lovelace"})
	if result["isError"] != true || !strings.Contains(mcpResultText(result), "already has a saved Flint credential") {
		t.Fatalf("signup over a saved credential = %s", mcpResultText(result))
	}
}

func TestMCPHelpForAToolFollowsItsInputSchema(t *testing.T) {
	app, _, _ := testApp(t, "")
	for _, operation := range []string{"customers.create", "customers create"} {
		result := mcpCall(t, app, defaultOptions(), "flint_describe", map[string]any{"operation": operation})
		if result["isError"] == true || !strings.Contains(mcpResultText(result), "customers.create") || !strings.Contains(mcpResultText(result), "email") {
			t.Fatal(mcpResultText(result))
		}
	}
	group := mcpCall(t, app, defaultOptions(), "flint_help", map[string]any{"topic": "customers"})
	if group["isError"] == true || !strings.Contains(mcpResultText(group), "customers.create") {
		t.Fatal(mcpResultText(group))
	}
}

func TestMCPMissingCredentialAdviceFitsAClientConfig(t *testing.T) {
	app, _, _ := testApp(t, "")
	t.Setenv("FLINT_API_KEY", "")
	result := mcpCall(t, app, defaultOptions(), "customers.list", map[string]any{})
	text := mcpResultText(result)
	if result["isError"] != true || lookupPathValue(mcpErrorJSON(t, result), "error.code") != "API_KEY_REQUIRED" || !strings.Contains(text, "FLINT_API_KEY") || !strings.Contains(text, "restart") || strings.Contains(text, "flint auth login") {
		t.Fatalf("missing credential = %s", text)
	}
}

func TestMCPRetryGuidanceNamesTheIdempotencyControl(t *testing.T) {
	app, _, _ := testApp(t, "http://127.0.0.1:1")
	cmd, _ := app.Registry.ByName("refunds.create")
	apiError := map[string]any{"type": "unavailable_error", "code": "SERVICE_UNAVAILABLE", "message": "Flint is unavailable.", "details": []any{map[string]any{"reason": "fixture"}}, "remediation": map[string]any{"retry": "same_request", "next_steps": "Wait before retrying."}}
	e := apiErrorFromResponse(&apiResponse{Status: http.StatusServiceUnavailable, Value: map[string]any{"error": apiError}})
	e.requestSent = true
	withIdempotencyRetryContext(e, "flint-cli-abc")
	result := app.mcpCommandError(cmd, map[string]any{"order_id": "ord_fixture", "_flint": map[string]any{"idempotency_key": "flint-cli-abc"}}, defaultOptions(), mcpCallResult{value: mcpCLIErrorEnvelope(e), cliError: e, exit: e.ExitCode}, app.mcpPolicy(defaultOptions()), "")
	value := mcpErrorJSON(t, result)
	if !reflect.DeepEqual(value["error"], apiError) {
		t.Fatalf("API error changed: %#v", value)
	}
	if lookupPathValue(value, "cli.idempotency_key") != "flint-cli-abc" {
		t.Fatalf("retry key lost: %#v", value)
	}
	actions, _ := json.Marshal(lookupPathValue(value, "cli.next_actions"))
	if !strings.Contains(string(actions), "idempotency_key") || !strings.Contains(string(actions), "flint-cli-abc") {
		t.Fatalf("retry advice lacks reusable key: %s", actions)
	}
}

func TestMCPSuccessfulResultsCarryWarnings(t *testing.T) {
	server, _ := newMCPTestAPI(t, "sandbox")
	app, _, _ := testApp(t, server.URL)
	// History cannot be written, which the CLI reports as a warning.
	if err := os.Mkdir(filepath.Join(app.ConfigDir, "history.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	result := mcpCall(t, app, defaultOptions(), "customers.create", map[string]any{"email": "warnings@example.com"})
	content := result["content"].([]map[string]any)
	last := content[len(content)-1]["text"].(string)
	if result["isError"] == true || !strings.Contains(last, "Warning: ") || !strings.Contains(last, "could not record resource history") {
		t.Fatalf("result = %#v", result)
	}
	if _, ok := mcpResultJSON(t, result).(map[string]any)["data"]; !ok {
		t.Fatal("warnings must not change command envelope")
	}
}

func TestMCPSupportsProtocol20241105(t *testing.T) {
	app, _, _ := testApp(t, "")
	response := app.handleMCP(jsonRPCRequest{JSONRPC: "2.0", ID: 1, Method: "initialize", Params: map[string]any{
		"protocolVersion": "2024-11-05", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "t", "version": "1"},
	}}, defaultOptions())
	if got := lookupPathValue(response, "result.protocolVersion"); got != "2024-11-05" {
		t.Fatalf("negotiated %v", got)
	}
	tools, _ := mcpListedTools(t, app, defaultOptions(), "2024-11-05")
	for _, tool := range tools {
		if _, ok := tool["annotations"]; ok {
			t.Fatalf("2024-11-05 tool %s has annotations, which arrived in 2025-03-26", tool["name"])
		}
		if _, ok := tool["title"]; ok {
			t.Fatalf("2024-11-05 tool %s has a title", tool["name"])
		}
	}
}

func TestMCPDoesNotExposeLegacyToolSurface(t *testing.T) {
	app := discoveryFixture(t)
	for _, name := range []string{"api", "help", "schema_input", "customers.list", "payment-intents_create", "customers_list", "refunds_create", "version"} {
		response := app.handleMCP(jsonRPCRequest{JSONRPC: "2.0", ID: 1, Method: "tools/call", Params: map[string]any{"name": name}}, defaultOptions())
		if lookupPathValue(response, "error.code") != -32602 || !strings.Contains(fmt.Sprint(response["error"]), "flint_search") {
			t.Fatalf("legacy tool %s: %#v", name, response)
		}
	}
	for _, input := range []map[string]any{{"operation": "customers.list", "_flint": map[string]any{"all": true}}, {"operation": "customers.list", "arguments": map[string]any{"_flint": map[string]any{"all": true}}}} {
		result := mcpCall(t, app, defaultOptions(), "flint_read", input)
		if result["isError"] != true {
			t.Fatal(result)
		}
	}
}

func TestMCPEventCatalogIsCompactAndFilterable(t *testing.T) {
	app, _, _ := testApp(t, "")
	events := mcpCall(t, app, defaultOptions(), "flint_help", map[string]any{"topic": "events"})
	if text := mcpResultText(events); events["isError"] == true || len(text) > 64<<10 || (!strings.Contains(text, "payment_intent") || !strings.Contains(text, "succeeded")) {
		t.Fatalf("events: %.500s", text)
	}
	payload := mcpCall(t, app, defaultOptions(), "flint_describe", map[string]any{"event": "payment_intent.succeeded"})
	if payload["isError"] == true || !strings.Contains(mcpResultText(payload), "payment_intent") {
		t.Fatal(mcpResultText(payload))
	}
}

func TestMCPRefusesOversizedReadResults(t *testing.T) {
	read := &Command{CanonicalName: "customers.list"}
	big := map[string]any{"data": strings.Repeat("x", mcpMaxResultBytes)}
	refused := mcpResultTooLarge(read, nil, big)
	if refused == nil || !strings.Contains(mcpResultText(refused), "select") {
		t.Fatalf("oversized read = %#v", refused)
	}
	if mcpResultTooLarge(&Command{CanonicalName: "customers.create", Mutation: true}, nil, big) != nil {
		t.Fatal("a completed write must return its result")
	}
}

func TestMCPCallsReportProgress(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/auth-context" {
			fmt.Fprint(w, authContextJSON("sandbox"))
			return
		}
		next := "page_2"
		if r.URL.Query().Get("page_token") == "page_2" {
			next = ""
		}
		fmt.Fprintf(w, `{"data":[{"customer_id":"cus_%s"}],"next_page_token":%q,"request_id":"req_list"}`, r.URL.Query().Get("page_token"), next)
	}))
	t.Cleanup(server.Close)
	app, _, _ := testApp(t, server.URL)
	conn := startMCPTestConn(t, app, defaultOptions())
	conn.initialize(`{}`)
	conn.send(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"flint_read","arguments":{"operation":"customers.list","all":true},"_meta":{"progressToken":"tok"}}}`)
	var progress []map[string]any
	for {
		message := conn.next()
		if message["method"] == "notifications/progress" {
			progress = append(progress, message)
			continue
		}
		if fmt.Sprint(message["id"]) != "5" || lookupPathValue(message, "result.isError") == true {
			t.Fatalf("response = %#v", message)
		}
		break
	}
	if len(progress) == 0 || lookupPathValue(progress[0], "params.progressToken") != "tok" || !strings.Contains(fmt.Sprint(lookupPathValue(progress[0], "params.message")), "page") {
		t.Fatalf("progress = %#v", progress)
	}
	if exit := conn.close(); exit != ExitOK {
		t.Fatalf("exit=%d", exit)
	}
}

func TestMCPDiscoveryWithLazyRegistry(t *testing.T) {
	app, _, _ := testApp(t, "")
	app.Registry = newLocalRegistry()
	tools, _ := mcpListedTools(t, app, defaultOptions(), latestMCPProtocolVersion)
	if len(tools) != 5 {
		t.Fatalf("lazy discovery tools: %#v", tools)
	}
}

func TestMCPErrorEnvelopePreservesCoreDetailsAndRemediation(t *testing.T) {
	cmd, _ := NewRegistry().ByName("customers.create")
	apiError := map[string]any{"type": "unavailable_error", "code": "SERVICE_UNAVAILABLE", "message": "Unavailable.", "details": []any{map[string]any{"existing": "preserved"}}, "remediation": map[string]any{"retry": "same_request", "next_actions": []any{map[string]any{"reason_message": "Retry with --timeout 1m."}}}}
	e := apiErrorFromResponse(&apiResponse{Status: http.StatusServiceUnavailable, Value: map[string]any{"error": apiError}})
	e.requestSent = true
	withIdempotencyRetryContext(e, "flint-cli-retry-test")
	result := mcpCommandError(cmd, mcpCallResult{value: mcpCLIErrorEnvelope(e), cliError: e, exit: e.ExitCode}, mcpPolicy{}, "")
	value := mcpErrorJSON(t, result)
	if !reflect.DeepEqual(value["error"], apiError) {
		t.Fatalf("API error or remediation changed: %#v", value)
	}
	for path, want := range map[string]any{"cli.origin": "api", "cli.idempotency_key": "flint-cli-retry-test", "error.details.0.existing": "preserved"} {
		if got := lookupPathValue(value, path); got != want {
			t.Errorf("%s=%#v want=%#v", path, got, want)
		}
	}
	for _, field := range []string{"http_status", "retryable"} {
		if _, ok := value["error"].(map[string]any)[field]; ok {
			t.Errorf("CLI field added to API error: %s", field)
		}
	}
	for _, test := range []struct {
		code    string
		details any
	}{
		{"UNKNOWN_OPERATION", suggestionDetails("customer", []string{"customers"})},
		{"INVALID_REQUEST", []any{map[string]any{"code": "INVALID_VALUE", "param": "email", "message": "Invalid email."}}},
	} {
		t.Run(test.code, func(t *testing.T) {
			local := &CLIError{ExitCode: ExitUsage, Type: "usage_error", Code: test.code, Message: "Invalid input.", Details: test.details}
			result := mcpCommandError(cmd, mcpCallResult{value: mcpCLIErrorEnvelope(local), cliError: local, exit: ExitUsage}, mcpPolicy{}, "")
			value := mcpErrorJSON(t, result)
			if lookupPathValue(value, "error.code") != test.code || lookupPathValue(value, "cli.origin") != "cli" {
				t.Fatalf("local code lost: %#v", value)
			}
		})
	}
}
