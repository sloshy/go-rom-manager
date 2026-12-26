package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/slosh/go-rom-manager/internal/library"
)

// The library endpoints and the MCP tools are two front ends over the
// same read-only queries in internal/library.

func (s *Server) handleLibrarySummary(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"mappings": library.Summaries(s.store.All())})
}

func (s *Server) handleLibraryGames(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, offset, err := pageParams(q)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	page, err := library.Games(s.store.All(), library.Query{
		Mapping: q.Get("mapping"),
		Search:  q.Get("search"),
		Tag:     q.Get("tag"),
		Status:  q.Get("status"),
		Limit:   limit,
		Offset:  offset,
	})
	writeLibrary(w, page, err)
}

func (s *Server) handleLibraryUntracked(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, offset, err := pageParams(q)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	page, err := library.Untracked(s.store.All(), q.Get("mapping"), limit, offset)
	writeLibrary(w, page, err)
}

func writeLibrary(w http.ResponseWriter, page any, err error) {
	switch {
	case errors.Is(err, library.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case err != nil:
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeJSON(w, http.StatusOK, page)
	}
}

func pageParams(q url.Values) (limit, offset int, err error) {
	for name, dst := range map[string]*int{"limit": &limit, "offset": &offset} {
		if v := q.Get(name); v != "" {
			if *dst, err = strconv.Atoi(v); err != nil {
				return 0, 0, fmt.Errorf("%s must be a whole number", name)
			}
		}
	}
	return limit, offset, nil
}

const mcpInstructions = `Read-only view of a ROM file manager. A mapping copies chosen files from
one or more source folders into one destination folder. Files are grouped into games by title, and
each game has variants told apart by filename tags such as region or revision, e.g. (USA) (Rev 1).
Start with list_mappings. Results are read from disk on each call. Check "warnings" before drawing
conclusions: a missing, unreadable or empty folder (often an unmounted drive) is reported there, and
until it is fixed files can wrongly look unsynced or untracked. Matching is by filename only; file
contents are never checked. These tools cannot change
selections or run a sync; the user does that in the web UI.`

type listMappingsOut struct {
	Mappings []library.Summary `json:"mappings"`
}

type listGamesIn struct {
	Mapping string `json:"mapping,omitempty" jsonschema:"mapping ID or name; omit to search every mapping"`
	Search  string `json:"search,omitempty" jsonschema:"case-insensitive text to find in the game title or source filenames"`
	Tag     string `json:"tag,omitempty" jsonschema:"only variants with this filename tag, e.g. USA or Rev 1 (case-insensitive, not a partial match)"`
	Status  string `json:"status,omitempty" jsonschema:"synced (default): variants fully or partly in the destination; partial: variants with some files missing; not_synced: only games with no variant at all in the destination; all: everything. To find unsynced variants of games that have another variant synced, use all and check each variant's status."`
	Limit   int    `json:"limit,omitempty" jsonschema:"games per page, default 50, maximum 200"`
	Offset  int    `json:"offset,omitempty" jsonschema:"number of games to skip; pass nextOffset from the previous page"`
}

type listUntrackedIn struct {
	Mapping string `json:"mapping,omitempty" jsonschema:"mapping ID or name; omit for every mapping"`
	Limit   int    `json:"limit,omitempty" jsonschema:"files per page, default 50, maximum 200"`
	Offset  int    `json:"offset,omitempty" jsonschema:"number of files to skip; pass nextOffset from the previous page"`
}

// mcpLimit applies smaller pages than REST, since every result lands in a
// model's context. Negative values pass through to be rejected.
func mcpLimit(n int) int {
	if n == 0 {
		return 50
	}
	return min(n, 200)
}

// listGamesSchema is the inferred input schema with status as an enum.
func listGamesSchema() *jsonschema.Schema {
	schema, err := jsonschema.For[listGamesIn](nil)
	if err != nil {
		panic(err) // static type; can only fail if listGamesIn is edited badly
	}
	schema.Properties["status"].Enum = []any{
		library.StatusSynced, library.StatusPartial, library.StatusNotSynced, library.StatusAll,
	}
	return schema
}

// mcpHandler serves the library queries as MCP tools over streamable
// HTTP. It is stateless, so there are no sessions to expire. All tools
// are read-only: the server has no authentication, and sync deletes files.
func (s *Server) mcpHandler() http.Handler {
	srv := mcp.NewServer(
		&mcp.Implementation{Name: "go-rom-manager", Version: "1.0.0"},
		&mcp.ServerOptions{Instructions: mcpInstructions},
	)
	closedWorld := false
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &closedWorld}

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_mappings",
		Description: "List every mapping with its folders and counts of source games, synced games, destination files and untracked files. Synced games include partly synced ones.",
		Annotations: readOnly,
	}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, listMappingsOut, error) {
		return nil, listMappingsOut{Mappings: library.Summaries(s.store.All())}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name: "list_games",
		Description: "Find games and see which versions are synced. Each variant has its filename tags, status " +
			"(synced, partial or not_synced), source files, missing files, and destination files with size and " +
			"modified time. Different dumps or formats of one release are separate variants. \"nextOffset\" is " +
			"present when there are more results.",
		InputSchema: listGamesSchema(),
		Annotations: readOnly,
	}, func(_ context.Context, _ *mcp.CallToolRequest, in listGamesIn) (*mcp.CallToolResult, library.GamesPage, error) {
		in.Limit = mcpLimit(in.Limit)
		page, err := library.Games(s.store.All(), library.Query(in))
		return nil, page, err
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name: "list_untracked_files",
		Description: "List destination files that match nothing currently readable in the mapping's sources. " +
			"This does not mean they are safe to delete: they may be the only copy, and a source may be offline (see warnings).",
		Annotations: readOnly,
	}, func(_ context.Context, _ *mcp.CallToolRequest, in listUntrackedIn) (*mcp.CallToolResult, library.UntrackedPage, error) {
		page, err := library.Untracked(s.store.All(), in.Mapping, mcpLimit(in.Limit), in.Offset)
		return nil, page, err
	})

	handler := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true},
	)
	// Stops other websites from calling the endpoint through a browser.
	return http.NewCrossOriginProtection().Handler(handler)
}
