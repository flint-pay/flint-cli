package cli

import (
	"context"
	"encoding/json"
	apispec "github.com/flint-pay/flint-cli/internal/spec"
	"strings"
	"sync"
)

func listenEndpointID(opts Options) string {
	return lastRawOption(opts, "webhook-endpoint-id")
}

func listenSelectedTypes(opts Options) []string {
	result := []string{}
	seen := map[string]bool{}
	for _, value := range opts.Raw["event-type"] {
		for _, item := range strings.Split(value, ",") {
			item = strings.TrimSpace(item)
			if item != "" && !seen[item] {
				result = append(result, item)
				seen[item] = true
			}
		}
	}
	return result
}

type listenContracts struct {
	byID   map[string]*Command
	fields map[string]map[string]bool
}

func bindListenContracts() (*listenContracts, *CLIError) {
	result := &listenContracts{byID: map[string]*Command{}, fields: map[string]map[string]bool{}}
	for _, id := range []string{"getWebhookEndpoint", "listWebhookEndpoints", "createWebhookEndpoint", "updateWebhookEndpoint", "signWebhookEndpointDelivery"} {
		command, e := commandForOperation(id)
		if e != nil {
			return nil, e
		}
		result.byID[id] = command
	}
	result.fields = listenProjectionFields()
	return result, nil
}

var listenProjectionFields = sync.OnceValue(func() map[string]map[string]bool {
	fields := map[string]map[string]bool{}
	merchant, ok := schemaComponent("MerchantWebhookEnvelope")
	if !ok {
		panic("missing merchant webhook envelope")
	}
	fields["MerchantWebhookEnvelope"] = listenEnvelopeFields(merchant)
	for _, name := range apispec.SchemaNames() {
		if strings.HasPrefix(name, "Webhook_") && strings.HasSuffix(name, "_merchant") {
			node, _ := schemaComponent(name)
			fields[name] = listenEnvelopeFields(node)
		}
	}
	return fields
})

func (source listenDeliverySource) context(ctx context.Context, id string) context.Context {
	if source.contracts == nil {
		return ctx
	}
	return context.WithValue(ctx, responseContractKey{}, source.contracts.byID[id])
}

// Stream read resources can have metadata absent from delivered webhook bodies.
func listenEnvelopeFields(schema map[string]any) map[string]bool {
	allowed := map[string]bool{}
	seen := map[string]bool{}
	var visit func(map[string]any)
	visit = func(node map[string]any) {
		if ref, ok := node["$ref"].(string); ok && !seen[ref] {
			seen[ref] = true
			target, ok := resolveComponentReference(ref)
			if !ok {
				panic("webhook envelope references a missing catalog schema")
			}
			visit(target)
		}
		properties, _ := node["properties"].(map[string]any)
		for name := range properties {
			allowed[name] = true
		}
		branches, _ := node["allOf"].([]any)
		for _, branch := range branches {
			child, _ := branch.(map[string]any)
			visit(child)
		}
	}
	visit(schema)
	return allowed
}

func projectListenEnvelope(raw json.RawMessage, eventType string) (json.RawMessage, error) {
	catalog := listenContracts{fields: listenProjectionFields()}
	return catalog.project(raw, eventType)
}

func (catalog *listenContracts) project(raw json.RawMessage, eventType string) (json.RawMessage, error) {
	allowed := catalog.fields["Webhook_"+strings.ReplaceAll(eventType, ".", "_")+"_merchant"]
	if allowed == nil {
		allowed = catalog.fields["MerchantWebhookEnvelope"]
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	changed := false
	for name := range body {
		if !allowed[name] {
			delete(body, name)
			changed = true
		}
	}
	if !changed {
		return raw, nil
	}
	return json.Marshal(body)
}
