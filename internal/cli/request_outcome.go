package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
)

// Three attempts bound both retry work and the diagnostics kept for recovery.
type requestAttempt struct {
	DurationMs int64  `json:"duration_ms"`
	HTTPStatus int    `json:"http_status,omitempty"`
	RequestID  string `json:"request_id,omitempty"`
	ErrorCode  string `json:"error_code,omitempty"`
}

// A resumed signup reuses the verification request saved before dispatch.
type priorWriteKey struct{}

type requestHistory struct {
	server string
	sent   bool
	writeOutcome
	attempts   []*requestAttempt
	requestIDs []string
}

func (h *requestHistory) requestID(fact *requestAttempt, id string) {
	if id == "" {
		return
	}
	fact.RequestID = id
	for _, seen := range h.requestIDs {
		if seen == id {
			return
		}
	}
	h.requestIDs = append(h.requestIDs, id)
}

// A write is unanswered as soon as it might have reached Flint. Only a
// complete reply can narrow that uncertainty. Reads and preflight failures
// leave both flags false.
type writeOutcome struct {
	unknown, unanswered bool
}

func (e *CLIError) outcome() string {
	if e.ExitCode == ExitUnknown {
		return "unknown"
	}
	return "not_applied"
}

var (
	flintErrorCode = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	flintRequestID = regexp.MustCompile(`^req_[0-7][0-9A-HJKMNP-TV-Z]{25}$`)
	oauthErrorCode = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

// Proxy JSON can contain its own error object. Require the standard Flint
// envelope before trusting either the refusal or its outcome.
func flintErrorEnvelope(value any, status int) map[string]any {
	e := mcpObject(mcpObject(value)["error"])
	code, _ := e["code"].(string)
	id, _ := e["request_id"].(string)
	_, message := e["message"].(string)
	_, retry := mcpObject(e["remediation"])["retry"].(string)
	if !flintErrorCode.MatchString(code) || !message || !retry {
		return nil
	}
	if !flintRequestID.MatchString(id) && !firewallRefusal(e, status) {
		return nil
	}
	for _, name := range []string{"type", "error_source", "doc_url"} {
		if text, _ := e[name].(string); text == "" {
			return nil
		}
	}
	return e
}

// The firewall answers before the origin assigns a request ID. Only this
// refusal may omit the field entirely. A null or invalid ID still fails.
func firewallRefusal(e map[string]any, status int) bool {
	_, hasID := e["request_id"]
	if hasID || status != 403 || e["code"] != "FORBIDDEN" || e["type"] != "authorization_error" || remediationRetry(e["remediation"]) != "none" {
		return false
	}
	details, _ := e["details"].([]any)
	for _, item := range details {
		d := mcpObject(item)
		if d["code"] == "FORBIDDEN" && d["reason"] == "request_blocked" {
			return true
		}
	}
	return false
}

func (previous writeOutcome) answer(value any, status int, form, replayed bool) writeOutcome {
	if code, ok := mcpObject(value)["error"].(string); form && ok && oauthErrorCode.MatchString(code) {
		return writeOutcome{unknown: true, unanswered: previous.unanswered}
	}
	e := flintErrorEnvelope(value, status)
	if e == nil {
		return writeOutcome{true, true}
	}
	if e["outcome"] == "not_applied" && (!previous.unknown || replayed) {
		return writeOutcome{}
	}
	return writeOutcome{unknown: true, unanswered: previous.unanswered}
}

func transportTimedOut(err error) bool {
	var timeout net.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout()
}

func connectionFailedBeforeSend(err error) bool {
	var operation *net.OpError
	var dns *net.DNSError
	return errors.As(err, &operation) && operation.Op == "dial" || errors.As(err, &dns)
}

func (o writeOutcome) explanation() string {
	if o.unanswered {
		return "At least one attempt received no usable answer. The outcome is unknown."
	}
	return "Flint refused the request but could not rule out changes. The outcome is unknown."
}

func (h *requestHistory) finalError(ctx context.Context, e *CLIError, method, path, key string, body []byte) *CLIError {
	e.requestSent = h.sent
	if !h.unknown {
		return withIdempotencyRetryContext(e, key)
	}
	e.ExitCode = ExitUnknown
	e.unanswered = h.unanswered
	e.idempotencyKey = key
	retryable := false
	e.retryable = &retryable
	message := h.explanation() + " Do not start a replacement."
	reads := recoveryReads(method, path, key)
	if len(reads) > 0 {
		routes := make([]string, 0, len(reads))
		for _, read := range reads {
			routes = append(routes, read["method"]+" "+read["path"])
		}
		message += " Read " + strings.Join(routes, " and ") + " before retrying."
	} else {
		message += " Read the affected resources and request logs before retrying."
	}
	if key == "" || unknownRawOperation(responseContract(ctx)) {
		message += " This route has no known replay guarantee."
	} else {
		message += " If you retry, use the same credential and idempotency key."
	}
	for _, read := range reads {
		if strings.Contains(read["path"], "idempotency_key=") {
			message += " An empty recovery list does not prove that the write had no effect."
			break
		}
	}
	remediation := map[string]any{"retry": "none"}
	if !h.unanswered {
		if steps, _ := mcpObject(e.apiError["remediation"])["next_steps"].(string); strings.TrimSpace(steps) != "" {
			remediation["next_steps"] = steps
		}
	}
	details := map[string]any{
		"outcome": "unknown", "retry": "none", "attempt_count": len(h.attempts), "attempts": h.attempts,
		"request_ids": append([]string{}, h.requestIDs...), "recovery_reads": reads,
		"remediation": remediation,
	}
	if key != "" {
		details["idempotency_key"] = key
		policy, _ := ctx.Value(terminalPolicyKey{}).(terminalPolicy)
		e.retryCommand = policy.recoveryCommand(h.server, method, path, key, body)
		details["retry_command"] = e.retryCommand
		if strings.HasSuffix(e.retryCommand, "--input -") {
			message += " Supply the original JSON request body on stdin."
		}
	}
	if e.Details != nil {
		details["last_error"] = e.Details
	}
	e.Details = details
	e.Message += " " + message
	// Human output includes the same bounded attempt facts as JSON.
	facts := make([]string, 0, len(h.attempts))
	for i, fact := range h.attempts {
		summary := fmt.Sprintf("%d: %d ms", i+1, fact.DurationMs)
		if fact.ErrorCode != "" {
			summary += " " + fact.ErrorCode
		}
		if fact.HTTPStatus != 0 {
			summary += fmt.Sprintf(" HTTP %d", fact.HTTPStatus)
		}
		if fact.RequestID != "" {
			summary += " (" + fact.RequestID + ")"
		}
		facts = append(facts, summary)
	}
	e.Message += fmt.Sprintf(" Attempts (%d): %s.", len(facts), strings.Join(facts, "; "))
	return e
}

// Match the actual operation, including flint api calls. CLI command names and
// convenience aliases do not define recovery semantics.
func recoveryReads(method, path, key string) []map[string]string {
	operation, ok := matchPublicOperation(method, path)
	if !ok {
		return []map[string]string{}
	}
	parsed, err := url.Parse(path)
	if err != nil {
		return []map[string]string{}
	}
	parent := parsed.EscapedPath()[:strings.LastIndex(parsed.EscapedPath(), "/")]
	read := func(path string, filter bool) map[string]string {
		if filter && key != "" {
			path += "?" + url.Values{"idempotency_key": []string{key}}.Encode()
		}
		return map[string]string{"method": "GET", "path": path}
	}
	switch operation.OperationID {
	case "confirmPaymentIntent", "capturePaymentIntent":
		return []map[string]string{read(parent, false)}
	case "payOrder":
		return []map[string]string{read(parent, false), read(parent+"/payment-attempts", true)}
	case "createRefund":
		return []map[string]string{read("/v1/refunds", true)}
	default:
		return []map[string]string{}
	}
}
