package cli

import (
	"encoding/json"
	"strings"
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

// Stream read resources can have metadata absent from delivered webhook bodies.
// Keep the properties published for this event, including new envelope fields.
func projectListenEnvelope(raw json.RawMessage, eventType string) (json.RawMessage, error) {
	schema, ok := schemaComponent("Webhook_" + strings.ReplaceAll(eventType, ".", "_") + "_merchant")
	if !ok {
		schema, _ = schemaComponent("MerchantWebhookEnvelope")
	}
	allowed := map[string]bool{}
	seen := map[string]bool{}
	var visit func(map[string]any)
	visit = func(node map[string]any) {
		if ref, ok := node["$ref"].(string); ok && !seen[ref] {
			seen[ref] = true
			target, _ := resolveComponentReference(ref)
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
