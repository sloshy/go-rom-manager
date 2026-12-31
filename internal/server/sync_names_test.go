package server

import (
	"archive/zip"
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
	if got, want := sync(), `{"copied":[],"deleted":[],"kept":["`+name+`"],"replaced":[]}`; got != want {
		t.Errorf("response = %s, want %s", got, want)
	}
	if err := os.Remove(filepath.Join(dst, name)); err != nil {
		t.Fatal(err)
	}
	if got, want := sync(), `{"copied":["`+name+`"],"deleted":[],"kept":[],"replaced":[]}`; got != want {
		t.Errorf("response = %s, want %s", got, want)
	}
}

func TestSync_SwitchingZipVersions(t *testing.T) {
	const usa, europe, japan = "Game (USA).zip", "Game (Europe).zip", "Other Title (Japan).zip"
	ts, srcRoot, dst, store := setupTestServer(t)
	src := filepath.Join(srcRoot, "zips")
	if err := os.Mkdir(src, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{usa, europe, japan} {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		f, err := zw.Create("rom.bin")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(name)); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, name), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m, err := store.Add(config.Mapping{Name: "Test Mapping", SourcePaths: []string{src}, DestPath: dst, ExtractArchives: true})
	if err != nil {
		t.Fatal(err)
	}
	rom := filepath.Join(dst, "rom.bin")
	sync := func(manual map[string]string, wantRom, wantReplaced, wantKept string, names ...string) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"intended": intendedFiles(src, names...), "manualGroups": manual})
		resp, err := http.Post(ts.URL+"/api/mappings/"+m.ID+"/sync", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var res struct{ Replaced, Kept []string }
		if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(rom); string(got) != wantRom {
			t.Errorf("syncing %v: rom.bin = %q, want %q", names, got, wantRom)
		}
		if got := strings.Join(res.Replaced, ","); got != wantReplaced {
			t.Errorf("syncing %v: replaced = %q, want %q", names, got, wantReplaced)
		}
		if got := strings.Join(res.Kept, ","); got != wantKept {
			t.Errorf("syncing %v: kept = %q, want %q", names, got, wantKept)
		}
	}
	sync(nil, usa, "", "", usa)
	sync(nil, europe, "rom.bin", "", europe)
	sync(nil, usa, "rom.bin", "", usa)
	sync(nil, usa, "", "rom.bin", japan) // a different game
	sync(map[string]string{japan: "Game"}, japan, "rom.bin", "", japan)
	sync(map[string]string{japan: "Game"}, usa, "rom.bin", "", usa)

	// A loose file the user selected is not a leftover, even if identical.
	if err := os.WriteFile(filepath.Join(src, "rom.bin"), []byte(usa), 0o644); err != nil {
		t.Fatal(err)
	}
	sync(nil, usa, "", "rom.bin", europe, "rom.bin")
}
