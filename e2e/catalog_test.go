package e2e_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/flint-pay/flint-cli/internal/cli"
	"github.com/flint-pay/flint-cli/internal/schemafixture"
	apispec "github.com/flint-pay/flint-cli/internal/spec"
)

func TestBuiltCLIExecutesEveryRemoteCommand(t *testing.T) {
	bin := buildCLI(t)
	workers := make(chan struct{}, 2)
	scopes := allAPIOperationScopes(t)
	for _, command := range cli.NewRegistry().Commands {
		command := command
		if command.Local || command.Stream {
			continue
		}
		t.Run(command.CanonicalName, func(t *testing.T) {
			t.Parallel()
			workers <- struct{}{}
			defer func() { <-workers }()
			environment := "sandbox"
			credential := "flint_test_exhaustive"
			if strings.HasPrefix(command.CanonicalName, "sandboxes.") {
				environment = "live"
				credential = "flint_live_exhaustive"
			}
			apiKey, accessToken := builtRemoteCredentials(command, credential)
			resourceCalls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if request.URL.Path == "/v1/auth-context" {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"data": map[string]any{
							"auth_type": "api_key", "api_key_id": "key_test", "environment": environment,
							"merchant_id": "mer_test", "sandbox_id": "test_test", "scopes": scopes,
						},
						"request_id": "req_auth", "meta": map[string]any{"api_version": "2026-02-01"},
					})
					return
				}
				resourceCalls++
				if command.ResponseMediaType != "" {
					w.Header().Set("Content-Type", command.ResponseMediaType)
					fmt.Fprint(w, "test file content")
					return
				}
				fmt.Fprint(w, `{"data":{"resource_id":"res_test","status":"succeeded","url":"https://example.com/result"},"request_id":"req_test"}`)
			}))
			defer server.Close()

			canonicalArgs := builtRemoteInvocation(command)
			input := builtInputBody(t, bin, command)
			canonicalExit, canonicalStdout, canonicalStderr := runBuiltCLI(
				t, bin, canonicalArgs, apiKey, accessToken, server.URL, input,
			)
			if canonicalExit != cli.ExitOK {
				t.Fatalf(
					"argv=%v exit=%d stdout=%s stderr=%s",
					canonicalArgs, canonicalExit, canonicalStdout, canonicalStderr,
				)
			}
			var output any
			if err := json.Unmarshal([]byte(canonicalStdout), &output); err != nil {
				t.Fatalf("stdout is not JSON: %v\n%s", err, canonicalStdout)
			}
			if command.CanonicalName != "auth.status" && resourceCalls == 0 {
				t.Fatal("built command made no API request")
			}

			for index, aliasPath := range command.AliasPaths {
				aliasArgs := append([]string(nil), aliasPath[1:]...)
				aliasArgs = append(aliasArgs, canonicalArgs[len(command.Path)-1:]...)
				aliasExit, aliasStdout, aliasStderr := runBuiltCLI(
					t, bin, aliasArgs, apiKey, accessToken, server.URL, input,
				)
				if aliasExit != canonicalExit || aliasStdout != canonicalStdout || aliasStderr != canonicalStderr {
					t.Fatalf(
						"compiled alias %s differs\ncanonical exit=%d stdout=%q stderr=%q\nalias exit=%d stdout=%q stderr=%q",
						command.Aliases[index],
						canonicalExit, canonicalStdout, canonicalStderr,
						aliasExit, aliasStdout, aliasStderr,
					)
				}
			}
		})
	}
}

func allAPIOperationScopes(t *testing.T) []string {
	t.Helper()
	var document struct {
		Paths map[string]map[string]struct {
			Scopes []string `json:"x-flint-required-scopes"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(apispec.OpenAPI(), &document); err != nil {
		t.Fatal(err)
	}
	set := make(map[string]bool)
	for _, methods := range document.Paths {
		for _, operation := range methods {
			for _, scope := range operation.Scopes {
				set[scope] = true
			}
		}
	}
	scopes := make([]string, 0, len(set))
	for scope := range set {
		scopes = append(scopes, scope)
	}
	sort.Strings(scopes)
	return scopes
}

func TestBuiltCLIExecutesEveryCommandAndAliasHelp(t *testing.T) {
	bin := buildCLI(t)
	registry := cli.NewRegistry()
	workers := make(chan struct{}, 2)
	for _, command := range registry.Commands {
		command := command
		t.Run(command.CanonicalName, func(t *testing.T) {
			t.Parallel()
			workers <- struct{}{}
			defer func() { <-workers }()
			assertBuiltCLIHelp(t, bin, command.Path[1:], command)
			for index, aliasPath := range command.AliasPaths {
				t.Run("alias-"+command.Aliases[index], func(t *testing.T) {
					assertBuiltCLIHelp(t, bin, aliasPath[1:], command)
				})
			}
		})
	}
}

func TestBuiltCLISchemaContainsEveryRegisteredCommand(t *testing.T) {
	bin := buildCLI(t)
	command := exec.Command(bin, "schema", "commands", "--output", "json")
	command.Env = append(os.Environ(), "FLINT_API_KEY=", "FLINT_NO_INPUT=1")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("schema commands: %v\n%s", err, output)
	}
	var envelope struct {
		Data []struct {
			CanonicalName string `json:"canonical_name"`
		} `json:"data"`
	}
	if err := json.Unmarshal(output, &envelope); err != nil {
		t.Fatalf("schema output is not JSON: %v\n%s", err, output)
	}
	registry := cli.NewRegistry()
	if len(envelope.Data) != len(registry.Commands) {
		t.Fatalf("schema commands=%d, registry commands=%d", len(envelope.Data), len(registry.Commands))
	}
	seen := make(map[string]bool, len(envelope.Data))
	for _, command := range envelope.Data {
		seen[command.CanonicalName] = true
	}
	for _, command := range registry.Commands {
		if !seen[command.CanonicalName] {
			t.Errorf("built CLI schema omitted %s", command.CanonicalName)
		}
	}
}

// The compiled matrix must use a credential accepted by each route.
func builtRemoteCredentials(command *cli.Command, merchantKey string) (string, string) {
	if !command.AuthRequired && len(command.Security) == 0 {
		return "", ""
	}
	for _, requirement := range command.Security {
		if _, merchant := requirement["BearerAuth"]; merchant {
			return merchantKey, ""
		}
	}
	for _, requirement := range command.Security {
		if _, customer := requirement["CustomerSessionBearer"]; customer {
			return "", "flint_cses_exhaustive"
		}
		if _, checkout := requirement["CheckoutSessionBearer"]; checkout {
			return "", "ckat_v1.exhaustive"
		}
	}
	if len(command.Security) > 0 {
		// Other session formats intentionally remain API-decided.
		return "", "session_exhaustive"
	}
	// Raw API calls resolve their route security inside the CLI.
	return merchantKey, ""
}

func runBuiltCLI(t *testing.T, bin string, argv []string, apiKey, accessToken, baseURL, stdin string) (int, string, string) {
	t.Helper()
	configHome := t.TempDir()
	process := exec.Command(bin, argv...)
	process.Env = append(
		os.Environ(),
		"FLINT_API_KEY="+apiKey,
		"FLINT_ACCESS_TOKEN="+accessToken,
		"FLINT_WORKLOAD_IDENTITY_ID=",
		"FLINT_BASE_URL="+baseURL,
		"FLINT_NO_INPUT=1",
		"XDG_CONFIG_HOME="+configHome,
		"HOME="+configHome,
		"AppData="+configHome,
	)
	process.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	process.Stdout = &stdout
	process.Stderr = &stderr
	err := process.Run()
	exit := 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("start built CLI: %v", err)
		}
		exit = exitErr.ExitCode()
	}
	return exit, stdout.String(), stderr.String()
}

// builtInputBody derives a --input body from the built CLI's own
// `schema input` output that stays valid once the invocation's flags merge in.
func builtInputBody(t *testing.T, bin string, command *cli.Command) string {
	t.Helper()
	if command.CanonicalName == "api" {
		return `{"input_marker":"present"}`
	}
	if command.CanonicalName == "orders.pay" {
		return `{}` // --payment-source-token supplies the whole body.
	}
	if command.CanonicalName == "checkout-sessions.create" {
		return `{"type":"quick_pay"}` // The invocation supplies the quick-pay item fields.
	}
	if command.CanonicalName == "payment-links.update" {
		return `{"expected_version":1,"line_items":[{"type":"custom_fixed","name":"Consulting","unit_price_money":{"amount":1000,"currency":"USD"}}]}`
	}
	output, err := exec.Command(bin, "schema", "input", command.CanonicalName, "--output", "json").Output()
	if err != nil {
		t.Fatalf("schema input %s: %v", command.CanonicalName, err)
	}
	var schema map[string]any
	if err := json.Unmarshal(output, &schema); err != nil {
		t.Fatal(err)
	}
	withoutRepeats := func(value any) map[string]any {
		raw, _ := json.Marshal(value)
		body := map[string]any{}
		_ = json.Unmarshal(raw, &body)
		if command.CanonicalName == "payment-intents.confirm" {
			delete(body, "payment_source_token")
			delete(body, "payment_method_id")
		}
		for _, argument := range command.Arguments {
			if omitBuiltFixtureArgument(command, argument) {
				continue
			}
			if command.CanonicalName == "payment-intents.confirm" && (argument.Name == "payment_method_id" || argument.Name == "payment_source_token") {
				continue
			}
			if argument.Repeat && argument.BodyPath != "" {
				delete(body, strings.Split(argument.BodyPath, ".")[0])
			}
		}
		return body
	}
	withFlags := func(body map[string]any) any {
		for _, argument := range command.Arguments {
			if omitBuiltFixtureArgument(command, argument) {
				continue
			}
			if command.CanonicalName == "payment-intents.confirm" && (argument.Name == "payment_method_id" || argument.Name == "payment_source_token") {
				continue
			}
			if argument.BodyPath == "" || argument.Name == "input" || argument.Positional > 0 || argument.Query != "" ||
				(command.CanonicalName == "payment-intents.create" && argument.Name == "order") {
				continue
			}
			var values []any
			for _, value := range builtArgumentValues(argument) {
				switch argument.Type {
				case "integer":
					values = append(values, json.Number(value))
				case "boolean":
					values = append(values, value == "true")
				default:
					values = append(values, value)
				}
			}
			// Repeatable paths were removed above, so the flags supply the whole list.
			var value any = values[len(values)-1]
			if argument.Repeat {
				value = values
			}
			body = setBuiltBodyPath(body, strings.Split(argument.BodyPath, "."), value).(map[string]any)
			if argument.ShortcutTagPath != "" {
				body = setBuiltBodyPath(body, strings.Split(argument.ShortcutTagPath, "."), argument.ShortcutTagValue).(map[string]any)
			}
		}
		// Mirror the CLI: payment link item flags describe a custom_fixed line item.
		if command.CanonicalName == "payment-links.create" {
			if items, _ := body["line_items"].([]any); len(items) > 0 {
				if item, ok := items[0].(map[string]any); ok && item["type"] == nil {
					item["type"] = "custom_fixed"
				}
			}
		}
		return body
	}
	value, err := schemafixture.MinimalMatching(schema, func(v any) any { return withFlags(withoutRepeats(v)) })
	if err != nil {
		t.Fatalf("%s: no input body is valid with the invocation's flags: %v", command.CanonicalName, err)
	}
	raw, err := json.Marshal(withoutRepeats(value))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// setBuiltBodyPath mirrors the CLI's body paths, where numeric segments
// address array elements.
func setBuiltBodyPath(container any, parts []string, value any) any {
	if len(parts) == 0 {
		return value
	}
	if index, err := strconv.Atoi(parts[0]); err == nil {
		list, _ := container.([]any)
		for len(list) <= index {
			list = append(list, nil)
		}
		list[index] = setBuiltBodyPath(list[index], parts[1:], value)
		return list
	}
	object, _ := container.(map[string]any)
	if object == nil {
		object = map[string]any{}
	}
	object[parts[0]] = setBuiltBodyPath(object[parts[0]], parts[1:], value)
	return object
}

func builtRemoteInvocation(command *cli.Command) []string {
	argv := append([]string(nil), command.Path[1:]...)
	for _, argument := range command.Arguments {
		if omitBuiltFixtureArgument(command, argument) {
			continue
		}
		if command.CanonicalName == "payment-intents.confirm" && (argument.Name == "payment_method_id" || argument.Name == "payment_source_token") {
			continue
		}
		if command.CanonicalName == "payment-intents.create" && argument.Name == "order" {
			continue
		}
		if argument.Name == "save_to" || (argument.Name == "file" && command.OperationID == "createLicenseKeyPoolKeys") {
			continue
		}
		values := builtArgumentValues(argument)
		if argument.Positional > 0 {
			argv = append(argv, values[0])
			continue
		}
		for _, value := range values {
			if argument.Type == "boolean" {
				argv = append(argv, argument.Flag+"="+value)
			} else {
				argv = append(argv, argument.Flag, value)
			}
		}
	}
	argv = append(argv, "--output", "json", "--timeout", "2s")
	if command.CanonicalName == "api" {
		argv = append(argv, "--confirm", "--idempotency-key", "saved-raw-action-1")
	}
	if command.Mutation {
		argv = append(argv, "--idempotency-key", "idem_compiled_exhaustive")
	}
	if command.Mutation || command.Destructive {
		argv = append(argv, "--confirm")
	}
	if strings.HasPrefix(command.CanonicalName, "sandboxes.") {
		argv = append(argv, "--live")
	}
	return argv
}

func omitBuiltFixtureArgument(command *cli.Command, argument cli.Arg) bool {
	if generatedBodyArgument(argument) {
		return true
	}
	// The catalog's checkout invocation exercises the quick-pay branch.
	return command.CanonicalName == "checkout-sessions.create" && slices.Contains(
		[]string{"order_id", "invoice_id", "invoice_schedule_entry_id", "return_resolution_id", "subscription_plan_id", "type"}, argument.Name)
}

func builtArgumentValues(argument cli.Arg) []string {
	// The catalog exercises all filters in normal list mode; follow has bounded tests.
	if argument.Name == "follow" {
		return []string{"false"}
	}
	if argument.Type == "boolean" {
		return []string{"true"}
	}
	if argument.Type == "time" {
		// Alias subprocesses start at different wall-clock instants. Use an
		// absolute value so their resolved-time notes can be compared exactly.
		return []string{"2026-07-23T11:00:00Z"}
	}
	value := argument.IDPrefix + "test"
	if argument.IDPrefix == "" {
		value = map[string]string{
			"access":               "restricted",
			"amount":               "2500",
			"cancellation_reason":  "abandoned",
			"capture_method":       "automatic",
			"command":              "customers.list",
			"confirmation_token":   "ctoken_test",
			"country":              "US",
			"created_after":        "2h",
			"created_before":       "2026-07-23T11:00:00Z",
			"currency":             "USD",
			"delivery_status":      "succeeded",
			"email":                "dev@example.com",
			"enabled_event":        "payment_intent.succeeded",
			"event_type":           "payment_intent.succeeded",
			"expected_version":     "3",
			"input":                "-",
			"item_name":            "Test item",
			"method":               "POST",
			"name":                 "Test",
			"page_size":            "2",
			"page_token":           "page_test",
			"path":                 "/v1/payment-intents",
			"payment_option":       "card",
			"payment_source_token": "pi_test=pm_card_visa",
			"quick_pay_name":       "Test",
			"reason":               "requested_by_customer",
			"refund_type":          "amount",
			"recipient_email":      "dev@example.com",
			"request_id":           "req_test",
			"scope":                "customers.read",
			"signing_method":       "jwt",
			"status":               "succeeded",
			"status_bucket":        "success",
			"price":                "2500",
			"purpose":              "link_guest_purchases",
			"delivery_mode":        "email",
			"transaction_purpose":  "services",
			"url":                  "https://example.com/webhooks/flint",
		}[argument.Name]
	}
	if value == "" {
		value = "test"
	}
	// Keep coherent union fixtures (restricted access with scopes, amount
	// refunds with money, and ACH options with a transaction purpose). Enum
	// publication must not replace those values with an unrelated first member.
	if len(argument.Enum) > 0 && !slices.Contains(argument.Enum, value) {
		value = argument.Enum[0]
	}
	if !argument.Repeat {
		return []string{value}
	}
	second := value + "_second"
	switch argument.Name {
	case "signing_method":
		second = "hmac"
	case "enabled_event", "event_type":
		second = "refund.created"
	case "payment_option":
		second = "ach_debit"
	case "payment_source_token":
		second = "pi_second=pm_card_mastercard"
	case "scope":
		second = "customers.write"
	}
	if len(argument.Enum) > 0 && !slices.Contains(argument.Enum, second) {
		if len(argument.Enum) == 1 {
			return []string{value}
		}
		second = argument.Enum[1]
		if second == value {
			second = argument.Enum[0]
		}
	}
	return []string{value, second}
}

func assertBuiltCLIHelp(t *testing.T, bin string, path []string, command *cli.Command) {
	t.Helper()
	argv := append(append([]string(nil), path...), "--help")
	process := exec.Command(bin, argv...)
	process.Env = append(os.Environ(), "FLINT_API_KEY=", "FLINT_NO_INPUT=1")
	output, err := process.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", strings.Join(argv, " "), err, output)
	}
	text := string(output)
	if !strings.Contains(text, "Usage:") || !strings.Contains(text, strings.Join(command.Path, " ")) {
		t.Fatalf("%s returned incomplete help:\n%s", strings.Join(argv, " "), text)
	}
	section := "Examples:"
	if command.CanonicalName == "help" {
		section = "Start here:"
	}
	if !strings.Contains(text, section) {
		t.Fatalf("%s omitted %s:\n%s", strings.Join(argv, " "), section, text)
	}
}

var builtCLI struct {
	once   sync.Once
	dir    string
	path   string
	output []byte
	err    error
}

func TestMain(m *testing.M) {
	exit := m.Run()
	if builtCLI.dir != "" {
		if err := os.RemoveAll(builtCLI.dir); err != nil {
			fmt.Fprintln(os.Stderr, "remove built CLI fixture:", err)
			exit = 1
		}
	}
	os.Exit(exit)
}

func buildCLI(t *testing.T) string {
	t.Helper()
	// Build lazily inside the first test so build time remains part of the
	// package deadline. Every invocation gets its own process and config.
	builtCLI.once.Do(func() {
		builtCLI.dir, builtCLI.err = os.MkdirTemp("", "flint-e2e-")
		if builtCLI.err != nil {
			return
		}
		name := "flint"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		builtCLI.path = filepath.Join(builtCLI.dir, name)
		builtCLI.output, builtCLI.err = buildCLIWithCatalog(builtCLI.path, "")
	})
	if builtCLI.err != nil {
		t.Fatalf("build CLI: %v\n%s", builtCLI.err, builtCLI.output)
	}
	return builtCLI.path
}

func generatedBodyArgument(argument cli.Arg) bool {
	return argument.BodyPath != "" && !strings.Contains(argument.BodyPath, ".") && argument.Name != "payment_source_token"
}

func sourceSchemaHash() (string, error) {
	raw, err := os.ReadFile("../internal/spec/openapi.json")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}

func buildCLIWithCatalog(path, overlay string) ([]byte, error) {
	hash, err := sourceSchemaHash()
	if err != nil {
		return nil, err
	}
	args := []string{"build", "-trimpath", "-buildvcs=false", "-ldflags", "-X main.schemaHash=" + hash, "-o", path}
	if overlay != "" {
		args = append(args, "-overlay", overlay)
	}
	return exec.Command("go", append(args, "../cmd/flint")...).CombinedOutput()
}

func TestBuiltCLIReportsPinnedSchemaHash(t *testing.T) {
	want, err := sourceSchemaHash()
	if err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runBuiltCLI(t, buildCLI(t), []string{"version", "--output", "json", "--field", "schema_hash"}, "", "", "http://127.0.0.1:1", "")
	if code != cli.ExitOK || strings.TrimSpace(stdout) != want {
		t.Fatalf("compiled schema hash: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}
