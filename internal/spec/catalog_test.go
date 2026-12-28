package spec

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestCatalogSnapshotReusesBuffer(t *testing.T) {
	c := requireCatalog()
	buffer := make([]byte, c.SnapshotSize)
	raw := buffer[:0]
	for i := range c.pages {
		raw = c.appendFrame(raw, pageName(i))
		if &raw[0] != &buffer[0] || cap(raw) != len(buffer) {
			t.Fatalf("page %d discarded the preallocated snapshot buffer", i)
		}
	}
}

func TestCatalogSnapshotParity(t *testing.T) {
	source, err := os.ReadFile("openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(source, OpenAPI()) {
		t.Fatal("catalog does not recover the exact source snapshot")
	}
	index := requireCatalog()
	var doc struct {
		Paths      map[string]map[string]map[string]any `json:"paths"`
		Components struct {
			Schemas map[string]map[string]any `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(source, &doc); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, methods := range doc.Paths {
		for _, expected := range methods {
			id, _ := expected["operationId"].(string)
			if id == "" {
				continue
			}
			count++
			var got map[string]any
			if !Operation(id, &got) || !reflect.DeepEqual(got, expected) {
				t.Fatalf("operation %s range differs from full snapshot", id)
			}
		}
	}
	if count != len(index.Operations) {
		t.Fatal("operation set differs")
	}
	if len(doc.Components.Schemas) != len(index.Schemas) {
		t.Fatal("schema set differs")
	}
	for name, expected := range doc.Components.Schemas {
		var got map[string]any
		if !Schema(name, &got) || !reflect.DeepEqual(got, expected) {
			t.Fatalf("schema %s range differs from full snapshot", name)
		}
	}
}

func TestMissingCatalogAndWrongBuildPin(t *testing.T) {
	pin, err := readPin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openCatalog(nil, pin); err == nil {
		t.Fatal("missing bytes accepted as a catalog")
	}
	if err := CheckCatalog("incompatible-build-hash"); err == nil {
		t.Fatal("mismatched build hash accepted")
	}
	if err := CheckCatalog(pin.SHA256); err != nil {
		t.Fatal(err)
	}
}
