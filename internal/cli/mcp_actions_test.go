package cli

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

func mcpActionAPIError(code, retry string, details []any) *CLIError {
	return apiErrorFromResponse(&apiResponse{Status: http.StatusForbidden, Headers: http.Header{}, Value: map[string]any{"error": map[string]any{"type": "authorization_error", "code": code, "message": "The request was refused.", "details": details, "remediation": map[string]any{"retry": retry}}}})
}

func TestMCPScopeActionsChooseCredentialSource(t *testing.T) {
	for _, source := range []string{"key", "login", "identity", "token"} {
		t.Run(source, func(t *testing.T) {
			app, _, _ := testApp(t, "")
			t.Setenv("FLINT_API_KEY", "")
			t.Setenv("FLINT_ACCESS_TOKEN", "")
			t.Setenv("FLINT_WORKLOAD_IDENTITY_ID", "")
			switch source {
			case "key":
				t.Setenv("FLINT_API_KEY", "flint_test_synthetic")
			case "identity":
				t.Setenv("FLINT_WORKLOAD_IDENTITY_ID", "wid_synthetic")
			case "token":
				t.Setenv("FLINT_ACCESS_TOKEN", "synthetic-access-token")
			}
			cmd := mustMCPTool(t, app, "refunds.create")
			e := mcpActionAPIError("INSUFFICIENT_SCOPE", "none", []any{map[string]any{"missing_scopes": []any{"commerce.refunds.write"}}})
			action := app.mcpNextActions(cmd, nil, defaultOptions(), app.mcpPolicy(defaultOptions()), e, "sandbox")[0]
			if action["actor"] != "user" || !strings.HasPrefix(fmt.Sprint(action["text"]), "Ask the user to") || !strings.Contains(fmt.Sprint(action["text"]), "commerce.refunds.write") {
				t.Fatal(action)
			}
			switch source {
			case "login":
				if !strings.Contains(fmt.Sprint(action["command"]), "flint reauth --scope commerce.refunds.write") {
					t.Fatal(action)
				}
			case "key":
				if action["url"] != dashboardAPIKeysURL || !strings.Contains(fmt.Sprint(action["text"]), "restricted API key") {
					t.Fatal(action)
				}
			default:
				if action["command"] != nil {
					t.Fatal(action)
				}
			}
		})
	}
}

func TestMCPScopeActionsHonorLiveOnlyMetadata(t *testing.T) {
	app, _, _ := testApp(t, "")
	cmd := mustMCPTool(t, app, "partner-apps.create")
	for _, facts := range []map[string]any{
		{"missing_scopes": []any{"developer.partner_apps.write"}},
		{"reason": "live_mode_required", "missing_scopes": []any{"future.scope"}},
		{"key_modes": []any{"live"}, "missing_scopes": []any{"future.scope"}},
	} {
		e := mcpActionAPIError("INSUFFICIENT_SCOPE", "none", []any{facts})
		action := app.mcpNextActions(cmd, nil, defaultOptions(), app.mcpPolicy(defaultOptions()), e, "sandbox")[0]
		if action["actor"] != "user" || !strings.Contains(fmt.Sprint(action["text"]), "cannot be added to a sandbox key") || action["command"] != nil {
			t.Fatal(action)
		}
	}
}

func TestMCPActionsRetryAndRecoveryUseCurrentTools(t *testing.T) {
	for _, typed := range []bool{false, true} {
		t.Run(fmt.Sprint(typed), func(t *testing.T) {
			app, _, _ := testApp(t, "")
			opts := defaultOptions()
			if typed {
				opts = mcpAllToolsOptions(t)
			}
			policy := app.mcpPolicy(opts)
			cmd := mustMCPTool(t, app, "customers.create")
			args := map[string]any{"name": "A 'quoted' name", "_flint": map[string]any{"idempotency_key": "same-key", "select": []any{"name"}}}
			before := cloneErrorJSON(args)
			e := mcpActionAPIError("RATE_LIMIT_EXCEEDED", "same_request", nil)
			e.HTTPStatus = 429
			e.idempotencyKey = "same-key"
			actions := app.mcpNextActions(cmd, args, opts, policy, e, "sandbox")
			call := actions[0]["call"]
			if !reflect.DeepEqual(call, app.mcpOperationCall(cmd, args, policy)) || !reflect.DeepEqual(args, before) {
				t.Fatalf("call=%v args=%v", call, args)
			}
			refund := mustMCPTool(t, app, "refunds.create")
			unknown := networkError("CLIENT_TIMEOUT", "The request timed out.", nil)
			unknown.requestSent = true
			unknown.Details = map[string]any{"outcome": "unknown", "idempotency_key": "refund-key"}
			actions = app.mcpNextActions(refund, map[string]any{"payment_intent_id": "pi_synthetic"}, opts, policy, unknown, "sandbox")
			read := actions[0]["call"].(map[string]any)
			want := "flint_read"
			if typed {
				want = "refunds_list"
			}
			if read["tool"] != want || !strings.Contains(fmt.Sprint(read["arguments"]), "refund-key") || !strings.Contains(fmt.Sprint(actions[0]["text"]), "same idempotency_key") {
				t.Fatal(actions)
			}
		})
	}
}

func TestMCPAPINextActionsMapRoutesAndPreserveHumanOwnership(t *testing.T) {
	app, _, _ := testApp(t, "")
	raw := map[string]any{"type": "api_error", "code": "ACTION_NOT_ALLOWED", "message": "Read the payment.", "remediation": map[string]any{"retry": "none", "next_actions": []any{
		map[string]any{"action_type": "get_payment_intent", "url": "/v1/payment-intents/pi_synthetic", "reason_message": "Read the payment intent."},
		map[string]any{"action_type": "get_order", "url": "/v1/orders/ord_synthetic", "reason_message": "Approve this action.", "requires_human_confirmation": true},
	}}}
	before := cloneErrorJSON(raw)
	e := apiErrorFromResponse(&apiResponse{Status: 409, Headers: http.Header{}, Value: map[string]any{"error": raw}})
	actions := app.mcpNextActions(mustMCPTool(t, app, "refunds.create"), nil, defaultOptions(), app.mcpPolicy(defaultOptions()), e, "sandbox")
	if len(actions) != 2 || actions[0]["actor"] != "agent" || actions[1]["actor"] != "user" || !strings.HasPrefix(fmt.Sprint(actions[1]["text"]), "Ask the user to") {
		t.Fatal(actions)
	}
	call := actions[0]["call"].(map[string]any)
	args := call["arguments"].(map[string]any)
	if call["tool"] != "flint_read" || args["operation"] != "payment-intents.get" || args["arguments"].(map[string]any)["payment_intent_id"] != "pi_synthetic" || !reflect.DeepEqual(raw, before) {
		t.Fatalf("actions=%v raw=%v", actions, raw)
	}
	// Narrow tool scopes must never offer an agent a call to an unavailable tool.
	policy := app.mcpPolicy(mcpServeOptions(t, "--tools", "refunds"))
	actions = app.mcpNextActions(mustMCPTool(t, app, "refunds.create"), nil, defaultOptions(), policy, e, "sandbox")
	if actions[0]["actor"] != "user" {
		t.Fatal(actions)
	}
}

func TestMCPDefiniteRefusalNeverOffersAutomaticResend(t *testing.T) {
	app, _, _ := testApp(t, "")
	cmd := mustMCPTool(t, app, "customers.create")
	e := mcpActionAPIError("ACTION_NOT_ALLOWED", "none", nil)
	args := map[string]any{"name": "Fixture", "_flint": map[string]any{"idempotency_key": "released-key"}}
	actions := app.mcpNextActions(cmd, args, defaultOptions(), app.mcpPolicy(defaultOptions()), e, "sandbox")
	for _, action := range actions {
		call, _ := action["call"].(map[string]any)
		if call["tool"] == "flint_write" || call["tool"] == "customers_create" || strings.Contains(fmt.Sprint(action), "same idempotency_key") {
			t.Fatal(actions)
		}
	}
}

func TestMCPRefreshAndReadRetriesDoNotLoseTheirResource(t *testing.T) {
	app, _, _ := testApp(t, "")
	policy := app.mcpPolicy(defaultOptions())
	cmd := mustMCPTool(t, app, "customers.update")
	e := mcpActionAPIError("VERSION_CONFLICT", "after_refresh", nil)
	e.HTTPStatus = 409
	actions := app.mcpNextActions(cmd, map[string]any{"customer_id": "cus_synthetic", "name": "Fixture"}, defaultOptions(), policy, e, "sandbox")
	call := actions[0]["call"].(map[string]any)
	if call["tool"] != "flint_read" || lookupPathValue(call, "arguments.operation") != "customers.get" || lookupPathValue(call, "arguments.arguments.customer_id") != "cus_synthetic" {
		t.Fatal(actions)
	}
	read := mustMCPTool(t, app, "customers.get")
	unavailable := mcpActionAPIError("SERVICE_UNAVAILABLE", "same_request", nil)
	unavailable.HTTPStatus = 503
	result := app.mcpCommandError(read, map[string]any{"customer_id": "cus_synthetic"}, defaultOptions(), mcpCallResult{cliError: unavailable, exit: unavailable.ExitCode}, policy, "")
	envelope := mcpErrorJSON(t, result)
	if lookupPathValue(envelope, "cli.outcome") != nil || lookupPathValue(envelope, "cli.next_actions.0.call.arguments.operation") != "customers.get" {
		t.Fatal(envelope)
	}
}

func TestMCPUnconfirmedOrderPayKeepsServerRecoveryRead(t *testing.T) {
	app, _, _ := testApp(t, "")
	cmd := mustMCPTool(t, app, "orders.pay")
	raw := map[string]any{
		"type": "conflict_error", "code": idempotencyOutcomeUnconfirmed, "message": "The payment outcome is unclear.",
		"remediation": map[string]any{"retry": "after_refresh", "next_actions": []any{
			map[string]any{"action_type": "list_order_payment_attempts", "method": "GET", "url": "/v1/orders/ord_synthetic/payment-attempts?idempotency_key=original-pay"},
		}},
	}
	e := apiErrorFromResponse(&apiResponse{Status: 409, Value: map[string]any{"error": raw}})
	withIdempotencyRetryContext(e, "original-pay")
	args := map[string]any{"order_id": "ord_synthetic"}
	opts := defaultOptions()
	actions := app.mcpNextActions(cmd, args, opts, app.mcpPolicy(opts), e, "sandbox")
	if len(actions) != 1 || strings.Contains(fmt.Sprint(actions), "Use a new idempotency_key") ||
		lookupPathValue(actions[0], "call.arguments.operation") != "orders.payment-attempts.list" ||
		lookupPathValue(actions[0], "call.arguments.arguments.idempotency_key") != "original-pay" {
		t.Fatal(actions)
	}
}

func TestMCPScopeAnyAndFutureModesDoNotForceLive(t *testing.T) {
	app, _, _ := testApp(t, "")
	cmd := mustMCPTool(t, app, "customers.get")
	for _, facts := range []map[string]any{
		{"missing_scopes": []any{"developer.partner_apps.write", "customers.read"}, "scope_mode": "any"},
		{"missing_scopes": []any{"future.scope"}, "key_modes": []any{"live", "future"}},
	} {
		e := mcpActionAPIError("INSUFFICIENT_SCOPE", "none", []any{facts})
		action := app.mcpNextActions(cmd, nil, defaultOptions(), app.mcpPolicy(defaultOptions()), e, "sandbox")[0]
		if strings.Contains(fmt.Sprint(action), "cannot be added to a sandbox key") {
			t.Fatal(action)
		}
	}
}

func TestMCPValidationActionsOnlyDescribeDeclaredVariants(t *testing.T) {
	app, _, _ := testApp(t, "")
	cmd := mustMCPTool(t, app, "refunds.create")
	for _, variant := range []string{"amount", "not-a-variant"} {
		args := map[string]any{"refund_type": variant}
		e := usageError("INVALID_REQUEST", "The arguments are invalid.", "refund_type")
		actions := app.mcpNextActions(cmd, args, defaultOptions(), app.mcpPolicy(defaultOptions()), e, "sandbox")
		call := actions[0]["call"].(map[string]any)
		if variant == "amount" && lookupPathValue(call, "arguments.variant") != "amount" {
			t.Fatal(actions)
		}
		if variant != "amount" && lookupPathValue(call, "arguments.variant") != nil {
			t.Fatal(actions)
		}
	}
}

func TestMCPUnknownOutcomeKeepsCredentialAndRecoveryActions(t *testing.T) {
	app, _, _ := testApp(t, "")
	cmd := mustMCPTool(t, app, "refunds.create")
	for _, code := range []string{"INSUFFICIENT_SCOPE", "INVALID_CREDENTIAL"} {
		refused := mcpActionAPIError(code, "none", []any{map[string]any{"missing_scopes": []any{"commerce.refunds.write"}}})
		history := requestHistory{sent: true, started: time.Now(), attempts: []*requestAttempt{{ErrorCode: "CLIENT_TIMEOUT"}, {ErrorCode: code}}, uncertain: networkError("CLIENT_TIMEOUT", "The first request timed out.", context.DeadlineExceeded)}
		unknown := history.finalError(context.Background(), refused, "POST", "/v1/refunds", "uncertain-refund-key")
		unknown.requestSent = true
		result := app.mcpCommandError(cmd, map[string]any{"payment_intent_id": "pi_synthetic", "refund_type": "full"}, defaultOptions(), mcpCallResult{cliError: unknown, exit: unknown.ExitCode}, app.mcpPolicy(defaultOptions()), "")
		envelope := mcpErrorJSON(t, result)
		if lookupPathValue(envelope, "cli.outcome") != "unknown" || lookupPathValue(envelope, "cli.idempotency_key") != "uncertain-refund-key" {
			t.Fatal(envelope)
		}
		actions := envelope["cli"].(map[string]any)["next_actions"].([]any)
		credential, recovery := false, false
		for _, item := range actions {
			action := item.(map[string]any)
			if action["actor"] == "user" {
				credential = true
			}
			if lookupPathValue(action, "call.arguments.operation") == "refunds.list" && strings.Contains(fmt.Sprint(action["text"]), "same idempotency_key") && lookupPathValue(action, "call.arguments.arguments.idempotency_key") == "uncertain-refund-key" {
				recovery = true
			}
		}
		if !credential || !recovery {
			t.Fatalf("%s lost guidance: %v", code, actions)
		}
	}
}

func TestMCPUnknownOperationRecoverySearchIsValid(t *testing.T) {
	app, _, _ := testApp(t, "")
	result := mcpCall(t, app, defaultOptions(), "flint_write", map[string]any{"operation": "refunds.creat"})
	envelope := mcpErrorJSON(t, result)
	call := lookupPathValue(envelope, "cli.next_actions.0.call").(map[string]any)
	if lookupPathValue(call, "arguments.query") != "refunds.creat" {
		t.Fatal(call)
	}
	query := call["arguments"].(map[string]any)
	followup := mcpCall(t, app, defaultOptions(), fmt.Sprint(call["tool"]), query)
	if followup["isError"] == true {
		t.Fatal(mcpResultText(followup))
	}
}

func TestMCPWrapperValidationDetailCodes(t *testing.T) {
	app, _, _ := testApp(t, "")
	for _, fixture := range []struct {
		input       map[string]any
		code, param string
	}{
		{map[string]any{}, "REQUIRED", "operation"},
		{map[string]any{"operation": 123}, "INVALID_VALUE", "operation"},
		{map[string]any{"operation": "customers.list", "arguments": false}, "INVALID_VALUE", "arguments"},
		{map[string]any{"operation": "customers.list", "arguments": "[]"}, "INVALID_VALUE", "arguments"},
	} {
		envelope := mcpErrorJSON(t, mcpCall(t, app, defaultOptions(), "flint_read", fixture.input))
		if lookupPathValue(envelope, "error.details.0.code") != fixture.code || lookupPathValue(envelope, "error.details.0.param") != fixture.param {
			t.Fatal(envelope)
		}
	}
}

func TestMCPProfileWriteLiveModeGuidanceDoesNotInventScopes(t *testing.T) {
	app, _, _ := testApp(t, "")
	cmd := mustMCPTool(t, app, "merchant.update")
	e := mcpActionAPIError("ACTION_NOT_ALLOWED", "none", []any{map[string]any{"reason": "live_mode_required"}})
	action := app.mcpNextActions(cmd, nil, defaultOptions(), app.mcpPolicy(defaultOptions()), e, "sandbox")[0]
	message := fmt.Sprint(action["text"])
	if !strings.Contains(message, "flint login --live --new-session") || strings.Contains(message, "these scopes") || !strings.Contains(message, "live context") {
		t.Fatal(action)
	}
}
