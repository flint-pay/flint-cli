//go:build catalogcheck

package e2e_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

// The schema contains secret property names, descriptions, and example
// credentials. The complete public document must survive both entry points.
func TestCatalogOpenAPIOutput(t *testing.T) {
	raw, err := os.ReadFile("../internal/spec/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/openapi.json" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(raw)
	}))
	defer server.Close()
	var doc any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		t.Fatal(err)
	}
	want := sha256.New()
	enc := json.NewEncoder(want)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"openapi", "get", "-o", "json"}, {"api", "get", "/v1/openapi.json", "-o", "json"}} {
		exit, out, stderr := runBuiltCLI(t, buildCLI(t), args, "", "", server.URL, "")
		got := sha256.Sum256([]byte(out))
		if exit != 0 || !bytes.Equal(got[:], want.Sum(nil)) {
			t.Errorf("%v changed the OpenAPI document: exit=%d bytes=%d stderr=%s", args, exit, len(out), stderr)
		}
	}
}
