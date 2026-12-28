//go:build unix

package e2e_test

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestInterruptedSecretWrite(t *testing.T) {
	bin := buildCLI(t)
	for _, tc := range []struct {
		name                     string
		first                    syscall.Signal
		second, complete, refund bool
	}{
		{"wait", syscall.SIGINT, false, true, false}, {"stop", syscall.SIGINT, true, false, false},
		{"terminate", syscall.SIGTERM, false, false, false}, {"hangup", syscall.SIGHUP, false, false, false},
		{"refund interrupt", syscall.SIGINT, false, true, true}, {"refund terminate", syscall.SIGTERM, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			route := "/v1/demo-sessions"
			args := []string{"demo-sessions", "create"}
			response := `{"data":{"demo_session_id":"demo_example","api_key":{"secret_key":"issued-fixture"}}}`
			if tc.refund {
				route = "/v1/refunds"
				args = []string{"refunds", "create", "--order-id", "ord_fixture", "--refund-type", "full", "--confirm", "--idempotency-key", "refund-example", "--jq", ".data.refund_id", "-o", "json"}
				response = `{"data":{"refund_id":"ref_example","gift_card_codes":[{"code":"issued-fixture","gift_card_id":"gc_example"}]}}`
			}
			sent := make(chan string, 1)
			reply := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/auth-context" {
					fmt.Fprint(w, `{"data":{"auth_type":"api_key","api_key_id":"key_test","environment":"sandbox","merchant_id":"mer_test","sandbox_id":"test_test","scopes":["commerce.refunds.write"]}}`)
					return
				}
				if r.URL.Path != route {
					t.Errorf("unexpected request %s", r.URL.Path)
				}
				sent <- r.Header.Get("Idempotency-Key")
				select {
				case <-r.Context().Done():
				case <-reply:
					fmt.Fprint(w, response)
				}
			}))
			defer server.Close()
			release := sync.OnceFunc(func() { close(reply) })
			defer release()
			dir := t.TempDir()
			path := filepath.Join(dir, "result.json")
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin, append(args, "--secrets-file", path)...)
			cmd.Env = []string{"HOME=" + dir, "XDG_CONFIG_HOME=" + dir, "FLINT_BASE_URL=" + server.URL, "FLINT_NO_INPUT=1", "FLINT_API_KEY=flint_test_test"}
			var out bytes.Buffer
			cmd.Stdout = &out
			stderr, err := cmd.StderrPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			var key string
			select {
			case key = <-sent:
			case <-ctx.Done():
				t.Fatal("request did not arrive")
			}
			if err := cmd.Process.Signal(tc.first); err != nil {
				t.Fatal(err)
			}
			scanner := bufio.NewScanner(stderr)
			var log strings.Builder
			noticed := false
			for scanner.Scan() {
				log.WriteString(scanner.Text() + "\n")
				if !noticed && strings.Contains(scanner.Text(), "flint api POST "+route) {
					noticed = true
					if tc.complete {
						release()
					}
					if tc.second {
						// The CLI debounces duplicate signals forwarded by npm.
						<-time.After(1200 * time.Millisecond)
						if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			err = cmd.Wait()
			if !noticed || key == "" || !strings.Contains(log.String(), "--idempotency-key "+key) || !strings.Contains(log.String(), "Press Ctrl-C again") || strings.Contains(out.String()+log.String(), "issued-fixture") {
				t.Fatalf("missing recovery instructions or exposed key: %v %s", err, &log)
			}
			if tc.complete {
				if tc.refund && strings.TrimSpace(out.String()) != `"ref_example"` {
					t.Fatalf("interrupted jq output: %s %s", &out, &log)
				}
				raw, readErr := os.ReadFile(path)
				if err != nil || readErr != nil || !bytes.Contains(raw, []byte("issued-fixture")) {
					t.Fatalf("missing secret: %v %v %s", err, readErr, &log)
				}
			} else {
				if cmd.ProcessState.ExitCode() != 7 || !strings.Contains(log.String(), "outcome is unknown") {
					t.Fatalf("unexpected cancellation: %v %s", err, &log)
				}
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Errorf("reservation still exists: %v", err)
				}
			}
		})
	}
}

func TestListenPreservesIgnoredSignals(t *testing.T) {
	bin := buildCLI(t)
	for _, tc := range []struct {
		name   string
		prefix []string
		sig    syscall.Signal
	}{
		{"nohup", []string{"nohup"}, syscall.SIGHUP},
		{"ignored interrupt", []string{"sh", "-c", `trap '' INT; exec "$@"`, "sh"}, syscall.SIGINT},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started, send := make(chan struct{}), make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/auth-context":
					fmt.Fprint(w, `{"data":{"auth_type":"api_key","api_key_id":"key_test","environment":"sandbox","merchant_id":"mer_test","sandbox_id":"test_test","scopes":["webhooks.read","customers.read"]}}`)
				case "/v1/webhook-events/stream":
					w.Header().Set("Content-Type", "text/event-stream")
					w.(http.Flusher).Flush()
					select {
					case started <- struct{}{}:
					case <-r.Context().Done():
						return
					}
					select {
					case <-send:
						fmt.Fprint(w, "id: whev_example\nevent: webhook.event\ndata: {\"webhook_event_id\":\"whev_example\",\"event_type\":\"customer.created\",\"payload\":{}}\n\n")
					case <-r.Context().Done():
					}
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			dir := t.TempDir()
			args := append(tc.prefix, bin, "listen", "--max-events", "1", "-o", "ndjson")
			cmd := exec.CommandContext(ctx, args[0], args[1:]...)
			cmd.Dir = dir
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "XDG_CONFIG_HOME=" + dir, "FLINT_API_KEY=flint_test_test", "FLINT_BASE_URL=" + server.URL}
			var out, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case <-started:
			case err := <-done:
				t.Fatalf("listen stopped before streaming: %v %s", err, &stderr)
			}
			if err := cmd.Process.Signal(tc.sig); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				t.Fatalf("listen stopped on ignored signal: %v %s", err, &stderr)
			case <-time.After(200 * time.Millisecond):
				close(send)
			}
			if err := <-done; err != nil || !strings.Contains(out.String(), "whev_example") {
				t.Fatalf("event after ignored signal: %v %s %s", err, &out, &stderr)
			}
		})
	}
}

func TestAppliedWriteBrokenPipe(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":{"demo_session_id":"demo_example","api_key":{"secret_key":"issued-fixture"}}}`)
	}))
	defer server.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "key.json")
	cmd := exec.CommandContext(t.Context(), buildCLI(t), "demo-sessions", "create", "--secrets-file", path, "-o", "json")
	cmd.Env = []string{"HOME=" + dir, "XDG_CONFIG_HOME=" + dir, "FLINT_BASE_URL=" + server.URL}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	r.Close()
	cmd.Stdout = w
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err == nil || cmd.ProcessState.ExitCode() != 7 || strings.Contains(stderr.String(), "issued-fixture") {
		t.Fatalf("pipe exit: %v %s", err, &stderr)
	}
	for _, want := range []string{"request succeeded", "Do not send it again", "demo_example", path, `"retryable":false`} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("missing %s in %s", want, &stderr)
		}
	}
}
