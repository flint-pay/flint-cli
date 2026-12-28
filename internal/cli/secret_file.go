package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// Reserve the actual destination before sending. Keep the descriptor open
// through the request, so another invocation cannot take the same name.
type secretFile struct {
	file  *os.File
	info  os.FileInfo
	saved bool
}

func (a *App) prepareSecrets(cmd *Command, opts *Options) *CLIError {
	if a.mcpGate != nil || opts.DryRunClient() {
		return nil
	}
	if opts.Field != "" && !opts.Reveal && !(revealsLicenseKey(cmd) && opts.Field == "key") && maskedField(cmd, opts.Field) {
		return revealRequired("field")
	}
	if invoicePDF(cmd.OperationID) && lastRawOption(*opts, "save-to") == "-" && !opts.Reveal {
		return revealRequired("save-to")
	}
	if opts.SecretsFile == "" {
		if opts.Reveal {
			return nil
		}
		needed := false
		for _, class := range responseSecretPlan(cmd.OperationID) {
			if class == "save" {
				needed = true
				break
			}
		}
		if !needed {
			return nil
		}
	}
	target, err := a.reserveSecrets(opts.SecretsFile)
	if err != nil {
		return configError("SECRETS_FILE_UNAVAILABLE", "Cannot create a private secrets file. Choose a new, writable path with --secrets-file or use --reveal. "+terminalSafe(err.Error()), err)
	}
	opts.secrets = target
	return nil
}

func revealRequired(flag string) *CLIError {
	return usageError("REVEAL_REQUIRED", "This output contains a hidden secret. Add --reveal to print it.", flag)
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
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("choose a directory without symbolic links instead of %s", dir)
	}
	// Check intermediate directories too. macOS exposes its temporary and
	// variable-data directories through standard /private aliases.
	for parent := filepath.Dir(dir); parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
		if runtime.GOOS == "darwin" && (parent == "/var" || parent == "/tmp") {
			continue
		}
		entry, err := os.Lstat(parent)
		if err != nil {
			return nil, err
		}
		if entry.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("choose a path without the symbolic link %s", parent)
		}
	}
	if path == "" && runtime.GOOS != "windows" && info.Mode().Perm() != 0700 {
		return nil, fmt.Errorf("%s must have mode 0700", dir)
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
	if s == nil {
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
	if id, ok := firstStringAt(data, "gift_card.gift_card_id", "sandbox.sandbox_id", "partner_app_id", "webhook_endpoint_id", "delivery_rate_callback_id", "tax_calculation_callback_id", "refund_id", "api_key_id", "demo_session_id", "customer_session_id", "checkout_session_id", "license_key_id", "file_id", "id"); ok {
		return id
	}
	return primaryHistoryID(value, historyPrefixForCommand(cmd.CanonicalName))
}

func (s *secretFile) write(record secretRecord, stream bool) error {
	if !s.sameFile() {
		return errors.New("the reserved file was moved or replaced")
	}
	if err := writeJSON(s.file, record); err != nil {
		return err
	}
	if err := s.file.Sync(); err != nil {
		return err
	}
	if !stream {
		if err := s.file.Close(); err != nil {
			return err
		}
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
			if secrets.classes[path] == "save" {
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
			stream := opts.streamCommand || opts.Paginate || opts.Output == "ndjson"
			alreadySaved := opts.secrets.saved
			if err := opts.secrets.write(record, stream); err != nil {
				fmt.Fprintln(a.Stderr, "Warning: Flint could not save the secrets. "+terminalSafe(err.Error()))
				if len(once) > 0 {
					fmt.Fprintln(a.Stderr, "Copy these one-time secrets now and keep them private.")
					_ = writeJSON(a.Stderr, once)
				}
			} else if !alreadySaved {
				fmt.Fprintln(a.Stderr, "Flint saved secrets in "+terminalSafe(opts.secrets.file.Name()))
			}
		}
	}
	if opts.Reveal {
		return value
	}
	// The dedicated reveal command exposes only the requested key. Other
	// credentials, including fields added by newer API versions, stay hidden.
	if revealsLicenseKey(cmd) {
		if key, ok := secrets.fields["/data/key"].(string); ok {
			mcpObject(resourceRoot(masked))["key"] = key
		}
	}
	return masked
}

func revealsLicenseKey(cmd *Command) bool {
	return cmd.OperationID == "revealLicenseKey" && cmd.CanonicalName != "api"
}

func invoicePDF(id string) bool {
	return id == "getInvoicePDF" || id == "getMeInvoicePDF"
}
