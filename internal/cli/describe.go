package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/flint-pay/flint-cli/internal/opindex"
	apispec "github.com/flint-pay/flint-cli/internal/spec"
)

type commandDescription struct {
	Command           string                    `json:"command,omitempty"`
	OperationID       string                    `json:"operation_id,omitempty"`
	Purpose           string                    `json:"purpose"`
	Method            string                    `json:"method,omitempty"`
	Path              string                    `json:"path,omitempty"`
	Required          []string                  `json:"required"`
	RequiredQuery     []string                  `json:"required_query_parameters,omitempty"`
	OptionalQuery     []string                  `json:"optional_query_parameters,omitempty"`
	RequiredHeaders   []string                  `json:"required_headers,omitempty"`
	RequiredEnv       []string                  `json:"required_environment,omitempty"`
	BodyMediaType     string                    `json:"body_media_type,omitempty"`
	BodyVariants      map[string][]string       `json:"required_by_variant,omitempty"`
	BodyRequired      bool                      `json:"body_required,omitempty"`
	RequiredBody      []string                  `json:"required_body_fields,omitempty"`
	BodyNotes         string                    `json:"body_notes,omitempty"`
	KeyFlags          []string                  `json:"key_flags"`
	Scope             *opindex.ScopeRequirement `json:"scope_requirement,omitempty"`
	ConditionalScopes []conditionalScope        `json:"conditional_scopes,omitempty"`
	RequiredMode      string                    `json:"required_mode,omitempty"`
	Effect            string                    `json:"effect"`
	Sensitive         bool                      `json:"sensitive"`
	Irreversible      bool                      `json:"irreversible"`
	ConfirmWhen       string                    `json:"confirm_when,omitempty"`
	LiveRule          string                    `json:"live_rule,omitempty"`
	ConfirmIn         []string                  `json:"confirm_in,omitempty"`
	Environment       EnvironmentAffinity       `json:"environment_affinity,omitempty"`
	Idempotency       string                    `json:"idempotency"`
	IdempotencyRule   string                    `json:"idempotency_rule"`
	ExampleKind       string                    `json:"example_kind"`
	Example           string                    `json:"example"`
}

func (a *App) localDescribe(cmd *Command, opts Options) int {
	words := opts.Positionals
	name := strings.Join(commandWords(words), ".")
	id := ""
	if len(words) == 1 {
		if command := apispec.OperationCommand(words[0]); command != "" {
			words = []string{command}
		} else if _, ok := openAPIOperationByID(words[0]); ok {
			id = words[0]
		}
	}
	var target *Command
	if id == "" {
		resolution := a.Registry.resolveWords(words)
		if resolution.Command == nil || len(resolution.Arguments) != 0 {
			return a.fail(usageError("UNKNOWN_COMMAND", "Unknown command or operation: "+name+". Run flint help search to find a command.", "command"), opts)
		}
		target = resolution.Command
		id = target.OperationID
	}
	description, err := describeCommand(target, id)
	if err != nil {
		return a.fail(cliError(ExitSoftware, errorTypeInternal, "SCHEMA_SNAPSHOT_INVALID", err.Error()), opts)
	}
	if opts.Output == "json" || opts.Field != "" || opts.JQ != "" || len(opts.Select) > 0 {
		return a.outputLocal(map[string]any{"data": description}, cmd, opts)
	}
	if _, err := fmt.Fprint(a.Stdout, description.text()); err != nil {
		return a.fail(networkError("OUTPUT_WRITE_FAILED", "Could not write command output.", err), opts)
	}
	return ExitOK
}

func describeCommand(cmd *Command, id string) (commandDescription, error) {
	d, operation, err := describeOperation(id)
	if err != nil {
		return d, err
	}
	raw := cmd == nil
	if raw {
		d.Purpose = operation.Summary
		cmd = &Command{
			OperationID: id, Method: d.Method, APIPath: d.Path,
			InputSchema: requestSchemaName(operation.RequestBody), Security: operation.Security,
			AuthRequired: metadataAuthRequired(operation.Security),
		}
		if cmd.AuthRequired {
			d.Environment = EnvironmentAffinityMerchant
		}
	} else {
		d.Command, d.Purpose = strings.Join(cmd.Path, " "), cmd.Description
		d.Environment = cmd.EnvironmentAffinity
		if len(cmd.Examples) > 0 {
			d.Example = cmd.Examples[0]
			if cmd.Mutation && cmd.Supports.DryRunClient && !cmd.Local && !strings.HasPrefix(d.Example, "flint schema ") {
				d.Example += " --dry-run=client"
				d.ExampleKind = "client dry run"
			}
		}
		if d.Example == "" {
			d.ExampleKind, d.Example = "inspect command help", d.Command+" --help"
		}
	}
	d.describeSafety(cmd)
	for _, arg := range cmd.Arguments {
		label := arg.Flag
		if arg.Positional > 0 {
			label = "<" + arg.Name + ">"
		}
		if arg.Required && label != "" && arg.BodyPath == "" {
			d.Required = append(d.Required, label)
		}
	}
	if cmd.Supports.Pagination {
		d.KeyFlags = append(d.KeyFlags, "--page-size N", "--page-token TOKEN")
		if !cmd.Stream {
			d.KeyFlags = append(d.KeyFlags, "--all")
		}
	}

	for _, parameter := range operation.Parameters {
		name, _ := parameter["name"].(string)
		if raw {
			switch parameter["in"] {
			case "path":
				d.Required = append(d.Required, "<"+name+">")
			case "query":
				if parameter["required"] == true {
					d.RequiredQuery = append(d.RequiredQuery, name)
				} else {
					d.OptionalQuery = append(d.OptionalQuery, name)
				}
			}
		}
		if parameter["required"] != true || parameter["in"] != "header" {
			continue
		}
		d.RequiredHeaders = append(d.RequiredHeaders, name)
		if name == challengeTokenHeader {
			d.RequiredEnv = append(d.RequiredEnv, challengeTokenEnvironment)
			d.Required = append(d.Required, challengeTokenEnvironment+" ("+name+" header)")
			if !raw && strings.HasPrefix(d.Example, "flint ") {
				d.Example = challengeTokenEnvironment + "=replace-with-challenge-token " + d.Example
			}
		}
	}
	if cmd.AuthRequired && id != "" {
		switch {
		case commandAudience(cmd) == "buyer" || operation.FlintAudience == "flint_hosted":
			credential := buyerCredentialName(cmd)
			if operation.FlintAudience == "flint_hosted" {
				credential = "Flint-hosted customer session token"
			} else if !raw {
				// Some buyer routes accept either a customer session or an invoice token.
				example := credential
				for _, requirement := range cmd.Security {
					if _, ok := requirement["CustomerSessionBearer"]; ok && credential != "customer session secret" {
						example = "customer session secret"
						credential = example + " or " + credential
						break
					}
				}
				d.Example = "FLINT_ACCESS_TOKEN=replace-with-" + strings.ReplaceAll(example, " ", "-") + " " + d.Example
				credential = "buyer credential, " + credential
			}
			d.RequiredEnv = append(d.RequiredEnv, "FLINT_ACCESS_TOKEN")
			d.Required = append(d.Required, "FLINT_ACCESS_TOKEN ("+credential+")")
		default:
			d.Required = append(d.Required, "Flint credential")
		}
	}
	var bodyProperties map[string]any
	if commandHasRequestBody(cmd) {
		media, schema := requestContentSchema(operation.RequestBody)
		view, err := argumentReader().Resolve(schema, "")
		if err != nil {
			return d, err
		}
		d.BodyRequired = operation.RequestBody["required"] == true
		d.BodyMediaType = media
		d.RequiredBody = slices.Sorted(slices.Values(mcpSchemaStrings(view.Schema["required"])))
		if media == "application/x-www-form-urlencoded" && view.Variants != nil {
			d.BodyVariants = view.Variants.Requires
		}
		d.KeyFlags = append(d.KeyFlags, "--input JSON")
		if raw {
			bodyProperties, _ = view.Schema["properties"].(map[string]any)
			d.BodyNotes = "Pass a JSON object to --input. Flint encodes form requests for you. Check the API contract for additional conditional requirements."
		} else {
			d.BodyNotes = "Only top-level unconditional body fields are listed. See flint schema input " + cmd.Name + " for nested and conditional requirements."
		}
	}
	if raw {
		slices.Sort(d.RequiredQuery)
		slices.Sort(d.OptionalQuery)
		err := d.rawExample(operation, bodyProperties)
		return d, err
	}
	const maxExtraFlags = 4
	for _, arg := range cmd.Arguments {
		if len(d.KeyFlags) >= maxExtraFlags || arg.Required || arg.Flag == "" || arg.Flag == "--input" ||
			slices.ContainsFunc(d.KeyFlags, func(flag string) bool { return strings.Fields(flag)[0] == arg.Flag }) {
			continue
		}
		d.KeyFlags = append(d.KeyFlags, arg.Flag)
	}
	return d, nil
}

func describeOperation(id string) (commandDescription, openAPIOperation, error) {
	d := commandDescription{
		OperationID: id, Required: []string{}, KeyFlags: []string{}, Effect: "write",
		Idempotency: "none", ExampleKind: "command",
	}
	var operation openAPIOperation
	if id != "" {
		operation, _ = openAPIOperationByID(id)
		d.RequiredMode = operation.FlintRequiredMode
		d.ConditionalScopes = operation.FlintConditionalScopes
		if id == "listSandboxes" {
			d.RequiredMode = "live"
		}
		index, err := scopeRequirementIndex()
		if err != nil {
			return d, operation, err
		}
		entry, ok := index.OperationSafety(id)
		if !ok {
			return d, operation, fmt.Errorf("operation %s is missing from the catalog", id)
		}
		d.Method, d.Path, d.Effect = entry.Method, entry.Path, entry.Kind
		d.Sensitive, d.Irreversible = entry.Sensitive, entry.Irreversible
		for _, env := range []string{"sandbox", "live", environmentUnverified} {
			if terminalConfirmationRequired(entry, env) {
				d.ConfirmIn = append(d.ConfirmIn, env)
			}
		}
	}
	return d, operation, nil
}

func (d *commandDescription) describeSafety(cmd *Command) {
	d.Scope = commandScopeRequirement(cmd)
	d.Idempotency = commandIdempotencyClass(cmd)
	if cmd.AuthRequired && d.Environment != EnvironmentAffinityNeutral && d.RequiredMode != "test" && !(cmd.Local && cmd.OperationID == "") {
		d.LiveRule = "Pass --live on every live request and whenever Flint can't verify the token's environment."
	}
	d.applyExecutionExceptions(cmd)
	switch d.Idempotency {
	case "required":
		d.Required = append(d.Required, "--idempotency-key KEY")
		d.IdempotencyRule = "Save a key before sending and reuse it with the same request on retry."
	case "optional":
		d.KeyFlags = append(d.KeyFlags, "--idempotency-key KEY")
		d.IdempotencyRule = "Flint generates a key if omitted. Supply a saved key to retry in a later invocation."
	case "route-dependent":
		d.KeyFlags = append(d.KeyFlags, "--idempotency-key KEY")
		if d.IdempotencyRule == "" {
			d.IdempotencyRule = "Inspect the operation ID for its key rule. Unknown writes are sent once."
		}
	case "internal":
		// The command supplies any keys itself.
	default:
		d.IdempotencyRule = "The operation has no idempotency-key option."
	}
	if len(d.ConfirmIn) > 0 || d.ConfirmWhen != "" {
		d.KeyFlags = append(d.KeyFlags, "--confirm")
	}
	if strings.Contains(d.LiveRule, "--live") && d.RequiredMode != "test" {
		d.KeyFlags = append(d.KeyFlags, "--live")
	}
}

// Composite commands can have effects beyond their first bound API operation.
func (d *commandDescription) applyExecutionExceptions(cmd *Command) {
	switch cmd.OperationID {
	case "authorizePartnerInstall":
		d.LiveRule = "Pass --live when the authorization query selects mode=live."
		d.Required = append(d.Required, "mode and state query parameters for partner installs")
	case "createInvoice":
		d.Irreversible = false
		d.ConfirmWhen = "When issue or scheduled_issue_at is supplied, creation can issue the invoice and requires confirmation. An unscheduled draft can be voided."
	case "revokeAPIKey":
		d.ConfirmWhen = "Revoking the active API key always requires confirmation."
	}
	switch cmd.CanonicalName {
	case "api":
		d.Effect, d.Idempotency = "write", "route-dependent"
		d.LiveRule = "Pass --live for live access when the selected route requires it."
		d.ConfirmWhen = "Depends on the route and environment."
	case "listen":
		d.Effect, d.Idempotency = "write", "internal"
		d.IdempotencyRule = "Flint generates a key when it creates a forwarding endpoint. Repairs use an expected version. There is no caller key flag."
		d.LiveRule = "Use --live with a live credential to print events. Forwarding requires a sandbox credential."
		d.KeyFlags = append(d.KeyFlags, "--forward-to URL", "--webhook-endpoint-id ID", "--event-type TYPE", "--max-events N", "--for DURATION")
		d.Example = cmd.Examples[len(cmd.Examples)-1]
	case "trigger":
		d.Idempotency = "route-dependent"
		d.IdempotencyRule = "Flint generates a run key. Save it and pass --idempotency-key to resume a resumable recipe. Other recipes reject a caller key."
		d.RequiredMode = "test"
		d.Required = append(d.Required, "<event_type> (unless --list)", "sandbox credential (unless --list)")
		d.KeyFlags = append(d.KeyFlags, "--list", "--dry-run=client", "--for DURATION")
	case "history":
		d.ConfirmWhen = "In non-interactive mode, --clear requires --confirm."
	case "auth.logout":
		d.ConfirmWhen = "Before revoking the session and deleting the active profile."
		d.Irreversible = true
	case "init", "auth.token", "auth.import":
		d.LiveRule = "Pass --live when using a live credential."
	case "auth.login", "auth.reauth":
		d.LiveRule = "Pass --live to request live access."
	case "context.switch":
		d.LiveRule = "Pass --live to select a live context by ID without an interactive prompt."
	case "mcp.serve":
		d.Idempotency = "internal"
		d.IdempotencyRule = "The operation and tool call decide the key rule."
		d.KeyFlags = append(d.KeyFlags, "--read-only", "--allow-live", "--allow-destructive")
	case "signup":
		d.Idempotency = "internal"
		d.IdempotencyRule = "Flint supplies keys for signup writes."
	case "schema.input":
		d.Effect = "read"
		d.Purpose = "Print the JSON Schema for a command's request body, or its documented body with --example"
	case "version", "completion", "__complete", "config.get", "config.validate", "help", "help.search", "support.open", "context.list",
		"schema.commands", "schema.command", "schema.output", "schema.errors", "schema.events", "describe":
		d.Effect = "read"
	}
}

func (d *commandDescription) rawExample(op openAPIOperation, props map[string]any) error {
	path := d.Path
	query := url.Values{}
	for _, param := range op.Parameters {
		if param["required"] != true {
			continue
		}
		name, _ := param["name"].(string)
		schema, _ := param["schema"].(map[string]any)
		switch param["in"] {
		case "path":
			path = strings.ReplaceAll(path, "{"+name+"}", url.PathEscape(describeExampleValue(name, schema)))
		case "query":
			query.Set(name, describeExampleValue(name, schema))
		}
	}
	if op.OperationID == "authorizePartnerInstall" {
		query.Set("mode", "test")
		query.Set("state", "replace-with-callback-state")
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	parts := []string{"flint", "api", strings.ToLower(d.Method), quoteRemediationArgument(path)}
	if d.BodyMediaType != "" {
		body := map[string]string{}
		for _, field := range d.RequiredBody {
			node, _ := props[field].(map[string]any)
			body[field] = describeExampleValue(field, node)
		}
		switch op.OperationID {
		case "exchangeOAuthToken":
			body["grant_type"] = "urn:ietf:params:oauth:grant-type:device_code"
			body["client_id"] = "flint-cli"
			body["device_code"] = "replace-with-approved-device-code"
		case "revokeOAuthToken":
			body["client_id"] = "flint-cli"
		}
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		parts = append(parts, "--input", quoteRemediationArgument(string(data)))
	}
	if d.Idempotency == "required" {
		parts = append(parts, "--idempotency-key", "saved-action-1")
	}
	d.ExampleKind = "replace sample values"
	if d.Effect == "write" || d.Method != "GET" {
		parts = append(parts, "--dry-run=client")
		d.ExampleKind = "client dry run with sample values"
	}
	if len(d.RequiredEnv) > 0 && slices.Contains(d.RequiredEnv, "FLINT_ACCESS_TOKEN") {
		parts = append([]string{"FLINT_ACCESS_TOKEN=replace-with-session-token"}, parts...)
		parts = append(parts, "--live")
	}
	d.Example = strings.Join(parts, " ")
	return nil
}

func describeExampleValue(name string, schema map[string]any) string {
	if example, ok := schema["example"].(string); ok {
		return example
	}
	if enum := mcpSchemaStrings(schema["enum"]); len(enum) > 0 {
		return enum[0]
	}
	switch name {
	case "redirect_uri":
		return "https://example.com/callback"
	case "scope":
		return "customers.read"
	}
	return "replace-with-" + strings.ReplaceAll(name, "_", "-")
}

func (d commandDescription) text() string {
	var out strings.Builder
	if d.Command != "" {
		fmt.Fprintln(&out, d.Command)
	}
	if d.Method != "" {
		fmt.Fprintln(&out, d.Method, d.Path)
	}
	fmt.Fprintln(&out, d.Purpose)
	if len(d.Required) > 0 {
		fmt.Fprintln(&out, "Required", strings.Join(d.Required, ", "))
	}
	if len(d.RequiredQuery) > 0 {
		fmt.Fprintln(&out, "Required query parameters", strings.Join(d.RequiredQuery, ", "))
	}
	if len(d.OptionalQuery) > 0 {
		fmt.Fprintln(&out, "Other query parameters", strings.Join(d.OptionalQuery, ", "))
	}
	if d.BodyRequired && len(d.RequiredBody) == 0 {
		fmt.Fprintln(&out, "Request body required.")
	}
	if len(d.RequiredBody) > 0 {
		label := "Required body fields"
		if d.BodyMediaType == "application/x-www-form-urlencoded" {
			label = "Required form fields"
		}
		fmt.Fprintln(&out, label, strings.Join(d.RequiredBody, ", "))
	}
	for _, variant := range slices.Sorted(maps.Keys(d.BodyVariants)) {
		fmt.Fprintln(&out, "Required for "+variant, strings.Join(d.BodyVariants[variant], ", "))
	}
	if d.BodyNotes != "" {
		fmt.Fprintln(&out, d.BodyNotes)
	}
	if len(d.KeyFlags) > 0 {
		fmt.Fprintln(&out, "Key flags", strings.Join(d.KeyFlags, ", "))
	}
	if d.Scope != nil {
		fmt.Fprintf(&out, "Scopes (%s) %s\n", d.Scope.Mode, strings.Join(d.Scope.Scopes, ", "))
	}
	for _, conditional := range d.ConditionalScopes {
		fmt.Fprintf(&out, "Scopes %s. %s\n", strings.Join(conditional.Scopes, ", "), conditional.When)
	}
	if d.RequiredMode != "" {
		fmt.Fprintln(&out, "Required mode", d.RequiredMode)
	}
	if d.LiveRule != "" {
		fmt.Fprintln(&out, d.LiveRule)
	}
	effect := d.Effect
	if d.Sensitive {
		effect += ", sensitive"
	}
	if d.Irreversible {
		effect += ", irreversible"
	}
	if len(d.ConfirmIn) > 0 && d.ConfirmWhen == "" {
		effect += ". Confirm in " + strings.Join(d.ConfirmIn, ", ")
	}
	fmt.Fprintln(&out, "Effect", effect)
	if d.ConfirmWhen != "" {
		fmt.Fprintln(&out, "Confirmation", d.ConfirmWhen)
	}
	fmt.Fprintf(&out, "Idempotency (%s) %s\n", d.Idempotency, d.IdempotencyRule)
	fmt.Fprintf(&out, "\nExample (%s)\n  %s\n", d.ExampleKind, d.Example)
	return out.String()
}
