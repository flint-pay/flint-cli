package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	apispec "github.com/flint-pay/flint-cli/internal/spec"
)

const oauthClientID = "flint-cli"
const loginDevicePath = "/v1/oauth/device/authorize"
const loginTokenPath = "/v1/oauth/token"
const oauthRevokePath = "/v1/oauth/revoke"
const deviceGrantType = "urn:ietf:params:oauth:grant-type:device_code"

// The complete record lives only in the OS keychain. Existing raw API-key
// entries remain readable. Signup verification and onboarding tokens are stored
// in config.json; pending device approval uses a separate private file.
type oauthCredential struct {
	SessionID         string      `json:"oauth_session_id,omitempty"`
	ContextID         string      `json:"context_id,omitempty"`
	PendingValidation bool        `json:"pending_validation,omitempty"`
	Kind              string      `json:"kind"`
	Version           int         `json:"version"`
	BaseURL           string      `json:"base_url"`
	AccessToken       string      `json:"access_token"`
	RefreshToken      string      `json:"refresh_token"`
	ExpiresAt         time.Time   `json:"expires_at"`
	Auth              AuthContext `json:"auth_context"`
	TokenScopes       []string    `json:"token_scopes,omitempty"`
}

type oauthTokenResponse struct {
	SessionID    string `json:"oauth_session_id"`
	ContextID    string `json:"context_id"`
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	Scope        string `json:"scope"`
}

func isOAuthCredential(raw string) bool { return strings.HasPrefix(strings.TrimSpace(raw), "{") }

func decodeOAuthCredential(raw string) (oauthCredential, *CLIError) {
	var c oauthCredential
	if json.Unmarshal([]byte(raw), &c) != nil || c.Kind != "oauth" || (c.Version != 1 && c.Version != 2) || !validOAuthToken(c.AccessToken) || !validOAuthToken(c.RefreshToken) || c.ExpiresAt.IsZero() || !validOAuthContext(c.Auth) {
		return c, configError("INVALID_OAUTH_CREDENTIAL", "The saved OAuth session is invalid. Run flint auth login again.", nil)
	}
	if c.Version == 2 && (c.SessionID == "" || c.ContextID == "" || c.Auth.OAuthSessionID != c.SessionID || (!c.PendingValidation && c.Auth.ContextID != c.ContextID)) {
		return c, configError("INVALID_OAUTH_CREDENTIAL", "The saved context session is invalid. Run flint login --new-session.", nil)
	}
	base, err := validateBaseURL(c.BaseURL)
	if err != nil || base != c.BaseURL {
		return c, configError("INVALID_OAUTH_CREDENTIAL", "The saved OAuth server is invalid. Run flint auth login again.", nil)
	}
	return c, nil
}

func validOAuthToken(token string) bool {
	if token == "" || len(token) > 16384 {
		return false
	}
	for _, c := range token {
		if c <= 32 || c >= 127 {
			return false
		}
	}
	return true
}

func validOAuthContext(auth AuthContext) bool {
	return auth.isCLILogin() && auth.OAuthGrantID != "" && auth.MerchantID != "" && len(auth.Scopes) > 0 &&
		(auth.Environment == "live" || (auth.Environment == "sandbox" && auth.SandboxID != ""))
}

func (a *App) oauthBaseURL(c oauthCredential) *CLIError {
	if override := a.configuredAPIBaseURL(); override != "" {
		normalized, err := validateBaseURL(override)
		if err != nil || normalized != c.BaseURL {
			return configError("OAUTH_SERVER_MISMATCH", "This OAuth session belongs to a different Flint server. Unset FLINT_BASE_URL or sign in to that server using a separate profile.", nil)
		}
	}
	return nil
}

// OAuth endpoints use RFC 6749 form bodies and flat JSON responses, not Flint
// API envelopes. Do not log bodies or automatically replay rotating grants.
func (a *App) oauthRequest(ctx context.Context, baseURL, path string, form url.Values) ([]byte, *CLIError) {
	return a.oauthRequestWithBearer(ctx, baseURL, path, form, "")
}

func (a *App) oauthRequestWithBearer(ctx context.Context, baseURL, path string, form url.Values, token string) (result []byte, requestErr *CLIError) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+path, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, networkError("OAUTH_REQUEST_FAILED", "Could not prepare the OAuth request.", nil)
	}
	req.GetBody = nil // Only explicit attempts may resend a write.
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "flintpay-cli/"+a.Info.Version)
	req.Header.Set("X-Flint-CLI-Version", a.Info.Version)
	req.Header.Set("Flint-Version", apispec.APIVersion())
	client := a.HTTPClient
	if client == nil {
		client = defaultAPIHTTPClient
	}
	clone := *client
	clone.CheckRedirect = rejectAPIRedirect
	resp, err := clone.Do(req)
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return nil, networkError("OAUTH_TIMEOUT", "The OAuth request timed out.", nil)
		}
		return nil, networkError("OAUTH_REQUEST_FAILED", "Could not reach the OAuth server. Retry the command; if the session expired, run flint auth login.", nil)
	}
	defer resp.Body.Close()
	defer func() {
		if requestErr != nil {
			requestErr.HTTPStatus = resp.StatusCode
		}
	}()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (64<<10)+1))
	if err != nil || len(raw) > 64<<10 {
		return nil, networkError("OAUTH_RESPONSE_INVALID", "The OAuth server returned an unreadable response.", nil)
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusNotImplemented {
		return nil, configError("LOGIN_UNAVAILABLE", "Browser login is not available. Use flint auth import.", nil)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var body struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &body)
		// Only known protocol error names may reach output. Never echo remote
		// descriptions, arbitrary error strings, or token response bodies.
		switch body.Error {
		case "invalid_request", "invalid_context", "context_access_denied", "authorization_pending", "slow_down", "access_denied", "expired_token", "invalid_grant", "invalid_client", "invalid_scope", "unsupported_grant_type":
			return nil, configError(body.Error, "OAuth authorization failed. Run flint auth login again.", nil)
		}
		return nil, networkError("OAUTH_REQUEST_FAILED", "The OAuth server rejected the request. Try again, or run flint auth login.", nil)
	}
	return raw, nil
}

func (a *App) decodeOAuthTokens(raw []byte, baseURL string) (oauthCredential, *CLIError) {
	var response oauthTokenResponse
	if json.Unmarshal(raw, &response) != nil || !strings.EqualFold(response.TokenType, "Bearer") || !validOAuthToken(response.AccessToken) || !validOAuthToken(response.RefreshToken) || response.ExpiresIn < 1 || response.ExpiresIn > 86400 {
		return oauthCredential{}, configError("INVALID_OAUTH_RESPONSE", "Flint returned invalid OAuth tokens or expiry. Run flint auth login again.", nil)
	}
	if strings.ContainsAny(response.Scope, "\x00\r\n\t") {
		return oauthCredential{}, configError("INVALID_OAUTH_RESPONSE", "Flint returned invalid OAuth scope metadata. Run flint auth login again.", nil)
	}
	tokenScopes := strings.Fields(response.Scope)
	if len(tokenScopes) == 0 {
		return oauthCredential{}, configError("INVALID_OAUTH_RESPONSE", "Flint returned OAuth tokens without authorized scopes. Run flint auth login again.", nil)
	}
	version := 1
	if response.SessionID != "" || response.ContextID != "" {
		if response.SessionID == "" || response.ContextID == "" {
			return oauthCredential{}, configError("INVALID_OAUTH_RESPONSE", "Incomplete OAuth session metadata.", nil)
		}
		version = 2
	}
	return oauthCredential{Kind: "oauth", Version: version, SessionID: response.SessionID, ContextID: response.ContextID, BaseURL: baseURL, AccessToken: response.AccessToken, RefreshToken: response.RefreshToken, ExpiresAt: a.Now().Add(time.Duration(response.ExpiresIn) * time.Second), TokenScopes: tokenScopes}, nil
}

func (a *App) revokeOAuth(ctx context.Context, c oauthCredential) *CLIError {
	// Revocation is the requested write on logout. Track it separately
	// from the credential exchanges needed to prepare other commands.
	ctx = context.WithValue(ctx, responseContractKey{}, &Command{OperationID: "revokeOAuthToken"})
	form := url.Values{"client_id": {oauthClientID}, "token": {c.RefreshToken}, "token_type_hint": {"refresh_token"}}
	resp, e := a.doRequestWithin(ctx, 30*time.Second, c.BaseURL, "", http.MethodPost, oauthRevokePath, []byte(form.Encode()), "", false)
	if e != nil {
		return e
	}
	// RFC 7009 confirms completed revocation with HTTP 200.
	if resp.Status != http.StatusOK {
		return &CLIError{ExitCode: ExitUnknown, Type: errorTypeAuthentication, Code: "OAUTH_REVOCATION_UNCONFIRMED", Message: "The OAuth server did not confirm completed revocation.", requestSent: true, unanswered: true}
	}
	return nil
}

// Even a malformed success response can contain an issued refresh token.
// Revoke it when possible instead of leaving an unusable session behind.
func (a *App) cleanupOAuthResponse(raw []byte, baseURL string, fallback oauthCredential, primary *CLIError) *CLIError {
	var response oauthTokenResponse
	_ = json.Unmarshal(raw, &response)
	if validOAuthToken(response.RefreshToken) {
		fallback = oauthCredential{BaseURL: baseURL, RefreshToken: response.RefreshToken}
	}
	if !validOAuthToken(fallback.RefreshToken) {
		return primary
	}
	return a.cleanupOAuth(fallback, primary)
}

func (a *App) cleanupOAuth(c oauthCredential, primary *CLIError) *CLIError {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if e := a.revokeOAuth(ctx, c); e != nil {
		primary.Message += " Automatic session revocation failed; revoke this CLI session on the Flint website."
	}
	return primary
}

// Serialize refresh with logout/import across processes, rereading the keychain
// after acquiring the lock so only one process rotates a given refresh token.
var oauthRefreshTimeout = 30 * time.Second

func (a *App) oauthAccess(ctx context.Context, profile string) (oauthCredential, *CLIError) {
	var c oauthCredential
	var result *CLIError
	locked := *a
	locked.Context = ctx
	err := locked.withConfigLock(func() error {
		ctx, cancel := context.WithTimeout(ctx, oauthRefreshTimeout)
		defer cancel()
		raw, err := a.loadSavedCredentialUnlocked(profile)
		if err != nil {
			result = credentialStoreError("CREDENTIAL_LOOKUP_FAILED", "Could not read the OAuth session from the selected credential store.", err)
			return result
		}
		if !isOAuthCredential(raw) {
			result = configError("OAUTH_SESSION_CHANGED", "The saved credential changed. Retry the command.", nil)
			return result
		}
		c, result = decodeOAuthCredential(raw)
		if result != nil {
			return result
		}
		if result = a.oauthBaseURL(c); result != nil {
			return result
		}
		if result = validateOAuthIdentity(ctx, c); result != nil {
			return result
		}

		target := requestedOAuthContext(ctx)
		if target == "" && c.Version == 2 {
			cfg, err := a.loadConfig()
			if err != nil {
				result = configError("CONFIG_INVALID", "Could not read the active context.", err)
				return result
			}
			target = cfg.Profiles[profile].ContextID
			if target == "" {
				target = c.ContextID
			}
		}
		if target != "" && c.Version != 2 {
			result = contextSessionRequired()
			return result
		}
		if !a.Now().Add(30*time.Second).Before(c.ExpiresAt) || (target != "" && target != c.ContextID) {
			form := url.Values{"client_id": {oauthClientID}, "grant_type": {"refresh_token"}, "refresh_token": {c.RefreshToken}}
			if c.Version == 2 {
				form.Set("context_id", target)
			}
			response, e := a.oauthRequest(ctx, c.BaseURL, loginTokenPath, form)
			if e != nil {
				if e.Code == "invalid_grant" {
					e = configError("OAUTH_SESSION_EXPIRED", "Your Flint session expired or was revoked. Run flint auth login again.", nil)
				}
				result = contextEndpointError(e)
				return result
			}
			next, e := a.decodeOAuthTokens(response, c.BaseURL)
			if e != nil {
				result = a.cleanupOAuthResponse(response, c.BaseURL, c, e)
				return result
			}
			if next.Version != c.Version || (c.Version == 2 && (next.SessionID != c.SessionID || next.ContextID != target)) {
				result = a.cleanupOAuth(next, configError("OAUTH_CONTEXT_MISMATCH", "The token response did not match the requested session and context.", nil))
				return result
			}
			if next.RefreshToken == c.RefreshToken {
				result = a.cleanupOAuth(next, configError("OAUTH_REFRESH_INVALID", "The OAuth server did not rotate the refresh token. Run flint auth login again.", nil))
				return result
			}
			// Save the rotated token before further network calls: the old
			// refresh token is consumed. Until validation finishes, retain the
			// original expected identity and block business requests.
			next.Auth = c.Auth
			next.PendingValidation = true
			encoded, _ := json.Marshal(next)
			if err := a.storeSavedCredential(profile, string(encoded)); err != nil {
				result = a.cleanupOAuth(next, credentialStoreError("KEYCHAIN_WRITE_FAILED", "Could not save the refreshed OAuth session.", err))
				return result
			}
			a.credentialSavedNotice(profile)
			c = next
		}
		if !c.PendingValidation {
			return nil
		}
		auth, e := a.fetchAuthContext(withoutOAuthSession(ctx), c.BaseURL, c.AccessToken, false)
		if e != nil && e.ExitCode != ExitAuth {
			// Keep the staged tokens for a later verification attempt. An API
			// outage or cancellation does not establish that the grant is bad.
			result = cliError(e.ExitCode, e.Type, "OAUTH_CONTEXT_UNAVAILABLE", "The refreshed session is saved but could not be verified. Retry the command.")
			return result
		}
		if e != nil && c.Version == 2 {
			// An access token can lose its context while the session still
			// authorizes other contexts. Keep the rotated refresh token for
			// listing, reauthorization, or selecting another context.
			result = contextEndpointError(configError("context_access_denied", "", nil))
			return result
		}
		if e != nil || !matchesOAuthCredential(c, auth) || (len(c.TokenScopes) > 0 && !sameScopeSet(c.TokenScopes, auth.Scopes)) {
			result = a.cleanupOAuth(c, configError("OAUTH_REFRESH_INVALID", "The refreshed session did not match the original grant. Run flint auth login again.", nil))
			return result
		}
		c.Auth = auth
		c.PendingValidation = false
		encoded, _ := json.Marshal(c)
		if err := a.storeSavedCredential(profile, string(encoded)); err != nil {
			result = credentialStoreError("KEYCHAIN_WRITE_FAILED", "The refreshed session is saved but its verification state could not be updated. Retry the command.", err)
			return result
		}
		a.credentialSavedNotice(profile)
		return nil
	})
	if err != nil && result == nil {
		if errors.Is(err, errLocalFileLockTimeout) || errors.Is(err, context.DeadlineExceeded) {
			return c, networkError("CONFIG_LOCK_TIMEOUT", "Another Flint process is refreshing this profile. Retry the command.", err)
		}
		result = configError("OAUTH_REFRESH_FAILED", "Could not lock or update the OAuth session. Retry the command.", err)
	}
	return c, result
}

func sameScopeSet(left, right []string) bool {
	leftSet := make(map[string]bool, len(left))
	for _, scope := range left {
		leftSet[strings.TrimSpace(scope)] = true
	}
	rightSet := make(map[string]bool, len(right))
	for _, scope := range right {
		rightSet[strings.TrimSpace(scope)] = true
	}
	if len(leftSet) != len(rightSet) {
		return false
	}
	for scope := range leftSet {
		if !rightSet[scope] {
			return false
		}
	}
	return true
}

// Local checks must inspect the credential ordinary API commands would use.
// FLINT_ACCESS_TOKEN has precedence over both imported keys and saved sessions.
func (a *App) resolveCheckCredential(profile string) (credentialSelection, error) {
	if token := strings.TrimSpace(os.Getenv("FLINT_ACCESS_TOKEN")); token != "" {
		a.warnAmbiguousCredentials()
		return credentialSelection{value: token, source: "environment_access_token"}, nil
	}
	return a.selectCredential(profile)
}

func (a *App) fetchCredentialContext(ctx context.Context, timeout time.Duration, profile string, selection credentialSelection, debug bool) (string, string, authContextEnvelope, *CLIError) {
	raw := selection.value
	fetch := func(base, token string, debug bool) (authContextEnvelope, *CLIError) {
		requestCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return a.fetchAuthContextResponse(requestCtx, base, token, debug)
	}
	if requestedOAuthContext(ctx) != "" && (!isOAuthCredential(raw) || environmentCredentialActive()) {
		return "", "", authContextEnvelope{}, contextSessionRequired()
	}
	if token := strings.TrimSpace(os.Getenv("FLINT_ACCESS_TOKEN")); token != "" && token == raw {
		if !validOAuthToken(token) || strings.HasPrefix(token, "flint_test_") || strings.HasPrefix(token, "flint_live_") {
			return "", "", authContextEnvelope{}, configError("CREDENTIAL_FORMAT_INVALID", "FLINT_ACCESS_TOKEN must contain an access token. Use FLINT_API_KEY for an API key.", nil)
		}
		base, err := a.baseURLForCredential("flint_test_")
		if err != nil {
			return "", "", authContextEnvelope{}, invalidCredentialError(raw, err)
		}
		envelope, e := fetch(base, token, false)
		if e != nil {
			return "", "", envelope, cliError(e.ExitCode, e.Type, "CREDENTIAL_VALIDATION_FAILED", "Could not validate FLINT_ACCESS_TOKEN. Check the server connection and replace or unset the environment token if it is no longer valid.")
		}
		return token, base, envelope, nil
	}
	if raw == workloadCredential {
		base, err := a.baseURLForCredential("flint_test_")
		if err != nil {
			return "", "", authContextEnvelope{}, configError("INVALID_BASE_URL", err.Error(), nil)
		}
		envelope, e := fetch(base, raw, debug)
		if e == nil {
			if envelope.Data.AuthType != "workload_identity" || envelope.Data.WorkloadIdentityID != workloadIdentityID() {
				c, _ := a.federationConfig(base)
				return "", "", envelope, c.failure("FEDERATION_EXCHANGE_FAILED", subjectClaims{}, "The auth context did not match the configured workload identity.")
			}
			envelope.Data.SelectedContext = false
			envelope.Data.CredentialScope = "workload_identity:" + workloadIdentityID()
		}
		return raw, base, envelope, e
	}
	if !isOAuthCredential(raw) {
		base, baseErr := a.apiKeyBaseURL(selection)
		if baseErr != nil {
			return "", "", authContextEnvelope{}, baseErr
		}
		auth, e := fetch(base, raw, debug)
		return raw, base, auth, e
	}
	expected, e := decodeOAuthCredential(raw)
	if e != nil {
		return "", "", authContextEnvelope{}, e
	}
	ctx = withOAuthIdentity(ctx, expected)
	// Lock waiting and refresh have separate budgets. Keep the caller's
	// cancellation, then start the API request timeout after they finish.
	c, e := a.oauthAccess(ctx, profile)
	if e != nil {
		return "", "", authContextEnvelope{}, e
	}
	ctx = withoutOAuthSession(ctx)
	envelope, e := fetch(c.BaseURL, c.AccessToken, false)
	if e != nil {
		if e.ExitCode == ExitAuth {
			if c.Version == 2 {
				return "", "", envelope, contextEndpointError(configError("context_access_denied", "", nil))
			}
			return "", "", envelope, configError("OAUTH_SESSION_INVALID", "Flint rejected the OAuth session. Run flint auth login again.", nil)
		}
		return "", "", envelope, cliError(e.ExitCode, e.Type, "OAUTH_CONTEXT_UNAVAILABLE", "Could not verify the OAuth session because the API request failed. Retry the command.")
	}
	auth := envelope.Data
	if !matchesOAuthCredential(c, auth) {
		return "", "", envelope, configError("OAUTH_CONTEXT_MISMATCH", "The OAuth session context changed. Run flint auth login again.", nil)
	}
	envelope.Data.SelectedContext = c.Version == 2
	envelope.Data.CredentialScope = oauthHistoryScope(auth)
	return c.AccessToken, c.BaseURL, envelope, nil
}

type oauthSessionKey struct{}
type oauthSession struct{ Profile, GrantID, ContextID, SessionID, MerchantID, SandboxID, Environment string }

func withoutOAuthSession(ctx context.Context) context.Context {
	return context.WithValue(context.WithValue(ctx, oauthSessionKey{}, (*oauthSession)(nil)), responseContractKey{}, (*Command)(nil))
}

func (a *App) oauthRequestToken(ctx context.Context, key, baseURL string) (string, *CLIError) {
	if key == workloadCredential {
		return a.workloadToken(ctx, baseURL, "")
	}
	session, _ := ctx.Value(oauthSessionKey{}).(*oauthSession)
	if session == nil || key == "" {
		return key, nil
	}
	version := 1
	if session.SessionID != "" {
		version = 2
	}
	ctx = withOAuthIdentity(ctx, oauthCredential{Version: version, BaseURL: baseURL, SessionID: session.SessionID, Auth: AuthContext{OAuthGrantID: session.GrantID}})
	c, e := a.oauthAccess(withOAuthContext(ctx, session.ContextID), session.Profile)
	if e != nil {
		return "", e
	}
	if c.BaseURL != baseURL || c.Auth.OAuthGrantID != session.GrantID || c.ContextID != session.ContextID || c.SessionID != session.SessionID || (session.SessionID != "" && (c.Auth.MerchantID != session.MerchantID || c.Auth.SandboxID != session.SandboxID || c.Auth.Environment != session.Environment)) {
		return "", configError("OAUTH_SESSION_CHANGED", "The active OAuth session changed. Retry the command.", nil)
	}
	return c.AccessToken, nil
}
