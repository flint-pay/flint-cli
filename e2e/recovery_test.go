//go:build unix

package e2e_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestRunPrintedRecoveryCommand(t *testing.T) {
	bin := buildCLI(t)
	keys := filepath.Join(t.TempDir(), "original keys.txt")
	if err := os.WriteFile(keys, []byte("TEST-POOL-00000\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, uri string
		args      []string
	}{
		{"upload", "/v1/license-key-pools/lkp_fixture/keys", []string{"license-key-pools", "add-keys", "lkp_fixture", "--file", keys, "--seller-authorization-confirmed", "--idempotency-key", "original-upload"}},
		{"generated key", "/v1/customers", []string{"customers", "create", "--name", "Ada's $(echo test)"}},
		{"supplied key and query", "/v1/customers?b=2&a=1", []string{"api", "POST", "/v1/customers?b=2&a=1", "--input", `{"name":"Fixture"}`, "--idempotency-key=--same-key"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			type request struct{ method, uri, body, key, auth, version string }
			received := make(chan request, 3)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/auth-context" {
					fmt.Fprint(w, `{"data":{"auth_type":"api_key","api_key_id":"key_test","environment":"sandbox","merchant_id":"mer_test","sandbox_id":"test_test","scopes":["customers.write","commerce.license_keys.write"]}}`)
					return
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				received <- request{r.Method, r.URL.RequestURI(), string(body), r.Header.Get("Idempotency-Key"), r.Header.Get("Authorization"), r.Header.Get("Flint-Version")}
				if len(received) == 1 {
					w.WriteHeader(http.StatusConflict)
					fmt.Fprint(w, `{"error":{"type":"api_error","code":"CONFLICT","message":"Check the request.","doc_url":"https://example.org/errors","error_source":"flint","request_id":"req_01KWM6WAHG3N9Q8T2V5XRZ7C4A","outcome":"unknown","remediation":{"retry":"none"}}}`)
					return
				}
				if tc.name == "upload" {
					fmt.Fprint(w, `{"data":{"additions":[{"outcome":"created"}]}}`)
					return
				}
				fmt.Fprint(w, `{"data":{"customer_id":"cus_example"}}`)
			}))
			defer server.Close()
			dir := t.TempDir()
			env := []string{"PATH=" + filepath.Dir(bin) + ":" + os.Getenv("PATH"), "HOME=" + dir, "XDG_CONFIG_HOME=" + dir, "FLINT_BASE_URL=" + server.URL, "FLINT_API_KEY=flint_test_test"}
			cmd := exec.CommandContext(t.Context(), bin, append(tc.args, "-o", "json")...)
			cmd.Env = env
			out, err := cmd.CombinedOutput()
			if err == nil || cmd.ProcessState.ExitCode() != 7 || len(received) != 1 {
				t.Fatalf("first write: %v %s", err, out)
			}
			var result struct {
				Error struct {
					Details struct {
						Command string `json:"retry_command"`
						Key     string `json:"idempotency_key"`
					}
				}
			}
			if err := json.Unmarshal(out, &result); err != nil || result.Error.Details.Command == "" {
				t.Fatalf("missing recovery command: %v %s", err, out)
			}
			replay := exec.CommandContext(t.Context(), "sh", "-c", result.Error.Details.Command)
			replay.Env = append(env, "FLINT_BASE_URL=http://127.0.0.1:1")
			if out, err := replay.CombinedOutput(); err != nil || len(received) != 2 {
				t.Fatalf("replay %q: %v %s", result.Error.Details.Command, err, out)
			}
			first, second := <-received, <-received
			if first != second || first.key == "" || result.Error.Details.Key != first.key || first.uri != tc.uri {
				t.Fatalf("different requests: %+v %+v", first, second)
			}
		})
	}
}
