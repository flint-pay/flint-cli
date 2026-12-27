package e2e_test

import (
	"bytes"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"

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
		{"wrong snapshot with valid checksum", func(data []byte) {
			// Change the snapshot ID and reseal the bytes so this exercises
			// the independent provenance check, not just the integrity check.
			const digestOffset = len("FLINTCAT") + 1
			const bodyOffset = digestOffset + sha256.Size
			pin := []byte(apispec.SnapshotHash())
			index := bytes.Index(data[bodyOffset:], pin)
			if index < 0 {
				t.Fatal("catalog snapshot pin missing")
			}
			data[bodyOffset+index] ^= 1
			digest := sha256.Sum256(data[bodyOffset:])
			copy(data[digestOffset:bodyOffset], digest[:])
		}},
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
