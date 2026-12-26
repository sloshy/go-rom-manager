package library

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/slosh/go-rom-manager/internal/config"
	"github.com/slosh/go-rom-manager/internal/fsutil"
)

func dirWith(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func query(t *testing.T, m config.Mapping, q Query) GamesPage {
	t.Helper()
	page, err := Games([]config.Mapping{m}, q)
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func titles(p GamesPage) []string {
	out := []string{}
	for _, g := range p.Games {
		out = append(out, g.Title)
	}
	return out
}

func destNames(v Variant) []string {
	out := []string{}
	for _, f := range v.DestFiles {
		out = append(out, f.Name)
	}
	return out
}

func TestGamesFilters(t *testing.T) {
	m := config.Mapping{
		ID: "a", Name: "Console A",
		SourcePaths: []string{dirWith(t, "Game 1 (USA).zip", "Game 1 (Japan).zip", "Game 2 (USA, Europe) (Rev 1).zip", "Game 3 (World).zip")},
		DestPath:    dirWith(t, "Game 1 (USA).zip", "Game 2 (USA, Europe) (Rev 1).zip"),
	}
	for _, tc := range []struct {
		name string
		q    Query
		want []string
	}{
		{"default is synced", Query{}, []string{"Game 1", "Game 2"}},
		{"not synced", Query{Status: StatusNotSynced}, []string{"Game 3"}},
		{"all", Query{Status: StatusAll}, []string{"Game 1", "Game 2", "Game 3"}},
		{"tag", Query{Tag: "europe"}, []string{"Game 2"}},
		{"tag on unsynced variant", Query{Tag: "Japan"}, []string{}},
		{"search", Query{Search: "GAME 1"}, []string{"Game 1"}},
		{"by name", Query{Mapping: "console a"}, []string{"Game 1", "Game 2"}},
		{"page", Query{Status: StatusAll, Limit: 1, Offset: 1}, []string{"Game 2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := titles(query(t, m, tc.q)); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("titles = %v, want %v", got, tc.want)
			}
		})
	}

	if got := query(t, m, Query{Status: StatusAll, Limit: 1}).Total; got != 3 {
		t.Errorf("Total = %d, want 3", got)
	}
	v := query(t, m, Query{Search: "Game 1"}).Games[0].Variants
	if len(v) != 1 || !reflect.DeepEqual(v[0].Tags, []string{"USA"}) || v[0].DestFiles[0].Size != 4 {
		t.Errorf("variants = %+v, want only the synced USA one with its size", v)
	}
}

func TestGamesErrors(t *testing.T) {
	ms := []config.Mapping{{ID: "a", Name: "Same"}, {ID: "b", Name: "same"}}
	if _, err := Games(ms, Query{Mapping: "nope"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown mapping: err = %v, want ErrNotFound", err)
	}
	for _, q := range []Query{{Mapping: "same"}, {Status: "bogus"}, {Limit: -1}, {Offset: -1}} {
		if _, err := Games(ms, q); err == nil {
			t.Errorf("Games(%+v) succeeded, want an error", q)
		}
	}
}

func TestExtractedArchiveIsTracked(t *testing.T) {
	m := config.Mapping{
		SourcePaths:       []string{dirWith(t, "Game (USA).zip")},
		DestPath:          dirWith(t, "Game (USA).cue", "Game (USA) (Track 1).bin", "Game (USA) (Track 2).bin", "Other.bin"),
		AllowedExtensions: []string{".cue", ".bin"},
	}
	v := query(t, m, Query{}).Games[0].Variants[0]
	if v.Status != StatusSynced || len(v.DestFiles) != 3 {
		t.Errorf("variant = %+v, want synced with 3 destination files", v)
	}
	page, err := Untracked([]config.Mapping{m}, "", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || page.Files[0].Name != "Other.bin" {
		t.Errorf("untracked = %+v, want only Other.bin", page.Files)
	}
}

func variantStatuses(p GamesPage) map[string]string {
	out := map[string]string{}
	for _, g := range p.Games {
		for _, v := range g.Variants {
			out[v.SourceFiles[0].Name] = v.Status
		}
	}
	return out
}

func TestVariantStatus(t *testing.T) {
	cueBin := []string{".cue", ".bin"}
	for _, tc := range []struct {
		name      string
		src, dest []string
		exts      []string
		want      map[string]string // first source file of each variant → status
	}{
		{"missing tracks are not hidden by the cue's allowed extension",
			[]string{"Game (USA).cue", "Game (USA) (Track 1).bin", "Game (USA) (Track 2).bin"},
			[]string{"Game (USA).cue"}, cueBin,
			map[string]string{"Game (USA) (Track 1).bin": StatusPartial}},
		{"cue and single bin are one variant",
			[]string{"Game (USA).cue", "Game (USA).bin"}, []string{"Game (USA).cue"}, nil,
			map[string]string{"Game (USA).bin": StatusPartial}},
		{"conversion covers a whole set",
			[]string{"Game (USA).cue", "Game (USA) (Track 1).bin"}, []string{"Game (USA).chd"}, []string{".chd"},
			map[string]string{"Game (USA) (Track 1).bin": StatusSynced}},
		{"one unknown track does not cover a set",
			[]string{"Game (USA).cue", "Game (USA) (Track 1).bin"}, []string{"Game (USA) (Track 9).bin"}, cueBin,
			map[string]string{"Game (USA) (Track 1).bin": StatusPartial}},
		{"sides are one variant even when zipped",
			[]string{"Game (Side A).zip", "Game (Side B).zip"}, []string{"Game (Side A).zip"}, nil,
			map[string]string{"Game (Side A).zip": StatusPartial}},
		{"other dumps are separate variants",
			[]string{"Game (USA) [!].zip", "Game (USA) [b1].zip"}, []string{"Game (USA) [!].zip"}, nil,
			map[string]string{"Game (USA) [!].zip": StatusSynced, "Game (USA) [b1].zip": StatusNotSynced}},
		{"other formats are separate variants",
			[]string{"Game (USA).zip", "Game (USA).7z"}, []string{"Game (USA).zip"}, nil,
			map[string]string{"Game (USA).zip": StatusSynced, "Game (USA).7z": StatusNotSynced}},
		{"an archive beside a set is separate",
			[]string{"Game (USA).cue", "Game (USA).bin", "Game (USA).zip"}, []string{"Game (USA).cue", "Game (USA).bin"}, nil,
			map[string]string{"Game (USA).bin": StatusSynced, "Game (USA).zip": StatusNotSynced}},
		{"a conversion is credited to the dump it is named after",
			[]string{"Game (USA) [!].zip", "Game (USA) [b1].zip"}, []string{"Game (USA) [b1].rvz"}, []string{".rvz"},
			map[string]string{"Game (USA) [!].zip": StatusNotSynced, "Game (USA) [b1].zip": StatusSynced}},
		{"alternate extension ignored unless allowed",
			[]string{"Game (USA).zip"}, []string{"Game (USA).rvz"}, nil,
			map[string]string{"Game (USA).zip": StatusNotSynced}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := config.Mapping{
				SourcePaths: []string{dirWith(t, tc.src...)}, DestPath: dirWith(t, tc.dest...), AllowedExtensions: tc.exts,
			}
			if got := variantStatuses(query(t, m, Query{Status: StatusAll})); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("statuses = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPartialCountsAsSyncedAndListsMissing(t *testing.T) {
	m := config.Mapping{
		SourcePaths: []string{dirWith(t, "Game (USA).cue", "Game (USA) (Track 1).bin")},
		DestPath:    dirWith(t, "Game (USA).cue"),
	}
	for _, status := range []string{StatusSynced, StatusPartial} {
		v := query(t, m, Query{Status: status}).Games[0].Variants[0]
		if !reflect.DeepEqual(v.MissingFiles, []string{"Game (USA) (Track 1).bin"}) {
			t.Errorf("%s: MissingFiles = %v", status, v.MissingFiles)
		}
	}
	if s := Summaries([]config.Mapping{m})[0]; s.SyncedGames != 1 {
		t.Errorf("SyncedGames = %d, want 1", s.SyncedGames)
	}
}

func TestConvertedFileIsCreditedOnce(t *testing.T) {
	first, second := dirWith(t, "Game (USA).zip"), dirWith(t, "Game (USA).7z")
	m := config.Mapping{
		SourcePaths: []string{first, second}, DestPath: dirWith(t, "Game (USA).rvz"), AllowedExtensions: []string{".rvz"},
	}
	page := query(t, m, Query{})
	if len(page.Games[0].Variants) != 1 {
		t.Fatalf("variants = %+v, want only the first source's", page.Games[0].Variants)
	}
	v := page.Games[0].Variants[0]
	if v.SourceFiles[0].Dir != first || !v.DestFiles[0].Converted {
		t.Errorf("variant = %+v, want the first source's file, converted", v)
	}
}

func TestSetSplitAcrossSourcesIsOneVariant(t *testing.T) {
	first, second := dirWith(t, "Game.cue"), dirWith(t, "Game.cue", "Game.bin")
	m := config.Mapping{SourcePaths: []string{first, second}, DestPath: dirWith(t, "Game.cue", "Game.bin")}
	vs := query(t, m, Query{}).Games[0].Variants
	if len(vs) != 1 || vs[0].Status != StatusSynced {
		t.Errorf("variants = %+v, want one synced", vs)
	}
}

func TestPrimarySourceOwnsDuplicatesAndManualGroups(t *testing.T) {
	first := dirWith(t, "Game (USA).zip")
	primary := dirWith(t, "Game (USA).zip", "Localized Game (Japan).zip")
	m := config.Mapping{
		SourcePaths:   []string{first, primary},
		PrimarySource: primary,
		DestPath:      dirWith(t, "Game (USA).zip"),
		ManualGroups:  map[string]string{"Localized Game (Japan).zip": "Game"},
	}
	page := query(t, m, Query{Status: StatusAll})
	if page.Total != 1 || len(page.Games[0].Variants) != 2 {
		t.Fatalf("games = %+v, want one game with two variants", page.Games)
	}
	for _, v := range page.Games[0].Variants {
		if v.SourceFiles[0].Dir != primary {
			t.Errorf("owner = %q, want primary %q", v.SourceFiles[0].Dir, primary)
		}
	}
	if got := query(t, m, Query{Status: StatusAll, Search: "localized"}); got.Total != 1 || len(got.Games[0].Variants) != 1 {
		t.Errorf("search by filename = %+v, want only the localized variant", got.Games)
	}
}

func TestTagFilterAcceptsReturnedTags(t *testing.T) {
	files := []string{"Game (USA, Europe) (Rev 1).zip"}
	m := config.Mapping{SourcePaths: []string{dirWith(t, files...)}, DestPath: dirWith(t, files...)}
	for _, tag := range []string{"USA, Europe", "usa", " Rev 1 "} {
		if got := query(t, m, Query{Tag: tag}).Total; got != 1 {
			t.Errorf("tag %q matched %d games, want 1", tag, got)
		}
	}
	if got := query(t, m, Query{Tag: "Rev"}).Total; got != 0 {
		t.Errorf("partial tag matched %d games, want 0", got)
	}
}

func TestSuspiciousFoldersWarn(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone")
	full := dirWith(t, "Game.zip")
	for name, m := range map[string]config.Mapping{
		"missing source": {SourcePaths: []string{missing}, DestPath: full},
		"empty source":   {SourcePaths: []string{t.TempDir()}, DestPath: full},
		"missing dest":   {SourcePaths: []string{full}, DestPath: missing},
		"empty dest":     {SourcePaths: []string{full}, DestPath: t.TempDir()},
	} {
		ms := []config.Mapping{m}
		untracked, err := Untracked(ms, "", 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		if n := len(Summaries(ms)[0].Warnings); n != 1 {
			t.Errorf("%s: %d summary warnings, want 1", name, n)
		}
		if len(query(t, m, Query{}).Warnings) != 1 || len(untracked.Warnings) != 1 {
			t.Errorf("%s: warning missing from a page", name)
		}
	}
}

func TestPagingVisitsEverythingOnce(t *testing.T) {
	var src []string
	for i := range MaxLimit + 5 {
		src = append(src, fmt.Sprintf("Game %03d.zip", i))
	}
	m := config.Mapping{SourcePaths: []string{dirWith(t, src...)}, DestPath: dirWith(t, "x.txt", "y.txt", "z.txt")}
	seen := map[string]bool{}
	pages := 0
	for offset := 0; ; pages++ {
		p := query(t, m, Query{Status: StatusAll, Limit: 10 * MaxLimit, Offset: offset})
		if len(p.Games) > MaxLimit {
			t.Fatalf("page has %d games, over the maximum", len(p.Games))
		}
		for _, title := range titles(p) {
			seen[title] = true
		}
		if offset = p.NextOffset; offset == 0 {
			break
		}
	}
	if len(seen) != len(src) || pages != 1 {
		t.Errorf("saw %d games after %d extra pages, want %d after 1", len(seen), pages, len(src))
	}
	u, err := Untracked([]config.Mapping{m}, "", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(u.Files) != 1 || u.Files[0].Name != "y.txt" || u.Total != 3 || u.NextOffset != 2 {
		t.Errorf("untracked page = %+v", u)
	}
}

func TestHiddenFilesAreIgnored(t *testing.T) {
	m := config.Mapping{SourcePaths: []string{dirWith(t, ".DS_Store", "Game.zip")}, DestPath: dirWith(t, ".sync-1.tmp", "Game.zip")}
	if s := Summaries([]config.Mapping{m})[0]; s.SourceGames != 1 || s.DestFiles != 1 || s.UntrackedFiles != 0 {
		t.Errorf("summary = %+v, want hidden files left out", s)
	}
}

// For single-file variants the library must agree with sync: everything it
// calls synced needs no copy, everything missing does, and untracked files
// are never deleted. (Multi-file variants differ; see the package comment.)
func TestAgreesWithComputeSync(t *testing.T) {
	src := []string{"Game 1 (USA).zip", "Game 2 (USA).zip", "Game 3 (USA).zip"}
	dir := dirWith(t, src...)
	m := config.Mapping{
		SourcePaths:       []string{dir},
		DestPath:          dirWith(t, "Game 1 (USA).zip", "Game 2 (USA).RVZ", "Game 3 (USA).iso"),
		AllowedExtensions: []string{".rvz"},
	}
	var intended []fsutil.SourceFile
	for _, f := range src {
		intended = append(intended, fsutil.SourceFile{Name: f, Dir: dir})
	}
	plan, err := fsutil.ComputeSync(intended, src, m.DestPath, m.AllowedExtensions)
	if err != nil {
		t.Fatal(err)
	}
	wantMissing := []string{}
	for _, f := range plan.ToCopy {
		wantMissing = append(wantMissing, f.Name)
	}
	gotMissing := []string{}
	for _, g := range query(t, m, Query{Status: StatusAll}).Games {
		for _, v := range g.Variants {
			gotMissing = append(gotMissing, v.MissingFiles...)
		}
	}
	if !reflect.DeepEqual(gotMissing, wantMissing) {
		t.Errorf("missing = %v, sync would copy %v", gotMissing, wantMissing)
	}

	all, err := fsutil.ComputeSync(nil, src, m.DestPath, m.AllowedExtensions)
	if err != nil {
		t.Fatal(err)
	}
	if len(all.ToDelete) != 2 {
		t.Fatalf("ToDelete = %v, want the 2 managed files", all.ToDelete)
	}
	page, _ := Untracked([]config.Mapping{m}, "", 0, 0)
	if page.Total != 1 || page.Files[0].Name != "Game 3 (USA).iso" {
		t.Errorf("untracked = %+v, want only the .iso", page.Files)
	}
	if got := destNames(query(t, m, Query{Search: "Game 2"}).Games[0].Variants[0]); !reflect.DeepEqual(got, []string{"Game 2 (USA).RVZ"}) {
		t.Errorf("Game 2 destination = %v", got)
	}
}
