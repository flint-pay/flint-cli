package cli

import (
	"fmt"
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
	d := commandDescription{
		OperationID: id, Required: []string{}, KeyFlags: []string{}, Effect: "local command",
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
			return d, err
		}
		entry, ok := index.OperationSafety(id)
		if !ok {
			return d, fmt.Errorf("operation %s is missing from the catalog", id)
		}
		d.Method, d.Path, d.Effect = entry.Method, entry.Path, entry.Kind
		d.Sensitive, d.Irreversible = entry.Sensitive, entry.Irreversible
		for _, env := range []string{"sandbox", "live", environmentUnverified} {
			if terminalConfirmationRequired(entry, env) {
				d.ConfirmIn = append(d.ConfirmIn, env)
			}
		}
	}
	if cmd == nil {
		// Some protocol and hosted-account operations have no dedicated CLI
		// invocation. Give an executable read-only example of how to inspect them.
		d.Purpose = operation.Summary
		d.ExampleKind, d.Example = "inspect API contract", "flint openapi get --output json"
		cmd = &Command{OperationID: id, Arguments: publicAPIArguments(d.Path, operation)}
	} else {
		d.Command, d.Purpose = strings.Join(cmd.Path, " "), cmd.Description
		d.Environment = cmd.EnvironmentAffinity
		if cmd.CanonicalName == "api" {
			d.Effect = "depends on the route"
		}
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
	d.Scope = commandScopeRequirement(cmd)
	d.Idempotency = commandIdempotencyClass(cmd)
	if cmd.CanonicalName == "api" {
		d.Idempotency = "route-dependent"
	}
	switch d.Idempotency {
	case "required":
		d.Required = append(d.Required, "--idempotency-key KEY")
		d.IdempotencyRule = "Save a key before sending and reuse it with the same request on retry."
	case "optional":
		d.KeyFlags = append(d.KeyFlags, "--idempotency-key KEY")
		d.IdempotencyRule = "Flint generates a key if omitted. Supply a saved key to retry in a later invocation."
	case "route-dependent":
		d.KeyFlags = append(d.KeyFlags, "--idempotency-key KEY")
		d.IdempotencyRule = "Inspect the operation ID for its key rule. Unknown writes are sent once."
	default:
		d.IdempotencyRule = "The operation has no idempotency-key option."
	}
	for _, arg := range cmd.Arguments {
		label := arg.Flag
		if arg.Positional > 0 {
			label = "<" + arg.Name + ">"
		}
		if arg.Required && label != "" && arg.BodyPath == "" {
			d.Required = append(d.Required, label)
		}
	}
	if len(d.ConfirmIn) > 0 {
		d.KeyFlags = append(d.KeyFlags, "--confirm")
	}
	if cmd.AuthRequired && d.Environment != EnvironmentAffinityNeutral && d.RequiredMode != "test" {
		d.KeyFlags = append(d.KeyFlags, "--live")
	}
	if cmd.Supports.Pagination {
		d.KeyFlags = append(d.KeyFlags, "--page-size N", "--page-token TOKEN")
		if !cmd.Stream {
			d.KeyFlags = append(d.KeyFlags, "--all")
		}
	}

	if commandHasRequestBody(cmd) {
		d.BodyRequired = operation.RequestBody["required"] == true
		d.RequiredBody = requiredBodyFields(cmd)
		if d.Command != "" {
			d.KeyFlags = append(d.KeyFlags, "--input JSON")
			d.BodyNotes = "Only top-level unconditional body fields are listed. See flint schema input " + cmd.Name + " for nested and conditional requirements."
		} else {
			d.BodyNotes = "See the API contract for nested, conditional, and non-JSON body requirements."
		}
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
	if d.BodyRequired && len(d.RequiredBody) == 0 {
		fmt.Fprintln(&out, "Request body required.")
	}
	if len(d.RequiredBody) > 0 {
		fmt.Fprintln(&out, "Required body fields", strings.Join(d.RequiredBody, ", "))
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
	effect := d.Effect
	if d.Sensitive {
		effect += ", sensitive"
	}
	if d.Irreversible {
		effect += ", irreversible"
	}
	if len(d.ConfirmIn) > 0 {
		effect += ". Confirm in " + strings.Join(d.ConfirmIn, ", ")
	}
	fmt.Fprintln(&out, "Effect", effect)
	fmt.Fprintf(&out, "Idempotency (%s) %s\n", d.Idempotency, d.IdempotencyRule)
	fmt.Fprintf(&out, "\nExample (%s)\n  %s\n", d.ExampleKind, d.Example)
	return out.String()
}
