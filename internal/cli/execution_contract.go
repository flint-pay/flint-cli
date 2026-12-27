package cli

import (
	"fmt"
	"sync"

	"github.com/flint-pay/flint-cli/internal/opindex"
)

// executionContract is attached to the effective command before authentication.
// A matched command has a complete, immutable policy and schema graph.
type executionContract struct {
	operation openAPIOperation
	policy    opindex.Entry
	index     *opindex.Index
	scopes    *opindex.ScopeRequirement
	schemas   map[string]map[string]any
	keyClass  string
	mediaType string
	challenge bool
	listen    *listenContracts
}

func invalidExecutionContract() *CLIError {
	return cliError(ExitSoftware, errorTypeInternal, "SCHEMA_SNAPSHOT_INVALID", "Could not resolve the operation in the embedded command catalog.")
}

var executionContracts sync.Map

func resolveExecutionCommand(cmd *Command) (result *Command, fail *CLIError) {
	if cmd.contract != nil || cmd.Local || unknownRawOperation(cmd) && !cmd.rawRouteMatched {
		return cmd, nil
	}
	// A malformed lazy frame is an internal catalog error even in a long-lived
	// caller such as MCP. No request has been sent at this boundary.
	defer func() {
		if recover() != nil {
			result, fail = nil, invalidExecutionContract()
		}
	}()
	op, found := openAPIOperationByID(cmd.OperationID)
	if !found || op.OperationID == "" || op.OperationID != cmd.OperationID {
		return nil, invalidExecutionContract()
	}
	index, err := scopeRequirementIndex()
	if err != nil {
		return nil, invalidExecutionContract()
	}
	policy, found := index.OperationSafety(cmd.OperationID)
	if !found || cmd.CanonicalName != "" && (policy.Method != cmd.Method || cmd.CanonicalName != "api" && policy.Path != cmd.APIPath) {
		return nil, invalidExecutionContract()
	}
	resolved := *cmd
	resolved.Security = op.Security
	if resolved.CanonicalName == "" {
		resolved.Method, resolved.APIPath = policy.Method, policy.Path
		resolved.InputSchema = requestSchemaName(op.RequestBody)
		resolved.OutputSchema = responseSchemaName(op.Responses)
	}
	cacheKey := [3]string{op.OperationID, resolved.InputSchema, resolved.OutputSchema}
	load, _ := executionContracts.LoadOrStore(cacheKey, sync.OnceValues(func() (*executionContract, *CLIError) {
		scopes := operationScopeRequirement(op)
		if scopes != nil {
			if scopes.Mode != "any" && scopes.Mode != "all" {
				return nil, invalidExecutionContract()
			}
			for _, scope := range scopes.Scopes {
				if _, ok := catalogScopes()[scope]; !ok {
					return nil, invalidExecutionContract()
				}
			}
		}
		record := &executionContract{operation: op, policy: policy, scopes: scopes, index: index, keyClass: operationKeyClass(op)}
		record.mediaType, _ = requestContentSchema(op.RequestBody)
		for _, parameter := range op.Parameters {
			record.challenge = record.challenge || parameter["name"] == challengeTokenHeader
		}
		record.schemas = commandSchemaGraph(&resolved, op, true, true)
		if op.OperationID == "streamWebhookEvents" {
			var e *CLIError
			record.listen, e = bindListenContracts()
			if e != nil {
				return nil, e
			}
		}
		return record, nil
	}))
	resolved.contract, fail = load.(func() (*executionContract, *CLIError))()
	if fail != nil {
		return nil, fail
	}
	switch resolved.CanonicalName {
	case "api":
		resolved.ResponseMediaType = responseMediaType(op)
	case "":
		// Composite commands validate their own step values.
	default:
		if op.RequestBody != nil && resolved.contract.mediaType == "application/json" {
			if _, err := requestBodyValidator(&resolved); err != nil {
				return nil, invalidExecutionContract()
			}
		}
	}
	return &resolved, nil
}

func (c *Command) operation() (openAPIOperation, bool) {
	if c.contract != nil {
		return c.contract.operation, true
	}
	return openAPIOperationByID(c.OperationID)
}

func (c *Command) resolveComponent(ref string) (map[string]any, bool) {
	name, ok := componentReferenceName(ref)
	if !ok {
		return nil, false
	}
	if c.contract == nil {
		return schemaComponent(name)
	}
	node, ok := c.contract.schemas[name]
	return node, ok
}

func (c *Command) safety() (opindex.Entry, error) {
	if c.contract != nil {
		return c.contract.policy, nil
	}
	index, err := scopeRequirementIndex()
	if err != nil {
		return opindex.Entry{}, err
	}
	policy, found := index.OperationSafety(c.OperationID)
	if !found {
		return opindex.Entry{}, fmt.Errorf("unknown operation %s", c.OperationID)
	}
	return policy, nil
}

// Internal multi-operation commands use the same preflight as named commands.
func commandForOperation(id string) (*Command, *CLIError) {
	return resolveExecutionCommand(&Command{OperationID: id})
}
