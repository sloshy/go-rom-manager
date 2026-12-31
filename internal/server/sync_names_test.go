package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/slosh/go-rom-manager/internal/config"
)

// Every rejected sync must leave the destination, its surroundings and the
// saved manual groups exactly as they were.
func TestSync_RejectsBadNamesWithoutChanges(t *testing.T) {
	ts, srcRoot, dstRoot, store := setupTestServer(t)
	src := filepath.Join(srcRoot, "console-a")
	dst := filepath.Join(dstRoot, "console-a")
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(srcRoot, "outside.txt"), "secret")
	write(filepath.Join(src, "sub", "inner.txt"), "inner")
	write(filepath.Join(dstRoot, "outside.txt"), "original")
	// Managed and unselected below, so an accepted sync would delete it.
	write(filepath.Join(dst, "Example Game 1 (Japan).zip"), "keep")

	m, err := store.Add(config.Mapping{Name: "Test Mapping", SourcePaths: []string{src}, DestPath: dst})
	if err != nil {
		t.Fatal(err)
	}

	for name, wantStatus := range map[string]int{
		"../outside.txt":                  http.StatusBadRequest,
		"sub/inner.txt":                   http.StatusBadRequest,
		filepath.Join(src, "outside.txt"): http.StatusBadRequest,
		"..":                              http.StatusBadRequest,
		"":                                http.StatusBadRequest,
		"sub":                             http.StatusConflict,
		"Not In Source.zip":               http.StatusConflict,
	} {
		body, _ := json.Marshal(map[string]any{
			"intended":     intendedFiles(src, "Example Game 1 (USA).zip", name),
			"manualGroups": map[string]string{"Example Game 1 (USA).zip": "Changed"},
		})
		resp, err := http.Post(ts.URL+"/api/mappings/"+m.ID+"/sync", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != wantStatus {
			t.Errorf("name %q: status = %d, want %d", name, resp.StatusCode, wantStatus)
		}
		if got, _ := os.ReadFile(filepath.Join(dstRoot, "outside.txt")); string(got) != "original" {
			t.Errorf("name %q: file outside the destination = %q, want it untouched", name, got)
		}
		entries, err := os.ReadDir(dst)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != "Example Game 1 (Japan).zip" {
			t.Errorf("name %q: destination changed: %v", name, entries)
		}
		if got, _ := store.Get(m.ID); len(got.ManualGroups) != 0 {
			t.Errorf("name %q: manual groups were saved: %v", name, got.ManualGroups)
		}
	}
}

// A file already in the destination needs no copy, so losing it from the
// source (a stale page, an unmounted folder) must not block the sync.
func TestSync_AllowsMissingSourceForFileAlreadyInDest(t *testing.T) {
	ts, srcRoot, dst, store := setupTestServer(t)
	src := filepath.Join(srcRoot, "console-a")
	const gone = "Not In Source.zip"
	if err := os.WriteFile(filepath.Join(dst, gone), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := store.Add(config.Mapping{Name: "Test Mapping", SourcePaths: []string{src}, DestPath: dst})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"intended": intendedFiles(src, gone, "Example Game 1 (USA).zip")})
	resp, err := http.Post(ts.URL+"/api/mappings/"+m.ID+"/sync", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	for _, name := range []string{gone, "Example Game 1 (USA).zip"} {
		if _, err := os.Stat(filepath.Join(dst, name)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSync_ReportsKeptFiles(t *testing.T) {
	ts, srcRoot, dst, store := setupTestServer(t)
	src := filepath.Join(srcRoot, "console-a")
	const name = "Example Game 1 (USA).zip"
	m, err := store.Add(config.Mapping{Name: "Test Mapping", SourcePaths: []string{src}, DestPath: dst})
	if err != nil {
		t.Fatal(err)
	}
	sync := func() string {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"intended": intendedFiles(src, name)})
		resp, err := http.Post(ts.URL+"/api/mappings/"+m.ID+"/sync", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out bytes.Buffer
		if _, err := out.ReadFrom(resp.Body); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out.String())
	}
	// A folder by that name isn't listed as a file, so the copy is tried.
	if err := os.Mkdir(filepath.Join(dst, name), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, want := sync(), `{"copied":[],"deleted":[],"kept":["`+name+`"]}`; got != want {
		t.Errorf("response = %s, want %s", got, want)
	}
	if err := os.Remove(filepath.Join(dst, name)); err != nil {
		t.Fatal(err)
	}
	if got, want := sync(), `{"copied":["`+name+`"],"deleted":[],"kept":[]}`; got != want {
		t.Errorf("response = %s, want %s", got, want)
	}
}
