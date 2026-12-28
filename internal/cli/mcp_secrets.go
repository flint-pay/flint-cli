package cli

import (
	"fmt"
	"os"
	"path/filepath"
)

func (a *App) saveMCPSecrets(fields map[string]any) (string, error) {
	configDir, err := a.configDirectory()
	if err != nil {
		return "", err
	}
	dir, err := filepath.Abs(filepath.Join(configDir, "mcp-secrets"))
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	callDir, err := os.MkdirTemp(dir, "result-")
	if err != nil {
		return "", err
	}
	if content, ok := fields[mcpInvoicePDFPath].(string); ok && len(fields) == 1 {
		path := filepath.Join(callDir, "invoice.pdf")
		_, downloadErr := a.saveDownload(map[string]any{"data": map[string]any{
			"content_base64": content, "content_type": "application/pdf",
		}}, path)
		if downloadErr != nil {
			_ = os.Remove(callDir)
			return "", downloadErr
		}
		return path, nil
	}
	path := filepath.Join(callDir, "secrets.json")
	if err := writePrivateJSON(path, fields); err != nil {
		_ = os.Remove(callDir)
		return "", err
	}
	return path, nil
}

func maskMCPResult(operationID string, value any, warnings string) (any, string, map[string]any) {
	masked, secrets := maskResponse(operationID, value, false)
	return masked, secrets.echoes.Replace(mcpRedactCredentialText(warnings)), secrets.fields
}

func (a *App) mcpSecretNote(fields map[string]any) string {
	if len(fields) == 0 {
		return ""
	}
	path, err := a.saveMCPSecrets(fields)
	if err != nil {
		return "\nWarning: Flint could not save the redacted values. Check the result before retrying. Use your terminal or Dashboard to recover or reissue them."
	}
	return fmt.Sprintf("\nNote: Flint saved redacted values in %s. Only the user should open this file on the machine running Flint and delete it after use.", path)
}
