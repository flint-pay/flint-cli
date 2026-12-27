package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"

	apispec "github.com/flint-pay/flint-cli/internal/spec"
)

const unauthenticatedDryRunWarning = "No credential is configured. Scope, merchant-guard, and sandbox-guard checks were skipped for this client dry run."

func unknownRawOperation(cmd *Command) bool {
	return cmd != nil && cmd.CanonicalName == "api" && cmd.OperationID == ""
}

func embeddedSnapshotHash() string {
	return apispec.SnapshotHash()
}

func matchPublicOperation(method, path string) (openAPIOperation, bool) {
	op, found := matchPublicRoute(method, path)
	if !found {
		return op, false
	}
	return openAPIOperationByID(op.OperationID)
}

func matchPublicRoute(method, path string) (openAPIOperation, bool) {
	doc := loadOperationMetadata()
	parsed, parseErr := url.Parse(path)
	if parseErr != nil {
		return openAPIOperation{}, false
	}
	if operation, ok := doc.Paths[parsed.Path][strings.ToLower(method)]; ok {
		return operation, true
	}
	actual := strings.Split(parsed.Path, "/")
	bestScore := -1
	var best openAPIOperation
	for template, methods := range doc.Paths {
		parts := strings.Split(template, "/")
		if len(parts) != len(actual) {
			continue
		}
		matches := true
		score := 0
		for i, part := range parts {
			if part != actual[i] && !(strings.HasPrefix(part, "{") && actual[i] != "") {
				matches = false
				break
			}
			if !strings.HasPrefix(part, "{") {
				score++
			}
		}
		if matches {
			if operation, ok := methods[strings.ToLower(method)]; ok && score > bestScore {
				best, bestScore = operation, score
			}
		}
	}
	if bestScore < 0 {
		return openAPIOperation{}, false
	}
	return best, true
}

// Resolve raw API safety metadata before both flag validation and execution.
// OAuth authorization creates a grant even though its HTTP method is GET.
func resolveAPICommand(command *Command, opts Options) *Command {
	if command.CanonicalName != "api" || len(opts.Positionals) < 2 {
		return command
	}
	resolved := *command
	resolved.Method = strings.ToUpper(opts.Positionals[0])
	resolved.APIPath = opts.Positionals[1]
	resolved.Mutation = resolved.Method != "GET" && resolved.Method != "HEAD"
	resolved.Destructive = resolved.Method == "DELETE"
	if operation, ok := matchPublicRoute(resolved.Method, resolved.APIPath); ok {
		resolved.rawRouteMatched = true
		resolved.OperationID = operation.OperationID
		resolved.Security = operation.Security
		resolved.AuthRequired = metadataAuthRequired(operation.Security)
		resolved.Mutation = resolved.Mutation || operation.OperationID == "authorizePartnerInstall"
		resolved.Destructive = operation.FlintDestructive
	}
	// Raw request metadata is conservative; confirmation uses opindex safety.
	resolved.Sensitive = resolved.Mutation
	return &resolved
}

// An empty OpenAPI security alternative permits a request without any credential.
func metadataAuthRequired(security []map[string][]string) bool {
	for _, requirement := range security {
		if len(requirement) == 0 {
			return false
		}
	}
	return len(security) > 0
}

func optionalAuth(cmd *Command) bool {
	return !cmd.AuthRequired && merchantBearerRoute(cmd)
}

// merchantBearerRoute includes operations that also accept session credentials.
// An access token on a mixed route may still be a merchant OAuth token.
func merchantBearerRoute(command *Command) bool {
	for _, requirement := range command.Security {
		_, bearer := requirement["BearerAuth"]
		_, apiKey := requirement["ApiKeyHeader"]
		if bearer || apiKey {
			return true
		}
	}
	return false
}

func oauthAuthorizationEnvironment(command *Command, opts Options) string {
	if command.OperationID != "authorizePartnerInstall" {
		return ""
	}
	modes := opts.Raw["mode"]
	if command.CanonicalName == "api" {
		if parsed, err := url.Parse(command.APIPath); err == nil {
			modes = parsed.Query()["mode"]
		}
	}
	environment := ""
	for _, mode := range modes {
		// Repeated query parameters must not hide a live request behind a
		// later test value; API validation decides whether duplicates are valid.
		if mode == "live" {
			return "live"
		}
		if mode == "test" {
			environment = "sandbox"
		}
	}
	return environment
}

func (a *App) authenticateCommand(ctx context.Context, command *Command, opts Options, resolved ResolvedConfig) (string, string, authContextEnvelope, *CLIError) {
	ctx = withOAuthContext(ctx, resolved.ContextID)
	envelope := authContextEnvelope{}
	if command.OperationID != "" && command.contract == nil {
		var catalogErr *CLIError
		command, catalogErr = resolveExecutionCommand(command)
		if catalogErr != nil {
			return "", "", envelope, catalogErr
		}
	}
	if e := a.credentialClassError(command); e != nil {
		return "", "", envelope, e
	}
	if resolved.ContextID != "" && environmentCredentialActive() {
		return "", "", envelope, contextSessionRequired()
	}
	a.warnAmbiguousCredentials()
	token := strings.TrimSpace(os.Getenv("FLINT_ACCESS_TOKEN"))
	if strings.HasPrefix(token, "flint_test_") || strings.HasPrefix(token, "flint_live_") {
		return "", "", envelope, configError("API_KEY_IN_ACCESS_TOKEN", "Set FLINT_API_KEY for an API key. FLINT_ACCESS_TOKEN is for session and partner tokens.", nil)
	}
	// Partner tokens select an install with request headers. They cannot be
	// introspected with auth-context, and their mode is not encoded in the token.
	_, credential := activeCredentialClass()
	if command.AuthRequired && credential.Partner {
		baseURL, err := a.baseURLForCredential("flint_test_")
		if err != nil {
			return "", "", envelope, configError("INVALID_BASE_URL", err.Error(), err)
		}
		if opts.Live && resolved.SandboxGuard != "" {
			return "", "", envelope, usageError("CONFLICTING_FLAGS", "A live partner request cannot select a sandbox. Omit --sandbox and FLINT_SANDBOX, and remove any project sandbox_id.", "sandbox")
		}
		digest := sha256.Sum256([]byte(token + "\x00" + resolved.MerchantGuard + "\x00" + resolved.SandboxGuard))
		envelope.Data = AuthContext{AuthType: "session", Environment: environmentUnverified, MerchantID: resolved.MerchantGuard, SandboxID: resolved.SandboxGuard, CredentialScope: hex.EncodeToString(digest[:])}
		return token, baseURL, envelope, nil
	}
	checkoutSession := false
	for _, requirement := range command.Security {
		if _, ok := requirement["CheckoutSessionBearer"]; ok && strings.HasPrefix(token, "ckat_") {
			checkoutSession = true
		}
	}
	keyless := !command.AuthRequired && !optionalAuth(command)
	if keyless || token != "" || checkoutSession {
		mode := "sandbox"
		if opts.Live {
			mode = "live"
		}
		if requested := oauthAuthorizationEnvironment(command, opts); requested != "" {
			mode = requested
		}
		baseKey := "flint_test_"
		if opts.Live {
			baseKey = "flint_live_"
		}
		baseURL, err := a.baseURLForCredential(baseKey)
		if err != nil {
			return "", "", envelope, configError("INVALID_BASE_URL", err.Error(), err)
		}
		if keyless {
			token = ""
		}
		if command.CanonicalName == "auth.status" || (strings.HasPrefix(token, "fwat_") || listenForwarding(command, opts)) && !opts.DryRunClient() {
			authCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
			defer cancel()
			actual, authErr := a.fetchAuthContextResponse(authCtx, baseURL, token, opts.Debug)
			return token, baseURL, actual, authErr
		}
		credentialScope := ""
		if token != "" || checkoutSession {
			// Preserve existing bearer-token history scopes after retiring the two
			// checkout-secret fields from this credential encoding.
			digest := sha256.Sum256([]byte(token + "\x00\x00"))
			credentialScope = hex.EncodeToString(digest[:])
		}
		// An access token's format does not reveal its environment. Before a
		// merchant write or POST read, introspect CLI OAuth tokens so the call
		// uses the verified environment for live access and guard checks.
		// Partner tokens cannot be, so their environment stays unverified and
		// sensitive writes require confirmation as if they were live.
		verifyEnvironment := command.Mutation || command.Method == http.MethodPost
		if token != "" && !checkoutSession && verifyEnvironment && !opts.DryRunClient() && (merchantBearerRoute(command) || unknownRawOperation(command)) && oauthAuthorizationEnvironment(command, opts) == "" {
			authCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
			actual, introspectErr := a.fetchAuthContextResponse(authCtx, baseURL, token, opts.Debug)
			cancel()
			if introspectErr == nil {
				actual.Data.CredentialScope = credentialScope
				return token, baseURL, actual, nil
			}
			if introspectErr.ExitCode == ExitNetwork {
				return "", "", envelope, introspectErr
			}
			mode = environmentUnverified
		}
		// The selected route validates these tokens and their resource
		// authorization, but the CLI cannot check guards against them.
		if (token != "" || checkoutSession) && resolved.SandboxGuard != "" {
			return "", "", envelope, configError("SESSION_SANDBOX_GUARD_UNSUPPORTED", "Session credentials cannot verify a configured sandbox guard. Use an API key for guarded merchant commands.", nil)
		}
		if (token != "" || checkoutSession) && resolved.MerchantGuard != "" {
			return "", "", envelope, configError("SESSION_MERCHANT_GUARD_UNSUPPORTED", "Session credentials cannot verify a configured merchant guard. Use an API key for guarded merchant commands.", nil)
		}
		envelope.Data = AuthContext{Environment: mode, AuthType: "session", CredentialScope: credentialScope}
		return token, baseURL, envelope, nil
	}
	selection, err := a.selectCredential(resolved.ProfileName)
	key := selection.value
	if err != nil {
		return "", "", envelope, credentialStoreError("CREDENTIAL_LOOKUP_FAILED", "The credential could not be read from the selected credential store.", err)
	}
	if key == "" {
		if optionalAuth(command) {
			if resolved.ContextID != "" || resolved.MerchantGuard != "" || resolved.SandboxGuard != "" {
				return "", "", envelope, configError("CREDENTIAL_REQUIRED_FOR_GUARDS", "Use a merchant credential to verify the selected context, merchant, or sandbox. Anonymous license requests select their environment by product ID.", nil)
			}
			baseURL, err := a.baseURLForCredential("flint_test_")
			if err != nil {
				return "", "", envelope, configError("INVALID_BASE_URL", err.Error(), err)
			}
			envelope.Data = AuthContext{AuthType: "none", Environment: environmentUnverified}
			return "", baseURL, envelope, nil
		}
		if opts.DryRun == "client" {
			mode, baseKey := "sandbox", "flint_test_"
			if opts.Live {
				mode, baseKey = "live", "flint_live_"
			}
			baseURL, err := a.baseURLForCredential(baseKey)
			if err != nil {
				return "", "", envelope, configError("INVALID_BASE_URL", err.Error(), err)
			}
			// Guards are assertions about a credential, not evidence of a context.
			// Leave resource IDs empty rather than presenting guards as verified.
			envelope.Data = AuthContext{AuthType: "none", Environment: mode}
			if !opts.Quiet {
				fmt.Fprintln(a.Stderr, "warning: "+unauthenticatedDryRunWarning)
			}
			return "", baseURL, envelope, nil
		}
		e := configError("API_KEY_REQUIRED", missingCredentialMessage(resolved.ProfileName), nil)
		e.Details = map[string]any{"remediation": map[string]any{"next_actions": []any{map[string]any{"command": "flint auth login"}, map[string]any{"command": "flint auth import", "url": dashboardURL(a.configuredAPIBaseURL(), "/developers/api-keys")}, map[string]any{"command": "flint signup"}}}}
		return "", "", envelope, e
	}
	if key == workloadCredential {
		if opts.DryRunClient() {
			baseURL, err := a.baseURLForCredential("flint_test_")
			if err != nil {
				return "", "", envelope, configError("INVALID_BASE_URL", err.Error(), nil)
			}
			if _, e := a.federationConfig(baseURL); e != nil {
				return "", "", envelope, e
			}
			mode := "sandbox"
			if opts.Live {
				mode = "live"
			}
			envelope.Data = AuthContext{AuthType: "workload_identity", WorkloadIdentityID: workloadIdentityID(), Environment: mode, MerchantID: resolved.MerchantGuard, SandboxID: resolved.SandboxGuard}
			return key, baseURL, envelope, nil
		}
		return a.fetchCredentialContext(ctx, opts.Timeout, resolved.ProfileName, selection, opts.Debug)
	}
	if isOAuthCredential(key) {
		if opts.DryRun == "client" {
			c, e := decodeOAuthCredential(key)
			if e != nil {
				return "", "", envelope, e
			}
			if e := a.oauthBaseURL(c); e != nil {
				return "", "", envelope, e
			}
			if resolved.ContextID != "" && (c.Version != 2 || c.ContextID != resolved.ContextID) {
				return "", "", envelope, configError("CONTEXT_NOT_CACHED", "This context is not cached. Run flint auth status --context "+resolved.ContextID+" first.", nil)
			}
			if c.PendingValidation {
				return "", "", envelope, configError("OAUTH_CONTEXT_UNAVAILABLE", "The saved token needs validation. Run flint auth status first.", nil)
			}
			envelope.Data = c.Auth
			envelope.Data.SelectedContext = c.Version == 2
			envelope.Data.CredentialScope = oauthHistoryScope(c.Auth)
			return c.AccessToken, c.BaseURL, envelope, nil
		}
		if listenForwarding(command, opts) {
			saved, e := decodeOAuthCredential(key)
			// A rotated token can retain the previous context's auth until validation succeeds.
			cachedContextMatches := saved.Version != 2 || saved.Auth.ContextID == saved.ContextID
			if e == nil && cachedContextMatches && normalizeEnvironment(saved.Auth.Environment) == "live" && (resolved.ContextID == "" || resolved.ContextID == saved.ContextID) {
				return "", "", envelope, listenTestModeRequired()
			}
		}

		return a.fetchCredentialContext(ctx, opts.Timeout, resolved.ProfileName, selection, opts.Debug)
	}
	if listenForwarding(command, opts) && strings.HasPrefix(key, "flint_live_") {
		return "", "", envelope, listenTestModeRequired()
	}
	if resolved.ContextID != "" {
		return "", "", envelope, contextSessionRequired()
	}
	baseURL, baseErr := a.apiKeyBaseURL(selection)
	if baseErr != nil {
		return "", "", envelope, baseErr
	}
	if opts.DryRun == "client" {
		mode, err := credentialEnvironment(key)
		if err != nil {
			return "", "", envelope, invalidCredentialError(key, err)
		}
		envelope.Data = AuthContext{Environment: mode, MerchantID: resolved.MerchantID, APIKeyID: resolved.APIKeyID, SandboxID: resolved.SandboxID}
	} else {
		authCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
		var authErr *CLIError
		if command.CanonicalName == "auth.status" {
			envelope, authErr = a.fetchFreshAuthContextResponse(authCtx, baseURL, key, opts.Debug)
		} else {
			envelope, authErr = a.fetchAuthContextResponse(authCtx, baseURL, key, opts.Debug)
		}
		if authErr != nil {
			return "", "", envelope, authErr
		}
	}
	return key, baseURL, envelope, nil
}
