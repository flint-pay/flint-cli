// flint-notices lists the licenses of packages in the release binary.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

//go:generate go run . -root ../..

const noticeName = "THIRD_PARTY_NOTICES"

func main() {
	if len(os.Args) != 3 || os.Args[1] != "-root" {
		log.Fatal("usage: flint-notices -root DIRECTORY")
	}
	root := os.Args[2]
	raw, err := generate(root)
	if err == nil {
		err = os.WriteFile(filepath.Join(root, noticeName), raw, 0644)
	}
	if err != nil {
		log.Fatal(err)
	}
}

type dependency struct {
	Dir    string
	Module *struct {
		Path, Version, Dir string
		Main               bool
	}
}

func generate(root string) ([]byte, error) {
	type releaseTarget struct{ os, arch string }
	targets := []releaseTarget{
		{"darwin", "amd64"}, {"darwin", "arm64"}, {"linux", "amd64"}, {"linux", "arm64"}, {"windows", "amd64"},
	}
	notices := map[string][]byte{}
	goRoot := runtime.GOROOT()
	if err := collectNotices(notices, "Go standard library", goRoot, goRoot); err != nil {
		return nil, err
	}
	vendor := filepath.Join(goRoot, "src", "vendor")
	modules := map[string]bool{}
	for _, target := range targets {
		cmd := exec.Command("go", "list", "-mod=readonly", "-deps", "-json", "./cmd/flint")
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+target.os, "GOARCH="+target.arch)
		cmd.Stderr = os.Stderr
		data, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("list release dependencies for %s/%s: %w", target.os, target.arch, err)
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		for {
			var dep dependency
			err := decoder.Decode(&dep)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, err
			}
			if module := dep.Module; module != nil && !module.Main {
				label := module.Path + " " + module.Version
				modules[label] = true
				err = collectNotices(notices, label, module.Dir, dep.Dir)
			} else if strings.HasPrefix(dep.Dir, vendor+string(filepath.Separator)) {
				err = collectNotices(notices, "Go standard library vendored dependencies", vendor, dep.Dir)
			}
			if err != nil {
				return nil, err
			}
		}
	}
	for label := range modules {
		found := false
		for key := range notices {
			if path, ok := strings.CutPrefix(key, label+" / "); ok && isLicense(filepath.Base(path)) {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("no license found for linked module %s", label)
		}
	}
	var out bytes.Buffer
	fmt.Fprintln(&out, "Third-party notices for Flint CLI binaries")
	fmt.Fprintln(&out, "Generated from the dependencies of the supported release targets.")
	for _, label := range slices.Sorted(maps.Keys(notices)) {
		fmt.Fprintf(&out, "\n===== %s =====\n\n", label)
		out.Write(notices[label])
		out.WriteByte('\n')
	}
	return out.Bytes(), nil
}

func isLicense(name string) bool {
	name = strings.ToUpper(name)
	return strings.HasPrefix(name, "LICENSE") || strings.HasPrefix(name, "COPYING")
}

func collectNotices(notices map[string][]byte, label, root, dir string) error {
	if dir == "" || (dir != root && !strings.HasPrefix(dir, root+string(filepath.Separator))) {
		return fmt.Errorf("dependency path lies outside %s", label)
	}
	for {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			name := entry.Name()
			upper := strings.ToUpper(name)
			if entry.IsDir() || (!isLicense(name) && !strings.HasPrefix(upper, "NOTICE") && upper != "PATENTS") {
				continue
			}
			path := filepath.Join(dir, name)
			relative, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			key := label + " / " + filepath.ToSlash(relative)
			if _, ok := notices[key]; ok {
				continue
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			notices[key] = bytes.TrimRight(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n")), "\n")
		}
		if dir == root {
			return nil
		}
		dir = filepath.Dir(dir)
	}
}
