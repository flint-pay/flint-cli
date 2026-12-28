package cli

import (
	"maps"
	"sync"

	"github.com/flint-pay/flint-cli/internal/opindex"
)

var fixtureOperationIndex = sync.OnceValues(func() (*opindex.Index, error) { return (&App{Registry: NewRegistry()}).operationIndex() })

func validateMCPArguments(cmd *Command, arguments map[string]any) *CLIError {
	return validateMCPToolArguments(cmd, arguments, mcpPolicy{allowLive: true, allowDestructive: true})
}

func validateMCPToolArguments(cmd *Command, arguments map[string]any, policy mcpPolicy) *CLIError {
	index, err := fixtureOperationIndex()
	if err != nil {
		return mcpDiscoverySnapshotError(err)
	}
	entry, ok := index.Lookup(cmd.CanonicalName)
	if !ok {
		return usageError("UNKNOWN_OPERATION", cmd.CanonicalName, "operation")
	}
	args, controls := maps.Clone(arguments), map[string]any{}
	names := mcpReadControls
	if entry.Kind == "write" {
		names = mcpWriteControls
	}
	for _, name := range names {
		if value, ok := args[name]; ok {
			controls[name] = value
			delete(args, name)
		}
	}
	_, inputErr := mcpValidateInputs(cmd, entry, args, controls, policy)
	return inputErr
}

// mcpOutputSchema describes legacy command envelopes for contract fixtures.
// Tools do not advertise an output schema or return structuredContent.
func mcpOutputSchema(cmd *Command) (map[string]any, *CLIError) {
	outputSchema, outputErr := commandSchema(cmd, false)
	if outputErr != nil {
		return nil, outputErr
	}
	if cmd.Stream {
		stream := mcpStreamOutputSchema()
		return stream, nil
	}
	variants := []any{outputSchema}
	if cmd.Supports.DryRunClient || cmd.Destructive {
		variants = append(variants, mcpPreviewOutputSchema())
	}
	if cmd.Supports.Field && cmd.Supports.Select && cmd.Supports.JQ {
		variants = append(variants, map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties":           map[string]any{"value": map[string]any{}},
			"required":             []string{"value"},
		})
	}
	return map[string]any{
		"$schema": "https://json-schema.org/draft/2020-12/schema",
		"type":    "object",
		"anyOf":   variants,
	}, nil
}

// Client dry runs and destructive previews return the prepared request instead
// of the API resource. Keep that envelope explicit in the tool's output union.
func mcpPreviewOutputSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"data"},
		"properties": map[string]any{
			"data": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"method", "path", "headers", "body", "persistent_side_effects"},
				"properties": map[string]any{
					"method": map[string]any{"type": "string"},
					"path":   map[string]any{"type": "string"},
					"headers": map[string]any{
						"type":       "object",
						"properties": map[string]any{"Idempotency-Key": map[string]any{"type": "string"}},
					},
					"body":                    map[string]any{},
					"persistent_side_effects": map[string]any{"const": false},
					"warnings":                map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
					"preview": map[string]any{
						"type":     "object",
						"required": []string{"permission_check", "reversibility", "affected_resources"},
						"properties": map[string]any{
							"permission_check":   map[string]any{"type": "object"},
							"reversibility":      map[string]any{"type": "object"},
							"affected_resources": map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
						},
					},
				},
			},
		},
	}
}

func mcpStreamOutputSchema() map[string]any {
	return map[string]any{
		"$schema":              "https://json-schema.org/draft/2020-12/schema",
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"records": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type":                 "object",
					"additionalProperties": true,
					"required":             []string{"type"},
					"properties": map[string]any{
						"type": map[string]any{"type": "string", "enum": []string{"version", "event", "listener", "ready", "gap", "withheld", "skipped", "forward", "reconnect", "disconnect", "checkpoint"}},
					},
				},
			},
		},
		"required": []string{"records"},
	}
}
