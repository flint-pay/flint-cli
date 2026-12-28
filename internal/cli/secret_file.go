package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Reserve the actual destination before sending. Keep the descriptor open
// through the request, so another invocation cannot take the same name.
type secretFile struct {
	file       *os.File
	info       os.FileInfo
	saved      bool
	reserveErr error
	writeErr   error
}

func (a *App) prepareSecrets(cmd *Command, opts *Options) *CLIError {
	if a.mcpGate != nil || opts.DryRunClient() || cmd.OperationID == "getOpenAPISpec" {
		return nil
	}
	if opts.Field != "" && !opts.Reveal && !printsSecret(cmd, strings.SplitN(opts.Field, ".", 2)[0]) && maskedField(cmd, opts.Field) {
		return fieldRevealRequired()
	}
	// A read is repeatable, even if its schema is shared with a write.
	if !cmd.Mutation || cmd.Method == "GET" || cmd.Method == "HEAD" || cmd.OperationID == "lookupLicenseKey" || cmd.OperationID == "validateLicenseKey" {
		return nil
	}
	if opts.SecretsFile == "" {
		if opts.Reveal {
			return nil
		}
		unknown := unknownRawOperation(cmd)
		if !unknown && !issuesSecret(cmd.OperationID) {
			return nil
		}
		if strings.EqualFold(os.Getenv("CI"), "true") || os.Getenv("FLINT_CLI_CONTAINER") == "true" {
			if !unknown && a.requestsSecret(cmd, opts) {
				return configError("SECRETS_DESTINATION_REQUIRED", "This command can issue a one-time secret. In CI or a container, pass --secrets-file PATH on persistent storage or --reveal before sending.", nil)
			}
			// An unexpected credential still needs an emergency handoff.
			// A temporary folder cannot preserve it.
			opts.secrets = &secretFile{reserveErr: errors.New("no persistent destination was provided")}
			return nil
		}
	}
	target, err := a.reserveSecrets(opts.SecretsFile)
	if err != nil {
		if opts.SecretsFile != "" || alwaysIssuesSecret(cmd.OperationID) {
			return configError("SECRETS_FILE_UNAVAILABLE", "Cannot create a private secrets file. Choose a new, writable path with --secrets-file or use --reveal. "+terminalSafe(err.Error()), err)
		}
		// Refunds, updates, and other conditional issuers often have nothing
		// to save. Report the failure only if a secret actually comes back.
		target = &secretFile{reserveErr: err}
	}
	opts.secrets = target
	return nil
}

func issuesSecret(id string) bool {
	for _, class := range responseSecretPlan(id) {
		if class == "save" {
			return true
		}
	}
	return false
}

// In ephemeral environments a shared response schema alone isn't enough
// to refuse a request. Inspect the same input and flag overrides we'll send.
func (a *App) requestsSecret(cmd *Command, opts *Options) bool {
	switch cmd.OperationID {
	case "createWebhookEndpoint", "updateWebhookEndpoint", "createSandbox":
	default:
		return true
	}
	if opts.Input != "" {
		body, err := a.readInput(opts.Input)
		if err != nil {
			return true
		}
		opts.preflightInput = body
	}
	if cmd.OperationID == "createSandbox" {
		if flag := lastRawOption(*opts, "issue-test-key"); flag != "" {
			issue, err := strconv.ParseBool(flag)
			return err != nil || issue
		}
		return opts.preflightInput["issue_test_key"] == true
	}
	for _, arg := range cmd.Arguments {
		if arg.BodyPath != "signing_methods" || arg.ArrayEdit == "remove" {
			continue
		}
		if values := argumentValues(arg, *opts); len(values) > 0 {
			return slices.Contains(values, "hmac")
		}
	}
	methods, _ := opts.preflightInput["signing_methods"].([]any)
	return slices.Contains(methods, any("hmac"))
}

// Check the first successful issuance. Replays can omit an expired secret.
func alwaysIssuesSecret(id string) bool {
	switch id {
	case "createAPIKey", "createDemoSession", "resetDemoSession", "createGiftCard", "rotateGiftCardCode",
		"rotatePartnerAppSecret", "rotateWebhookEndpointSecret", "rotateDeliveryRateCallbackSecret", "rotateTaxCalculationCallbackSecret":
		return true
	}
	return false
}

func fieldRevealRequired() *CLIError {
	return usageError("REVEAL_REQUIRED", "This output contains a hidden secret. Add --reveal to print it.", "field")
}

func (a *App) reserveSecrets(path string) (*secretFile, error) {
	dir := filepath.Dir(path)
	if path == "" {
		state, err := a.configDirectory()
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(state, "secrets")
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if path == "" {
		// A home or config directory may be linked. The managed secrets
		// directory itself must be a private directory, never a symlink.
		info, err := os.Lstat(dir)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() || runtime.GOOS != "windows" && info.Mode().Perm() != 0700 {
			return nil, fmt.Errorf("%s must be a private directory with mode 0700", dir)
		}
	}
	var file *os.File
	if path == "" {
		file, err = os.CreateTemp(dir, "result-*.json")
	} else {
		path, err = filepath.Abs(path)
		if err == nil {
			file, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		}
	}
	if err != nil {
		return nil, err
	}
	// Creation alone can succeed on a full volume. Force an actual write and
	// flush now. The first record will overwrite this short reservation.
	target := &secretFile{file: file}
	if target.info, err = file.Stat(); err == nil {
		err = file.Chmod(0600)
	}
	if err == nil {
		_, err = file.WriteString("{}\n")
	}
	if err == nil {
		err = file.Sync()
	}
	if err == nil {
		_, err = file.Seek(0, 0)
	}
	if err != nil {
		target.close()
		return nil, err
	}
	return target, nil
}

func (s *secretFile) sameFile() bool {
	info, err := os.Lstat(s.file.Name())
	return err == nil && os.SameFile(s.info, info)
}

func (s *secretFile) close() {
	if s == nil || s.file == nil {
		return
	}
	_ = s.file.Close()
	if !s.saved && s.sameFile() {
		_ = os.Remove(s.file.Name())
	}
}

type secretRecord struct {
	Operation  string         `json:"operation"`
	ResourceID string         `json:"resource_id"`
	CreatedAt  time.Time      `json:"created_at"`
	Fields     map[string]any `json:"fields"`
}

func secretResourceID(cmd *Command, value any) string {
	data := resourceRoot(value)
	if !unknownRawOperation(cmd) {
		// Prefer the resource declared by this operation. A related ID is
		// never a substitute when the expected field is missing.
		var field string
		switch cmd.OperationID {
		case "createGiftCard", "rotateGiftCardCode":
			field = "gift_card.gift_card_id"
		case "createSandbox":
			field = "sandbox.sandbox_id"
		case "rotateTaxCalculationCallbackSecret":
			field = "tax_calculation_callback_id"
		default:
			// Raw commands carry the matched operation but no output schema.
			schema := *cmd
			if schema.OutputSchema == "" {
				op, _ := openAPIOperationByID(cmd.OperationID)
				schema.OutputSchema = responseSchemaName(op.Responses)
			}
			field = mcpOwnIDField(&schema)
		}
		if field == "" {
			return ""
		}
		id, _ := firstStringAt(data, field)
		return id
	}
	// A newer raw route can have a resource ID the catalog doesn't know.
	var id string
	for name, field := range mcpObject(data) {
		if text, ok := field.(string); ok && text != "" && (name == "id" || isPublicResourceID(name)) {
			if id != "" {
				return "" // Ambiguous related IDs.
			}
			id = text
		}
	}
	return id
}

func (s *secretFile) write(record secretRecord) error {
	if s.reserveErr != nil {
		return s.reserveErr
	}
	if !s.sameFile() {
		return errors.New("the reserved file was moved or replaced")
	}
	if err := writeJSON(s.file, record); err != nil {
		return err
	}
	if err := s.file.Sync(); err != nil {
		return err
	}
	if err := s.file.Close(); err != nil {
		return err
	}
	if !s.sameFile() {
		return errors.New("the reserved file was moved or replaced")
	}
	s.saved = true
	return nil
}

func (a *App) terminalResponse(cmd *Command, opts Options, value any) any {
	// MCP collects its own private handoff from the full unprojected response.
	if a.mcpGate != nil || opts.Reveal && opts.secrets == nil {
		return value
	}
	masked, secrets := maskResponse(cmd.OperationID, value, true)
	if opts.secrets != nil && len(secrets.fields) != 0 {
		once := map[string]any{}
		for path, field := range secrets.fields {
			if secrets.classes[path] == "save" || unknownRawOperation(cmd) {
				once[path] = field
			}
		}
		fields := once
		if opts.SecretsFile != "" {
			fields = secrets.fields
		}
		if len(fields) > 0 {
			op := cmd.OperationID
			if op == "" {
				op = cmd.CanonicalName
			}
			record := secretRecord{op, secretResourceID(cmd, value), a.Now().UTC(), fields}
			if err := opts.secrets.write(record); err != nil {
				if opts.SecretsFile != "" {
					opts.secrets.writeErr = err
				} else {
					fmt.Fprintln(a.Stderr, "Warning: Flint could not save the secrets. "+terminalSafe(err.Error()))
				}
				if len(once) > 0 {
					fmt.Fprintln(a.Stderr, "Copy these one-time secrets now and keep them private.")
					_ = writeJSON(a.Stderr, once)
				}
			} else {
				fmt.Fprintln(a.Stderr, "Flint saved secrets in "+terminalSafe(opts.secrets.file.Name()))
			}
		}
	}
	if opts.Reveal {
		return value
	}
	// Restore only the fields this command exists to return.
	for path, field := range secrets.fields {
		name, direct := strings.CutPrefix(path, "/data/")
		if direct && printsSecret(cmd, name) {
			mcpObject(resourceRoot(masked))[name] = field
		}
	}
	return masked
}

func printsSecret(cmd *Command, name string) bool {
	if cmd.CanonicalName == "api" {
		return false
	}
	switch cmd.OperationID {
	case "revealLicenseKey":
		return name == "key"
	case "signWebhookEndpointDelivery":
		return name == "body" || name == "headers"
	}
	return false
}
