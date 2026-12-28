package cli

import (
	"context"
	"fmt"
	"strings"
)

// Only the current attempt can finish after cancellation. Keep the original
// request context canceled so retries and subsequent operations cannot start.
func (a *App) interruptSecretWrite(ctx, attempt context.Context, cancel context.CancelFunc, opts Options, method, path, key string, body []byte) context.CancelFunc {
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
			if len(body) > 0 && strings.TrimSpace(string(body)) != "{}" {
				fmt.Fprintln(a.Stderr, "Pass the original JSON request body on stdin.")
			}
			fmt.Fprintln(a.Stderr, secretRecoveryCommand(opts, method, path, key, body))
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

// Replay the resolved route and key. Do not print the body, which can itself
// contain credentials. Raw API requests accept the original JSON on stdin.
func secretRecoveryCommand(opts Options, method, path, key string, body []byte) string {
	args := []string{"flint", "api", method, displayPath(path), "--idempotency-key", key, "--confirm"}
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
	if len(body) > 0 {
		if strings.TrimSpace(string(body)) == "{}" {
			args = append(args, "--input", "{}")
		} else {
			args = append(args, "--input", "-")
		}
	}
	for i, arg := range args {
		args[i] = quoteRemediationArgument(terminalSafe(redactText(arg)))
	}
	return strings.Join(args, " ")
}
