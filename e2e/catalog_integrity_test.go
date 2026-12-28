package e2e_test

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/klauspost/compress/zstd"

	"github.com/flint-pay/flint-cli/internal/cli"
	apispec "github.com/flint-pay/flint-cli/internal/spec"
)

func TestBuiltCLIRejectsInvalidCatalogBeforeAnyRequest(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("patches an unsigned Linux executable")
	}
	binary, err := os.ReadFile(buildCLI(t))
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := os.ReadFile("../internal/spec/data/catalog.bin")
	if err != nil {
		t.Fatal(err)
	}
	offset := bytes.Index(binary, catalog)
	if offset < 0 {
		t.Fatal("compiled binary does not contain the catalog fixture")
	}
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	for _, tc := range []struct {
		name   string
		damage func([]byte)
	}{
		{"missing header", func(data []byte) { clear(data[:8]) }},
		{"corrupt unrelated frame", func(data []byte) { data[len(data)-1] ^= 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			damaged := bytes.Clone(binary)
			tc.damage(damaged[offset : offset+len(catalog)])
			path := filepath.Join(t.TempDir(), "flint")
			if err := os.WriteFile(path, damaged, 0700); err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{
				{"customers", "create", "--name", "Fixture", "--idempotency-key", "test-customer-key"},
				{"api", "post", "/v1/customers", "--input", `{"name":"Fixture"}`, "--idempotency-key", "test-customer-key"},
			} {
				code, stdout, stderr := runBuiltCLI(t, path, args, "flint_test_fixture", "", server.URL, "")
				if code != cli.ExitSoftware || stdout != "" || !bytes.Contains([]byte(stderr), []byte("could not verify its embedded command catalog")) {
					t.Fatalf("%v exit=%d stdout=%q stderr=%q", args, code, stdout, stderr)
				}
				if got := requests.Load(); got != 0 {
					t.Fatalf("%v sent %d requests with an invalid catalog", args, got)
				}
			}
		})
	}
}

// Assemble structurally valid archives independently of the catalog generator.
// Keep the verified provenance and release schema stamp in the test binary.
func TestCatalogRejectsReviewerFixturesBeforeNetwork(t *testing.T) {
	head, err := filepath.Abs("../internal/spec/data/catalog.bin")
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := os.ReadFile(head)
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	for _, tc := range []struct {
		name    string
		section func(map[string]json.RawMessage) (string, func([]byte) []byte)
		args    []string
	}{
		{
			name: "same snapshot with stale refund command",
			section: func(_ map[string]json.RawMessage) (string, func([]byte) []byte) {
				return "commands/api/refunds", func(frame []byte) []byte {
					old := []byte(`"api_path":"/v1/refunds"`)
					if !bytes.Contains(frame, old) {
						t.Fatal("refund command fixture missing")
					}
					return bytes.Replace(frame, old, []byte(`"api_path":"/v1/catalog-fixture-refunds"`), 1)
				}
			},
			args: []string{"refunds", "create", "--refund-type", "credit_note", "--credit-note-id", "cn_01J00000000000000000000000",
				"--idempotency-key", "fixture-refund", "--confirm"},
		},
		{
			name: "malformed response page in a valid frame",
			section: func(directory map[string]json.RawMessage) (string, func([]byte) []byte) {
				var spans map[string][2]int
				if err := json.Unmarshal(directory["schemas"], &spans); err != nil {
					t.Fatal(err)
				}
				const page = 256 << 10
				span := spans["DisputeResponseSessionResponse"]
				if span[1] <= span[0] {
					t.Fatal("response schema fixture missing")
				}
				return fmt.Sprintf("snapshot/%d", span[0]/page), func(frame []byte) []byte {
					frame[span[0]%page] = '!'
					return frame
				}
			},
			args: []string{"api", "post", "/v1/disputes/dsp_fixture/response-sessions", "--confirm"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			const header = len("FLINTCAT") + 1
			indexEnd := header + 4 + int(binary.BigEndian.Uint32(catalog[header:]))
			var directory map[string]json.RawMessage
			if err := json.Unmarshal(catalog[header+4:indexEnd], &directory); err != nil {
				t.Fatal(err)
			}
			name, corrupt := tc.section(directory)
			damaged := replaceCatalogFrame(t, catalog[:header], directory, catalog[indexEnd:], name, corrupt)
			damagedPath := filepath.Join(dir, "catalog.bin")
			if err := os.WriteFile(damagedPath, damaged, 0600); err != nil {
				t.Fatal(err)
			}
			overlay, _ := json.Marshal(map[string]any{"Replace": map[string]string{head: damagedPath}})
			overlayPath := filepath.Join(dir, "overlay.json")
			if err := os.WriteFile(overlayPath, overlay, 0600); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "flint")
			if runtime.GOOS == "windows" {
				path += ".exe"
			}
			build := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-overlay", overlayPath,
				"-ldflags", "-X main.schemaHash="+apispec.SnapshotHash(), "-o", path, "../cmd/flint")
			if out, err := build.CombinedOutput(); err != nil {
				t.Fatalf("build with reviewer fixture: %v\n%s", err, out)
			}
			code, stdout, stderr := runBuiltCLI(t, path, tc.args, "flint_test_fixture", "", server.URL, "")
			if code != cli.ExitSoftware || stdout != "" || !strings.Contains(stderr, "could not verify its embedded command catalog") ||
				requests.Load() != 0 {
				t.Fatalf("exit=%d requests=%d stdout=%q stderr=%q", code, requests.Load(), stdout, stderr)
			}
		})
	}
}

func replaceCatalogFrame(t *testing.T, header []byte, directory map[string]json.RawMessage, payload []byte, section string, update func([]byte) []byte) []byte {
	t.Helper()
	type frame struct {
		Offset int `json:"offset"`
		Length int `json:"length"`
		Size   int `json:"size"`
	}
	var frames map[string]frame
	if err := json.Unmarshal(directory["frames"], &frames); err != nil {
		t.Fatal(err)
	}
	target, ok := frames[section]
	if !ok {
		t.Fatalf("frame %q is missing", section)
	}
	decoder, err := zstd.NewReader(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer decoder.Close()
	raw, err := decoder.DecodeAll(payload[target.Offset:target.Offset+target.Length], nil)
	if err != nil {
		t.Fatal(err)
	}
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()
	raw = update(raw)
	encoded := encoder.EncodeAll(raw, nil)
	delta := len(encoded) - target.Length
	for key, entry := range frames {
		switch {
		case key == section:
			entry.Size, entry.Length = len(raw), len(encoded)
		case entry.Offset > target.Offset:
			entry.Offset += delta
		}
		frames[key] = entry
	}
	directory["frames"], _ = json.Marshal(frames)
	index, _ := json.Marshal(directory)
	result := binary.BigEndian.AppendUint32(bytes.Clone(header), uint32(len(index)))
	result = append(result, index...)
	result = append(result, payload[:target.Offset]...)
	result = append(result, encoded...)
	return append(result, payload[target.Offset+target.Length:]...)
}
