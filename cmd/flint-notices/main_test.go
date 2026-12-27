package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestThirdPartyNoticesAreCurrent(t *testing.T) {
	root := filepath.Join("..", "..")
	want, err := generate(root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, noticeName))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("third-party notices are stale. Run go generate ./cmd/flint-notices")
	}
}
