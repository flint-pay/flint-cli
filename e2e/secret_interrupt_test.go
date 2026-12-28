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
		name             string
		first            syscall.Signal
		second, complete bool
	}{
		{"wait", syscall.SIGINT, false, true}, {"stop", syscall.SIGINT, true, false},
		{"terminate", syscall.SIGTERM, false, false}, {"hangup", syscall.SIGHUP, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent := make(chan string, 1)
			reply := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/demo-sessions" {
					t.Errorf("unexpected request %s", r.URL.Path)
				}
				sent <- r.Header.Get("Idempotency-Key")
				select {
				case <-r.Context().Done():
				case <-reply:
					fmt.Fprint(w, `{"data":{"demo_session_id":"demo_example","api_key":{"secret_key":"issued-fixture"}}}`)
				}
			}))
			defer server.Close()
			release := sync.OnceFunc(func() { close(reply) })
			defer release()
			dir := t.TempDir()
			path := filepath.Join(dir, "result.json")
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin, "demo-sessions", "create", "--secrets-file", path)
			cmd.Env = []string{"HOME=" + dir, "XDG_CONFIG_HOME=" + dir, "FLINT_BASE_URL=" + server.URL, "FLINT_NO_INPUT=1"}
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
				if !noticed && strings.Contains(scanner.Text(), "flint api POST /v1/demo-sessions") {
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
				raw, readErr := os.ReadFile(path)
				if err != nil || readErr != nil || !bytes.Contains(raw, []byte("issued-fixture")) {
					t.Fatalf("missing secret: %v %v %s", err, readErr, &log)
				}
			} else {
				if cmd.ProcessState.ExitCode() != 5 || !strings.Contains(log.String(), "outcome is unknown") {
					t.Fatalf("unexpected cancellation: %v %s", err, &log)
				}
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Errorf("reservation still exists: %v", err)
				}
			}
		})
	}
}
