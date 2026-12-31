package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/slosh/go-rom-manager/internal/config"
)

// A mapping saved under old --source/--dest options must give no access to
// its folders, by any route, but must stay fixable.
func TestBlockedMapping(t *testing.T) {
	root := t.TempDir()
	dir := func(name string) string { return filepath.Join(root, name) }
	for _, f := range []string{"src/Game A.zip", "dst/Game A.zip", "old-src/Hidden S.zip", "old-dst/Hidden D.zip"} {
		if err := os.MkdirAll(filepath.Dir(dir(f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir(f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	for name, m := range map[string]config.Mapping{
		"destination":    {SourcePaths: []string{dir("src")}, DestPath: dir("old-dst")},
		"source":         {SourcePaths: []string{dir("old-src")}, DestPath: dir("dst")},
		"second source":  {SourcePaths: []string{dir("src"), dir("old-src")}, DestPath: dir("dst")},
		"no destination": {SourcePaths: []string{dir("src")}},
	} {
		t.Run(name, func(t *testing.T) {
			configPath := filepath.Join(t.TempDir(), "mappings.json")
			store, err := config.NewStore(configPath)
			if err != nil {
				t.Fatal(err)
			}
			m.Name = "Stale"
			m, err := store.Add(m)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.Add(config.Mapping{Name: "Fine", SourcePaths: []string{dir("src")}, DestPath: dir("dst")}); err != nil {
				t.Fatal(err)
			}
			cfg := &config.AppConfig{Sources: []string{dir("src")}, Dests: []string{dir("dst")}}
			ts := httptest.NewServer(New(cfg, store, fstest.MapFS{}).Handler())
			defer ts.Close()

			call := func(method, path, body string) (int, string) {
				t.Helper()
				req, err := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Accept", "application/json, text/event-stream")
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				out, err := io.ReadAll(resp.Body)
				if err != nil {
					t.Fatal(err)
				}
				return resp.StatusCode, string(out)
			}
			tool := func(name string) string {
				return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":{}}}`
			}

			for _, r := range []struct{ method, path, body string }{
				{"GET", "/api/mappings", ""},
				{"GET", "/api/mappings/" + m.ID, ""},
				{"GET", "/api/library", ""},
				{"GET", "/api/library/games?status=all", ""},
				{"GET", "/api/library/untracked", ""},
				{"POST", "/mcp", tool("list_mappings")},
				{"POST", "/mcp", tool("list_games")},
				{"POST", "/mcp", tool("list_untracked_files")},
			} {
				status, body := call(r.method, r.path, r.body)
				if status != http.StatusOK || !strings.Contains(body, "this server was started with") {
					t.Errorf("%s %s %s: %d %s, want 200 with the reason", r.method, r.path, r.body, status, body)
				}
				if strings.Contains(body, "Hidden") {
					t.Errorf("%s %s %s lists files of a blocked mapping: %s", r.method, r.path, r.body, body)
				}
			}
			if _, body := call("GET", "/api/library/games", ""); !strings.Contains(body, `"mappingName":"Fine","title":"Game A"`) {
				t.Errorf("the allowed mapping should still be listed: %s", body)
			}

			for _, body := range []string{`{"intended":[]}`, `{"intended":[{"name":"Game A.zip","dir":"` + filepath.ToSlash(dir("src")) + `"}]}`} {
				if status, out := call("POST", "/api/mappings/"+m.ID+"/sync", body); status != http.StatusForbidden {
					t.Errorf("sync = %d %s, want 403", status, out)
				}
			}
			for _, f := range []string{"src/Game A.zip", "dst/Game A.zip", "old-src/Hidden S.zip", "old-dst/Hidden D.zip"} {
				if _, err := os.Stat(dir(f)); err != nil {
					t.Error(err)
				}
			}
			if _, err := os.Stat(dir("old-dst/Game A.zip")); err == nil {
				t.Error("a file was copied into the blocked destination")
			}
			if data, _ := os.ReadFile(configPath); strings.Contains(strings.ToLower(string(data)), `"blocked"`) {
				t.Errorf("the block was saved to disk: %s", data)
			}

			fix, _ := json.Marshal(map[string]any{"name": "Stale", "sourcePaths": []string{dir("src")}, "destPath": dir("dst")})
			if status, out := call("PUT", "/api/mappings/"+m.ID, string(fix)); status != http.StatusOK {
				t.Fatalf("choosing allowed folders = %d %s", status, out)
			}
			if _, body := call("GET", "/api/mappings/"+m.ID, ""); !strings.Contains(body, `"blocked":""`) || !strings.Contains(body, "Game A.zip") {
				t.Errorf("mapping still blocked after choosing allowed folders: %s", body)
			}
		})
	}
}
