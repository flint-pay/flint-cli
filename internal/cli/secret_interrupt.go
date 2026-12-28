package cli

import (
	"context"
	"fmt"
	"reflect"
	"strings"
)

// Only the current attempt can finish after cancellation. Keep the original
// request context canceled so retries and subsequent operations cannot start.
func (a *App) interruptSecretWrite(ctx, attempt context.Context, cancel context.CancelFunc, policy terminalPolicy, server, method, path, key string, body []byte) context.CancelFunc {
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		if ctx.Err() != context.Canceled || attempt.Err() != nil {
			return
		}
		var abort <-chan struct{}
		if a.WaitForSecret != nil {
			abort = a.WaitForSecret()
		}
		fmt.Fprintln(a.Stderr, "The request was sent. Flint is waiting for the response to keep the secret from being lost. Press Ctrl-C again to stop waiting.")
		if key != "" {
			fmt.Fprintln(a.Stderr, "Idempotency key: "+terminalSafe(redactText(key)))
		}
		if key != "" && !unknownRawOperation(responseContract(ctx)) {
			fmt.Fprintln(a.Stderr, "If the response is lost, use the same credential and request to recover it.")
			command := policy.recoveryCommand(server, method, path, key, body)
			if strings.HasSuffix(command, "--input -") {
				fmt.Fprintln(a.Stderr, "Pass the original JSON request body on stdin.")
			}
			fmt.Fprintln(a.Stderr, command)
		} else {
			fmt.Fprintln(a.Stderr, "Check the request logs before retrying. This route has no known replay guarantee.")
		}
		select {
		case <-abort:
			cancel()
		case <-attempt.Done():
		}
	})
	return func() {
		cancel()
		// Do not race the notice with errors or the saved-file notice.
		if !stop() {
			<-done
		}
	}
}

// Replay the resolved request, including expanded flags and relative times.
// Never embed credentials, unknown inputs or unbounded bodies in diagnostics.
func (policy terminalPolicy) recoveryCommand(server, method, path, key string, body []byte) string {
	var opts Options
	if policy.opts != nil {
		opts = *policy.opts
	}
	prefix := ""
	if server != "" && server != defaultAPIBaseURL {
		prefix = "FLINT_BASE_URL=" + quoteRemediationArgument(terminalSafe(redactText(server))) + " "
	}
	if policy.sessionToken {
		// Never substitute the merchant credential that started a workflow
		// for the checkout or onboarding token scoped to this step.
		opts = Options{Live: true, Reveal: opts.Reveal, SecretsFile: opts.SecretsFile}
		prefix += `FLINT_ACCESS_TOKEN="${FLINT_ORIGINAL_TOKEN:?Set the original session token}" `
	}
	args := []string{"flint", "api", method, path}
	if policy.uploadPool != "" {
		args = []string{"flint", "license-key-pools", "add-keys", policy.uploadPool}
		key = opts.IdempotencyKey
	}
	if strings.HasPrefix(key, "-") {
		args = append(args, "--idempotency-key="+key)
	} else {
		args = append(args, "--idempotency-key", key)
	}
	args = append(args, "--confirm")
	if opts.Reveal {
		args = append(args, "--reveal")
	}
	if opts.Live {
		args = append(args, "--live")
	}
	for _, option := range []struct{ name, value string }{
		{"--profile", opts.Profile}, {"--context", opts.ContextID}, {"--merchant", opts.Merchant},
		{"--sandbox", opts.Sandbox}, {"--credential-store", opts.CredentialStore}, {"--secrets-file", opts.SecretsFile},
	} {
		if option.value != "" {
			args = append(args, option.name, option.value)
		}
	}
	if policy.uploadPool != "" {
		args = append(args, "--file", lastRawOption(opts, "file"), "--seller-authorization-confirmed")
	} else if len(body) > 0 {
		input := "-"
		var value any
		if op, known := matchPublicOperation(method, path); known && len(body) <= 8192 && decodeJSONNumbers(body, &value) == nil {
			_, sensitive := displayRequestBody(value, op.OperationID)
			masked, secrets := maskRequest(op.OperationID, value)
			if !sensitive && terminalSafe(redactText(string(body))) == string(body) && len(secrets.fields) == 0 && reflect.DeepEqual(masked, value) && !strings.HasPrefix(path, "/v1/onboarding/") {
				input = string(body)
			}
		}
		args = append(args, "--input", input)
	}
	for i, arg := range args {
		args[i] = quoteRemediationArgument(terminalSafe(redactText(arg)))
	}
	if terminalSafe(displayPath(path)) != path {
		args[3] = `"${FLINT_REQUEST_PATH:?Set the original path and query}"`
	}
	if terminalSafe(redactText(key)) != key {
		if strings.HasPrefix(key, "-") {
			args[4] = `--idempotency-key="${FLINT_ORIGINAL_KEY:?Set the original idempotency key}"`
		} else {
			args[5] = `"${FLINT_ORIGINAL_KEY:?Set the original idempotency key}"`
		}
	}
	return prefix + strings.Join(args, " ")
}
