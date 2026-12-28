package cli

import (
	"errors"
	"strings"

	"github.com/flint-pay/flint-cli/internal/opindex"
)

type mcpPolicy struct {
	allowLive        bool
	allowDestructive bool
	readOnly         bool
	credential       opindex.Credential
	index            *opindex.Index
}

func mcpBoolOption(opts Options, name string) bool {
	values := opts.Raw[name]
	return len(values) > 0 && values[len(values)-1] == "true"
}

func mcpPolicyFromOptions(opts Options) mcpPolicy {
	return mcpPolicy{
		allowLive:        mcpBoolOption(opts, "allow-live"),
		allowDestructive: mcpBoolOption(opts, "allow-destructive"),
		readOnly:         mcpBoolOption(opts, "read-only"),
	}
}

// Classification is offline: opening a server never introspects a credential to build tools/list.
func (a *App) mcpPolicy(opts Options) mcpPolicy {
	policy := mcpPolicyFromOptions(opts)
	_, policy.credential = activeCredentialClass()
	if a.mcpAuth != nil {
		policy.index = a.mcpAuth.index
	}
	if policy.index == nil {
		policy.index, _ = a.operationIndex()
	}
	return policy
}

func (p mcpPolicy) exposureReason(entry opindex.Entry) string {
	if !entry.MCP {
		return "credential_type"
	}
	if entry.Type != "operation" {
		return ""
	}
	if !p.credential.Allows(entry) {
		return "credential_type"
	}

	if p.readOnly && entry.Kind == "write" {
		return "read_only_server"
	}
	return ""
}

const (
	mcpMessageBlank mcpMessageKind = iota
	mcpMessageInvalid
	mcpMessageRequest
	mcpMessageNotification
	mcpMessageClientResponse
)

func mcpInstructions(policy mcpPolicy) string {
	mode := "Find operations with flint_search, check one with flint_describe, then run it with flint_read (reads) or flint_write (changes). Operation IDs follow Flint CLI commands, such as refunds.create."
	writes := "Give every write an idempotency_key and reuse it when you retry the same request after a timeout or network error; a new key can run the write twice. Operations that flint_describe marks confirm need confirm: true. In a sandbox, set it yourself after checking the effect with dry_run: true. In live mode the user must also approve each one; if they can't be asked, the call returns the command for them to run."
	if policy.allowDestructive {
		writes = "Give every write an idempotency_key and reuse it when you retry the same request after a timeout or network error; a new key can run the write twice. Operations that flint_describe marks confirm need confirm: true. Set it yourself after checking the effect with dry_run: true, in sandbox and live mode."
	}
	if policy.readOnly {
		writes = "This server is read-only: it has no write tool."
	}
	live := "This server refuses live (production) and unverified credentials. Only the user can allow them by restarting it with --allow-live."
	if policy.allowLive {
		live = "Live (production) access is on: pass live: true on each call that uses a live or unverified credential."
	}
	return strings.Join([]string{"Flint Pay server for the Flint API, using the credential the user started it with.", mode, "Money amounts are integer minor units: 2500 is 25.00 USD. Lists return one page, 10 resources unless you set page_size, and a next_page_token to pass as page_token. Use select to return only the fields you need.", writes, live, "A failed call returns {error, cli}. error is the Flint API error object. Follow error.remediation.retry and cli.next_actions; when a next action is for the user, stop and tell the user."}, " ")
}

// Resolve one indexed operation. Keep history.clear separate from the read,
// and never expose the CLI's profile-changing doctor --fix option.
func (a *App) mcpCommand(name string) (*Command, bool) {
	lookup := name
	if name == "history.clear" {
		lookup = "history"
	}
	cmd, ok := a.Registry.ByName(lookup)
	if !ok || cmd.CanonicalName != lookup {
		return nil, false
	}
	switch lookup {
	case "history":
		list, clear := mcpHistoryTools(cmd)
		if name == "history.clear" {
			return clear, true
		}
		return list, true
	case "doctor":
		doctor := *cmd
		doctor.Arguments = nil
		for _, arg := range cmd.Arguments {
			if arg.Name != "fix" {
				doctor.Arguments = append(doctor.Arguments, arg)
			}
		}
		return &doctor, true
	}
	return cmd, true
}

func mcpHistoryTools(history *Command) (*Command, *Command) {
	list := *history
	list.Arguments = nil
	for _, arg := range history.Arguments {
		if arg.Name != "clear" {
			list.Arguments = append(list.Arguments, arg)
		}
	}
	list.Description = "List recent Flint resource IDs recorded by this CLI"
	clear := list
	clear.Name, clear.CanonicalName = "history.clear", "history.clear"
	clear.Description = "Clear all recent Flint resource IDs recorded by this CLI"
	clear.Destructive = true
	clear.Supports = Supports{JSONOutput: history.Supports.JSONOutput, NoInput: history.Supports.NoInput}
	return &list, &clear
}

func containsString(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

var mcpSelectionSources = map[string]string{"flag": "a command-line flag", "environment": "the environment", "project": "the project's .flint/config.json", "profile": "the profile's saved settings"}

func licenseKeyMCPDescription(operationID string) string {
	switch operationID {
	case "validateLicenseKey":
		return "Check a full license key against up to 20 accepted product IDs, optionally for a stored activation ID. Read is_valid and invalid_reason even on HTTP 200. An API key is optional. Without one, the first product selects the merchant and environment, so MCP requires --allow-live and live: true."
	case "createLicenseKeyActivation":
		return "Register a device for a license key using its full key, accepted product IDs and device name. Reuse the same fingerprint for the same installation. Without a merchant credential, MCP requires live access and live: true because the product IDs can target live."
	case "releaseLicenseKeyActivation":
		return "Free a device slot by activation ID. Use a merchant credential with an empty body, or send the activation's full key and accepted product IDs. Without a merchant credential, MCP requires live access and live: true because the product IDs can target live."
	case "revealLicenseKey":
		return "Reveal an issued key by license key ID. Flint saves it in a private file for the user and audits the read."
	case "rotateLicenseKeyKey":
		return "Replace a generated key by license key ID. The old key stops working and all devices are released. Flint saves the new key in a private file for the user. No email is sent."
	case "createLicenseKeyPoolKeys":
		return "Add up to 1,000 distinct full keys to a pool. Set seller_authorization_confirmed to true after the seller confirms their right to sell the keys. Read each created or existing outcome. Reuse the same idempotency key to retry the same batch."
	}
	return ""
}

// mcpLeadingSentences returns up to two leading sentences within limit bytes,
func mcpStrings(value any) []string {
	var out []string
	switch values := value.(type) {
	case []string:
		out = append(out, values...)
	case []any:
		for _, item := range values {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
	}
	return out
}

func mcpAnySlice(value any) []any {
	values, _ := value.([]any)
	return values
}

// mcpSignupViolation refuses signup when it would replace the credential the
// human already saved for the server's profile.
func (a *App) mcpSignupViolation(opts Options) string {
	resolved, _, err := a.resolveConfig(opts)
	if err != nil {
		return "" // Signup reports the configuration problem itself.
	}
	existing, err := a.loadSavedCredential(resolved.ProfileName)
	if err != nil || strings.TrimSpace(existing) == "" {
		return ""
	}
	return "signup is not available here: profile " + resolved.ProfileName + " already has a saved Flint credential, and signup would replace it with a new account's key. Do not retry. The user already has a Flint login; if they want a new account, they can run flint signup in a terminal."
}

var errMCPLiveBlocked = errors.New("live access is disabled on this MCP server")

var mcpCredentialMessages = map[string]string{
	"API_KEY_REQUIRED":         "No Flint credential is configured for this MCP server.",
	"CREDENTIAL_LOOKUP_FAILED": "This MCP server could not read its configured Flint credential store.",
}
