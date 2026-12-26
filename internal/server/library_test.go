package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/slosh/go-rom-manager/internal/config"
	"github.com/slosh/go-rom-manager/internal/library"
)

func setupLibrary(t *testing.T) string {
	t.Helper()
	ts, src, dst, store := setupTestServer(t)
	if err := os.WriteFile(filepath.Join(dst, "Example Game 1 (USA).zip"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Add(config.Mapping{
		Name: "Console A", SourcePaths: []string{filepath.Join(src, "console-a")}, DestPath: dst,
	}); err != nil {
		t.Fatal(err)
	}
	return ts.URL
}

func TestLibraryREST(t *testing.T) {
	base := setupLibrary(t)
	for path, want := range map[string]int{
		"/api/library":                          200,
		"/api/library/games?mapping=console+a":  200,
		"/api/library/untracked":                200,
		"/api/library/games?mapping=nope":       404,
		"/api/library/games?status=bogus":       400,
		"/api/library/games?limit=ten":          400,
		"/mcp/":                                 404,
		"/.well-known/oauth-protected-resource": 404,
	} {
		resp, err := http.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != want {
			t.Errorf("GET %s = %d, want %d", path, resp.StatusCode, want)
		}
		if strings.HasSuffix(path, "console+a") {
			var page library.GamesPage
			if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
				t.Fatal(err)
			}
			if page.Total != 1 || page.Games[0].Title != "Example Game 1" {
				t.Errorf("games = %+v, want only Example Game 1", page.Games)
			}
		}
		resp.Body.Close()
	}
}

func TestMCP(t *testing.T) {
	base := setupLibrary(t)
	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: base + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 3 {
		t.Errorf("got %d tools, want 3", len(tools.Tools))
	}
	for _, tool := range tools.Tools {
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("tool %s is not marked read-only", tool.Name)
		}
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool.Name, Arguments: map[string]any{}})
		if err != nil {
			t.Fatalf("%s: %v", tool.Name, err)
		}
		if res.IsError || res.StructuredContent == nil {
			t.Errorf("%s failed: %+v", tool.Name, res.Content)
		}
	}

	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "list_games", Arguments: map[string]any{"mapping": "nope"}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Error("unknown mapping should be a tool error")
	}
}

func TestMCPRejectsCrossOriginBrowsers(t *testing.T) {
	base := setupLibrary(t)
	req, _ := http.NewRequest(http.MethodPost, base+"/mcp", strings.NewReader(`{}`))
	req.Header.Set("Origin", "https://example.com")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("status = %d, want 403", resp.StatusCode)
	}
}
