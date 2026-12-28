package cli

import (
	_ "embed"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

const mcpRedacted = "[REDACTED]"

// A schema marks credentials with ambiguous names such as url and key. The
// fallback also covers secret fields in untyped data, errors and newer responses.
func mcpSecretField(name string) bool {
	name = strings.ToLower(strings.ReplaceAll(name, "-", "_"))
	switch name {
	case "page_token", "next_page_token", "previous_page_token":
		return false
	case "secret_key", "authorization", "admission_code", "verification_code", "device_code", "user_code",
		"test_authorization_code", "live_authorization_code", "verification_uri_complete",
		"access_url", "access_link", "password", "private_key", "secrets",
		"clientsecret", "secretkey", "accesskey", "accesstoken", "refreshtoken", "signingsecret":
		return true
	}
	return name == "secret" || name == "token" || strings.HasSuffix(name, "_secret") ||
		strings.HasSuffix(name, "_token") || strings.HasSuffix(name, "_password")
}

var mcpCredentialPattern = regexp.MustCompile(`\b(?:(?:flint_(?:test|live|cses|cref)_|fpat_|fwat_)[A-Za-z0-9_~-]+|whsec_[A-Za-z0-9_+/-]+={0,2}|ckat_v1\.[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)*|eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+|(?:pi|seti)_[A-Za-z0-9]+_secret_[A-Za-z0-9_]+)`)

// APIKey.key_prefix is a display identifier containing only eight hex digits
// from the random part. Full keys in free-form fields still match the detector.
var mcpPublicKeyPrefix = regexp.MustCompile(`^flint_(?:test|live)_(?:int_)?[0-9a-fA-F]{8}$`)

var mcpMaskedAdmissionCode = regexp.MustCompile(`^\[REDACTED\][0-9A-Za-z]{4}$`)

const mcpInvoicePDFPath = "/data/content_base64"
const mcpGiftCardChallengeAction = "complete_gift_card_challenge"

func mcpRedactCredentialText(text string) string {
	return mcpCredentialPattern.ReplaceAllString(text, mcpRedacted)
}

func mcpCredentialURL(text string) bool {
	if !strings.HasPrefix(text, "https://") && !strings.HasPrefix(text, "http://") {
		return false
	}
	link, err := url.Parse(text)
	if err != nil {
		return false
	}
	if link.User != nil {
		return true
	}
	fragment, _ := url.ParseQuery(link.Fragment)
	for _, params := range []url.Values{link.Query(), fragment} {
		for name := range params {
			switch strings.ToLower(name) {
			case "x-amz-signature", "x-goog-signature", "signature", "sig":
				return true
			}
			if mcpSecretField(name) {
				return true
			}
		}
	}
	return false
}

func mcpObject(value any) map[string]any {
	object, _ := value.(map[string]any)
	return object
}

var mcpPointerEscape = strings.NewReplacer("~", "~0", "/", "~1")

func mcpSecretPath(parent, name string) string {
	return parent + "/" + mcpPointerEscape.Replace(name)
}

func mcpMaskSecret(name string, value any) string {
	if text, ok := value.(string); ok {
		if name == "secret_key" {
			for _, prefix := range []string{"flint_test_", "flint_live_"} {
				if strings.HasPrefix(text, prefix) && len(text) > len(prefix) {
					return prefix + "…"
				}
			}
		}
		if strings.HasPrefix(text, "whsec_") && len(text) > len("whsec_") {
			return "whsec_…"
		}
	}
	return mcpRedacted
}

// Keep selectors and jq paths usable without exposing any value in a
// protected container. MCP keeps its single marker for the whole field.
func maskedShape(value any) any {
	switch node := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(node))
		for key, item := range node {
			out[key] = maskedShape(item)
		}
		return out
	case []any:
		out := make([]any, len(node))
		for i, item := range node {
			out[i] = maskedShape(item)
		}
		return out
	default:
		return mcpRedacted
	}
}

func (s *responseSecrets) mask(value any, path string) any {
	fields := s.fields
	if _, isText := value.(string); isText && s.terminal && s.classes[path] == "link" {
		return value
	}
	if secret, present := fields[path]; present {
		if s.terminal {
			return maskedShape(secret)
		}
		return mcpMaskSecret(filepath.Base(path), secret)
	}
	switch node := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(node))
		for name, item := range node {
			child := mcpSecretPath(path, name)
			text, isString := item.(string)
			if text == mcpRedacted || (name == "admission_code" && mcpMaskedAdmissionCode.MatchString(text)) {
				// Keep the request display's existing mask and avoid saving it.
				delete(fields, child)
				out[name] = item
				continue
			}
			_, hasKeyID := node["api_key_id"].(string)
			if name == "key_prefix" && hasKeyID && mcpPublicKeyPrefix.MatchString(text) {
				if _, marked := fields[child]; !marked {
					out[name] = item
					continue
				}
			}
			if item != nil && (mcpSecretField(name) || (name == "api_key" && isString) ||
				s.terminal && terminalSecretField(name, node, path) ||
				(name == "url" && (strings.HasSuffix(path, "/gift_card_challenge") || node["action_type"] == mcpGiftCardChallengeAction))) {
				fields[child] = item
			}
			out[name] = s.mask(item, child)
		}
		return out
	case []any:
		out := make([]any, len(node))
		for i, item := range node {
			out[i] = s.mask(item, path+"/"+strconv.Itoa(i))
		}
		return out
	case string:
		message := strings.HasPrefix(path, "/error/") && (strings.HasSuffix(path, "/message") || strings.HasSuffix(path, "/reason_message"))
		if s.terminal && (message || path == "/error_description") && !mcpCredentialURL(node) {
			return redactText(node)
		}
		if mcpCredentialPattern.MatchString(node) || mcpCredentialURL(node) || s.terminal && terminalCredentialPattern.MatchString(node) {
			fields[path] = node
			return mcpRedacted
		}
	}
	return value
}

// Remove exact copies of captured credentials that also appear in messages
// or untyped fields. Longest first handles credentials with a shared prefix.
func (s *responseSecrets) secretEchoes() *strings.Replacer {
	unique := map[string]bool{}
	// A masked object can also contain public IDs, timestamps and labels.
	// Only its credential fields can contribute text to the replacement list.
	var collect func(string, any, bool)
	collect = func(path string, value any, secret bool) {
		switch node := value.(type) {
		case string:
			if secret && (len(node) >= 8 || s.terminal && len(node) >= 4) && node != mcpRedacted {
				unique[node] = true
			}
		case map[string]any:
			for key, item := range node {
				private := mcpSecretField(key) || s.terminal && terminalSecretField(key, node, path)
				collect(mcpSecretPath(path, key), item, private)
			}
		case []any:
			if s.terminal {
				for i, item := range node {
					collect(path+"/"+strconv.Itoa(i), item, false)
				}
			}
		}
	}
	for path, value := range s.fields {
		collect(path, value, true)
	}
	values := make([]string, 0, len(unique))
	for value := range unique {
		values = append(values, value)
	}
	sort.Slice(values, func(i, j int) bool { return len(values[i]) > len(values[j]) })
	pairs := make([]string, 0, len(values)*2)
	for _, value := range values {
		pairs = append(pairs, value, mcpRedacted)
	}
	return strings.NewReplacer(pairs...)
}

func (s *responseSecrets) removeEchoes(value any, path string) any {
	switch node := value.(type) {
	case map[string]any:
		for key, item := range node {
			node[key] = s.removeEchoes(item, mcpSecretPath(path, key))
		}
	case []any:
		for i, item := range node {
			node[i] = s.removeEchoes(item, path+"/"+strconv.Itoa(i))
		}
	case string:
		if !s.terminal || s.classes[path] != "link" {
			return s.echoes.Replace(node)
		}
	}
	return value
}

//go:embed testdata/secret-fields.tsv
var secretTable string

var secretClasses = sync.OnceValue(func() map[string]string {
	classes := map[string]string{}
	for _, row := range strings.Split(strings.TrimSpace(secretTable), "\n")[1:] {
		field, class, _ := strings.Cut(row, "\t")
		classes[field] = class
	}
	return classes
})

// A nil fields map asks for possible paths before sending. At runtime, inspect
// only present values, even across recursive refs and overlapping variants.
type responseSecrets struct {
	terminal bool
	classes  map[string]string
	fields   map[string]any
	echoes   *strings.Replacer
}

func (s *responseSecrets) mark(path, name string, value any) {
	class := secretClasses()[name]
	if class == "" {
		class = "mask"
	}
	s.classes[path] = class
	if s.fields != nil && !(s.terminal && class == "link") {
		s.fields[path] = value
	}
}

func (s *responseSecrets) schema(value any, path, name string, schema map[string]any, refs map[string]bool) {
	plan := s.fields == nil
	if schema == nil || !plan && value == nil {
		return
	}
	if schema["x-flint-secret"] == true || schema["format"] == "password" || name == "CheckoutGiftCardChallenge.url" || name == "CLIDeviceResponse.verification_uri_complete" {
		s.mark(path, name, value)
		return
	}
	if ref, _ := schema["$ref"].(string); ref != "" && !refs[ref] {
		if component, ok := resolveComponentReference(ref); ok {
			refs[ref] = true
			s.schema(value, path, strings.TrimPrefix(ref, "#/components/schemas/"), component, refs)
			delete(refs, ref)
		}
	}
	for _, keyword := range []string{"allOf", "anyOf", "oneOf"} {
		branches, _ := schema[keyword].([]any)
		for _, branch := range branches {
			s.schema(value, path, name, mcpObject(branch), refs)
		}
	}
	properties := mcpObject(schema["properties"])
	items := mcpObject(schema["items"])
	if plan {
		for key, child := range properties {
			s.schema(nil, mcpSecretPath(path, key), name+"."+key, mcpObject(child), refs)
		}
		if items != nil {
			s.schema(nil, path+"/*", name, items, refs)
		}
		return
	}
	switch node := value.(type) {
	case map[string]any:
		for key, item := range node {
			child := mcpObject(properties[key])
			if child == nil {
				child = mcpObject(schema["additionalProperties"])
			}
			if child != nil {
				s.schema(item, mcpSecretPath(path, key), name+"."+key, child, map[string]bool{})
			}
		}
	case []any:
		for i, item := range node {
			s.schema(item, path+"/"+strconv.Itoa(i), name, items, map[string]bool{})
		}
	}
}

func (s *responseSecrets) discover(operationID string, value any) {
	if operationID == "listen" {
		event, _ := mcpObject(value)["event_type"].(string)
		name := "Webhook_" + strings.ReplaceAll(event, ".", "_") + "_merchant"
		schema, _ := schemaComponent(name)
		s.schema(mcpObject(value)["payload"], "/payload", name, schema, map[string]bool{})
		return
	}
	op, _ := openAPIOperationByID(operationID)
	for status, response := range op.Responses {
		if strings.HasPrefix(status, "2") || s.terminal && mcpObject(value)["error"] != nil {
			content := mcpObject(mcpObject(response["content"])["application/json"])
			s.schema(value, "", operationID, mcpObject(content["schema"]), map[string]bool{})
		}
	}
	// Reads and archival share the creation schema but cannot issue a key.
	switch operationID {
	case "getTaxCalculationCallback", "listTaxCalculationCallbacks", "deleteTaxCalculationCallback":
		for path, class := range s.classes {
			if class == "save" {
				s.classes[path] = "mask"
			}
		}
	}
	// The CLI wraps binary and redirect responses in a JSON envelope.
	var key string
	switch operationID {
	case "getInvoicePDF", "getMeInvoicePDF":
		key = "content_base64"
	case "authorizePartnerInstall":
		key = "url"
	}
	if key != "" {
		if item := mcpObject(mcpObject(value)["data"])[key]; item != nil || s.fields == nil {
			s.mark("/data/"+key, operationID+"."+key, item)
		}
	}
}

func maskResponse(operationID string, value any, terminal bool) (any, *responseSecrets) {
	s := &responseSecrets{terminal: terminal, classes: map[string]string{}, fields: map[string]any{}}
	// The public document describes secret fields. Its schemas and examples
	// are data to pass through intact, including on raw API requests.
	if terminal && operationID == "getOpenAPISpec" && mcpObject(value)["error"] == nil {
		return value, s
	}
	s.discover(operationID, value)
	return s.redact(value), s
}

func (s *responseSecrets) redact(value any) any {
	masked := s.mask(value, "")
	s.echoes = s.secretEchoes()
	return s.removeEchoes(masked, "")
}

// Inspect the request separately. A rejected write can echo a supplied value
// in a message with no indication that it came from a secret field.
func maskRequest(operationID string, value any) (any, *responseSecrets) {
	s := &responseSecrets{terminal: true, classes: map[string]string{}, fields: map[string]any{}}
	op, _ := openAPIOperationByID(operationID)
	_, schema := requestContentSchema(op.RequestBody)
	s.schema(value, "", operationID, schema, map[string]bool{})
	if operationID == "exchangeOAuthToken" {
		if code := mcpObject(value)["code"]; code != nil {
			s.fields["/code"] = code
		}
	}
	return s.redact(value), s
}

// Keep MCP's established result format and credential detector. The terminal
// also handles opaque values in raw requests, errors, events and newer fields.
var terminalCredentialPattern = regexp.MustCompile(`\b(?:fcat_|fcrt_|flint_bag_|(?:cklt|ckms|ckmt|devsess)_v1\.)[A-Za-z0-9._~-]+`)

func terminalSecretField(name string, node map[string]any, path string) bool {
	name = strings.ToLower(strings.ReplaceAll(name, "-", "_"))
	if strings.HasSuffix(name, "_api_key") || strings.HasSuffix(name, "_secret_key") {
		return true
	}
	switch name {
	case "resolution_context", "client_session", "gift_card_codes", "gift_card_code", "license_key", "client_assertion", "cart_key":
		return true
	case "key":
		return node["license_key_id"] != nil || strings.Contains(path, "/license_key")
	case "code":
		return node["gift_card"] != nil || node["gift_card_id"] != nil || strings.Contains(path, "/gift_card_codes/")
	case "url":
		return strings.HasSuffix(path, "/upload") || strings.HasSuffix(path, "/gift_card_challenge")
	}
	return false
}

var secretPlans sync.Map

func responseSecretPlan(operationID string) map[string]string {
	if cached, ok := secretPlans.Load(operationID); ok {
		return cached.(map[string]string)
	}
	s := responseSecrets{classes: map[string]string{}}
	s.discover(operationID, nil)
	secretPlans.Store(operationID, s.classes)
	return s.classes
}

func maskedField(cmd *Command, field string) bool {
	parts := strings.Split(field, ".")
	path := ""
	for _, name := range parts {
		if mcpSecretField(name) || terminalSecretField(name, nil, path) || name == "api_key" && unknownRawOperation(cmd) {
			return true
		}
		if _, err := strconv.Atoi(name); err == nil {
			name = "*"
		}
		path = mcpSecretPath(path, name)
	}
	for pointer, class := range responseSecretPlan(cmd.OperationID) {
		relative := strings.TrimPrefix(strings.TrimPrefix(pointer, "/data/"), "*/")
		if class != "link" && strings.HasPrefix(path+"/", "/"+strings.TrimPrefix(relative, "/")+"/") {
			return true
		}
	}
	return false
}

func redactText(text string) string {
	return terminalCredentialPattern.ReplaceAllString(mcpRedactCredentialText(text), mcpRedacted)
}

func displayPath(path string) string {
	if mcpCredentialURL("https://example.com" + path) {
		path, _, _ = strings.Cut(path, "?")
	}
	return redactText(path)
}

func maskAPIError(value any, cmd *Command, credential string, body []byte) any {
	id := ""
	if cmd != nil {
		id = cmd.OperationID
	}
	masked, secrets := maskResponse(id, value, true)
	// A server can echo request credentials only in a free-form message.
	secrets.fields["credential"] = credential
	var input any
	if len(body) != 0 {
		if decodeJSONNumbers(body, &input) != nil {
			form, _ := url.ParseQuery(string(body))
			values := map[string]any{}
			for name := range form {
				values[name] = form.Get(name)
			}
			input = values
		}
		_, request := maskRequest(id, input)
		for path, field := range request.fields {
			secrets.fields["request"+path] = field
		}
	}
	secrets.echoes = secrets.secretEchoes()
	return secrets.removeEchoes(masked, "")
}
