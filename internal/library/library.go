// Package library answers read-only questions about what each mapping has
// synced: which games, which variants of them, and which destination files
// represent each one. Like the editor, it derives everything from disk on
// every call.
//
// It answers "is this version present?", which is stricter than
// fsutil.ComputeSync's "would sync copy this?": sync lets any unselected
// allowed-extension file with the same variant key stand in for a whole
// variant, even a single track. Here the other tracks are reported missing.
package library

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/slosh/go-rom-manager/internal/config"
	"github.com/slosh/go-rom-manager/internal/fsutil"
	"github.com/slosh/go-rom-manager/internal/games"
)

// Variant and game-filter statuses. A variant is partial when only some
// of its source files (e.g. some tracks) are represented in the
// destination.
const (
	StatusSynced    = "synced"
	StatusPartial   = "partial"
	StatusNotSynced = "not_synced"
	StatusAll       = "all"
)

// sheetExts are descriptor files that make same-named files one set.
var sheetExts = map[string]bool{".cue": true, ".gdi": true, ".ccd": true, ".mds": true}

// containerExts are formats that hold a whole game by themselves, so next
// to a set of tracks they are an alternative, not a missing piece.
var containerExts = map[string]bool{
	".zip": true, ".7z": true, ".rar": true, ".chd": true, ".cso": true, ".pbp": true, ".rvz": true,
}

// Page size bounds for Games and Untracked.
const (
	DefaultLimit = 100
	MaxLimit     = 500
)

// ErrNotFound means no mapping has the requested ID or name.
var ErrNotFound = errors.New("mapping not found")

// Summary describes one mapping and how much of it is synced.
type Summary struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	SourcePaths    []string `json:"sourcePaths"`
	DestPath       string   `json:"destPath"`
	SourceGames    int      `json:"sourceGames"`
	SyncedGames    int      `json:"syncedGames"`
	DestFiles      int      `json:"destFiles"`
	UntrackedFiles int      `json:"untrackedFiles"`
	Warnings       []string `json:"warnings"`
}

// DestFile is a file in a mapping's destination directory.
type DestFile struct {
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	// Converted marks a file matched to its source by title and tags
	// because it has one of the mapping's allowed extensions, rather than
	// by exact name.
	Converted bool `json:"converted,omitempty"`
}

// Variant is one version of a game. The files of a multi-file version
// (tracks, sides, a cue sheet and its bins) are collapsed into it; other
// dumps and formats of the same release are separate variants. A filename
// present in several sources is listed once, under the source that owns it.
type Variant struct {
	Tags         []string            `json:"tags"`
	Status       string              `json:"status"`
	SourceFiles  []fsutil.SourceFile `json:"sourceFiles"`
	MissingFiles []string            `json:"missingFiles"`
	DestFiles    []DestFile          `json:"destFiles"`
}

// Game is a title within a mapping, with the variants a query matched.
type Game struct {
	MappingID   string    `json:"mappingId"`
	MappingName string    `json:"mappingName"`
	Title       string    `json:"title"`
	Variants    []Variant `json:"variants"`
}

// Query filters Games. Zero values mean every mapping, any title, any
// tag, synced only, and the default page size.
type Query struct {
	Mapping string
	Search  string
	Tag     string
	Status  string
	Limit   int
	Offset  int
}

// GamesPage is one page of Games results. Total counts all matches.
type GamesPage struct {
	Games      []Game   `json:"games"`
	Total      int      `json:"total"`
	NextOffset int      `json:"nextOffset,omitempty"` // set when more results follow
	Warnings   []string `json:"warnings"`
}

// UntrackedFile is a destination file with no counterpart in any source,
// which sync therefore never touches.
type UntrackedFile struct {
	MappingID   string `json:"mappingId"`
	MappingName string `json:"mappingName"`
	DestFile
}

// UntrackedPage is one page of Untracked results. Total counts all matches.
type UntrackedPage struct {
	Files      []UntrackedFile `json:"files"`
	Total      int             `json:"total"`
	NextOffset int             `json:"nextOffset,omitempty"` // set when more results follow
	Warnings   []string        `json:"warnings"`
}

// Summaries reports on every mapping.
func Summaries(mappings []config.Mapping) []Summary {
	out := make([]Summary, 0, len(mappings))
	listings := folders.listAll(mappings)
	for _, m := range mappings {
		s := scan(m, listings)
		sum := Summary{
			ID:             m.ID,
			Name:           m.Name,
			SourcePaths:    append([]string{}, m.SourcePaths...),
			DestPath:       m.DestPath,
			SourceGames:    len(s.games),
			DestFiles:      s.destCount,
			UntrackedFiles: len(s.untracked),
			Warnings:       s.warnings,
		}
		for _, g := range s.games {
			if g.synced() {
				sum.SyncedGames++
			}
		}
		out = append(out, sum)
	}
	return out
}

// Games returns the games matching q, in mapping order then by title.
func Games(mappings []config.Mapping, q Query) (GamesPage, error) {
	switch q.Status {
	case "":
		q.Status = StatusSynced
	case StatusSynced, StatusPartial, StatusNotSynced, StatusAll:
	default:
		return GamesPage{}, fmt.Errorf("status must be %q, %q, %q or %q", StatusSynced, StatusPartial, StatusNotSynced, StatusAll)
	}
	q.Tag = strings.TrimSpace(q.Tag)
	selected, err := selectMappings(mappings, q.Mapping)
	if err != nil {
		return GamesPage{}, err
	}
	limit, err := pageLimit(q.Limit, q.Offset)
	if err != nil {
		return GamesPage{}, err
	}

	page := GamesPage{Games: []Game{}, Warnings: []string{}}
	listings := folders.listAll(selected)
	for _, m := range selected {
		s := scan(m, listings)
		page.Warnings = append(page.Warnings, prefixed(m, s.warnings)...)
		for _, g := range s.games {
			variants := g.match(q)
			if len(variants) == 0 {
				continue
			}
			if page.Total >= q.Offset && len(page.Games) < limit {
				page.Games = append(page.Games, Game{
					MappingID:   m.ID,
					MappingName: m.Name,
					Title:       g.title,
					Variants:    export(variants, m.DestPath),
				})
			}
			page.Total++
		}
	}
	page.NextOffset = nextOffset(q.Offset, len(page.Games), page.Total)
	return page, nil
}

// Untracked returns destination files that no source accounts for.
func Untracked(mappings []config.Mapping, mapping string, limit, offset int) (UntrackedPage, error) {
	selected, err := selectMappings(mappings, mapping)
	if err != nil {
		return UntrackedPage{}, err
	}
	limit, err = pageLimit(limit, offset)
	if err != nil {
		return UntrackedPage{}, err
	}
	page := UntrackedPage{Files: []UntrackedFile{}, Warnings: []string{}}
	listings := folders.listAll(selected)
	for _, m := range selected {
		s := scan(m, listings)
		page.Warnings = append(page.Warnings, prefixed(m, s.warnings)...)
		for _, f := range s.untracked {
			if page.Total >= offset && len(page.Files) < limit {
				page.Files = append(page.Files, UntrackedFile{
					MappingID:   m.ID,
					MappingName: m.Name,
					DestFile:    statDest(m.DestPath, f),
				})
			}
			page.Total++
		}
	}
	page.NextOffset = nextOffset(offset, len(page.Files), page.Total)
	return page, nil
}

// variant is the scan-time form of Variant: destination files are names
// only, so files are stat'ed just for the page being returned.
type variant struct {
	parsed    games.Parsed
	files     []fsutil.SourceFile
	present   []string // destination files with an exact source name
	converted []string // destination files matched by allowed extension
	missing   []string
}

func (v *variant) status() string {
	switch {
	case len(v.present) == 0 && len(v.converted) == 0:
		return StatusNotSynced
	case len(v.missing) > 0:
		return StatusPartial
	default:
		return StatusSynced
	}
}

// resolve works out which source files are missing from the destination.
// A converted file stands in for all of them, unless this is a multi-file
// variant and the converted file is itself just a track or a sheet.
func (v *variant) resolve(inDest map[string]bool) {
	for _, d := range v.converted {
		_, part := games.SplitPart(d)
		if len(v.files) == 1 || (!part && !sheetExts[ext(d)]) {
			return
		}
	}
	for _, f := range v.files {
		if !inDest[f.Name] {
			v.missing = append(v.missing, f.Name)
		}
	}
}

func (v *variant) hasTag(tag string) bool {
	if v.parsed.HasTag(tag) {
		return true
	}
	for _, t := range v.parsed.Tags {
		if strings.EqualFold(t, tag) { // a whole group, e.g. "USA, Europe"
			return true
		}
	}
	return false
}

type game struct {
	title    string
	variants []*variant
}

func (g game) synced() bool {
	for _, v := range g.variants {
		if v.status() != StatusNotSynced {
			return true
		}
	}
	return false
}

// match returns the variants of g that satisfy q. "synced" keeps only
// variants at least partly in the destination; "not_synced" matches only
// games with nothing in the destination.
func (g game) match(q Query) []*variant {
	if q.Status == StatusNotSynced && g.synced() {
		return nil
	}
	search := strings.ToLower(q.Search)
	titleHit := strings.Contains(strings.ToLower(g.title), search)
	var out []*variant
	for _, v := range g.variants {
		if q.Status == StatusSynced && v.status() == StatusNotSynced {
			continue
		}
		if q.Status == StatusPartial && v.status() != StatusPartial {
			continue
		}
		if q.Tag != "" && !v.hasTag(q.Tag) {
			continue
		}
		if !titleHit && !anyContains(v.files, search) {
			continue
		}
		out = append(out, v)
	}
	return out
}

type scanResult struct {
	games     []game
	untracked []string
	destCount int
	warnings  []string
}

// scan takes a mapping's folder listings and matches source files to
// destination files. Unreadable and empty folders become warnings: an
// unmounted drive usually looks like an empty folder. A blocked mapping
// yields only a warning.
func scan(m config.Mapping, listings map[string]listing) scanResult {
	res := scanResult{warnings: []string{}}
	if m.Blocked != "" {
		res.warnings = append(res.warnings, "not read: "+m.Blocked)
		return res
	}

	dest := res.files("destination", m.DestPath, listings)
	res.destCount = len(dest)
	inDest := make(map[string]bool, len(dest))
	for _, f := range dest {
		inDest[f] = true
	}

	// A filename found in several sources belongs to the first one, as in
	// the editor.
	owner := map[string]string{}
	byKey := map[string][]string{}
	var names []string
	for _, dir := range orderedSources(m) {
		for _, f := range res.files("source", dir, listings) {
			if _, dup := owner[f]; dup {
				continue
			}
			owner[f] = dir
			names = append(names, f)
			key := games.VariantKey(f)
			byKey[key] = append(byKey[key], f)
		}
	}

	variantOf := make(map[string]*variant, len(names))
	for _, group := range games.GroupFiles(names, m.ManualGroups) {
		g := game{title: group.Prefix}
		for _, files := range splitVariants(group.Files) {
			v := &variant{parsed: games.ParseName(files[0])}
			for _, f := range files {
				v.files = append(v.files, fsutil.SourceFile{Name: f, Dir: owner[f]})
				variantOf[f] = v
			}
			g.variants = append(g.variants, v)
		}
		res.games = append(res.games, g)
	}

	// Credit each destination file to exactly one variant.
	for _, d := range dest {
		if v := variantOf[d]; v != nil {
			v.present = append(v.present, d)
			continue
		}
		candidates := byKey[games.VariantKey(d)]
		if len(candidates) == 0 || !fsutil.ExtAllowed(d, m.AllowedExtensions) {
			res.untracked = append(res.untracked, d)
			continue
		}
		v := variantOf[bestSource(d, candidates)]
		v.converted = append(v.converted, d)
	}
	for _, g := range res.games {
		for _, v := range g.variants {
			v.resolve(inDest)
		}
	}
	return res
}

// files returns a folder's files, leaving out hidden ones (.DS_Store,
// sync's own temp files) and noting anything suspicious as a warning.
func (r *scanResult) files(kind, dir string, listings map[string]listing) []string {
	files, err := listings[dir].files, listings[dir].err
	switch {
	case errors.Is(err, fs.ErrNotExist):
		r.warnings = append(r.warnings, kind+" folder does not exist: "+dir)
		return nil
	case err != nil:
		r.warnings = append(r.warnings, "cannot read "+kind+" folder: "+err.Error())
		return nil
	}
	out := make([]string, 0, len(files)) // listings are shared, so don't filter in place
	for _, f := range files {
		if !strings.HasPrefix(f, ".") {
			out = append(out, f)
		}
	}
	if len(out) == 0 {
		r.warnings = append(r.warnings, kind+" folder has no files, check that it is mounted: "+dir)
	}
	return out
}

// bestSource picks the source file a converted destination file came
// from: the one with the same name apart from extension and part markers
// if there is one, otherwise the first candidate, as in the editor.
func bestSource(dest string, candidates []string) string {
	want, _ := games.SplitPart(dest)
	for _, c := range candidates {
		if stem, _ := games.SplitPart(c); stem == want {
			return c
		}
	}
	return candidates[0]
}

// splitVariants divides one game's files into variants. Files sharing a
// name (ignoring extension and part markers) form a set when any of them
// is a numbered part or a sheet; otherwise each file is its own variant.
func splitVariants(files []string) [][]string {
	stems := make([]string, len(files))
	parts := make([]bool, len(files))
	isSet := map[string]bool{}
	for i, f := range files {
		stems[i], parts[i] = games.SplitPart(f)
		if parts[i] || sheetExts[ext(f)] {
			isSet[stems[i]] = true
		}
	}
	var out [][]string
	setIndex := map[string]int{}
	for i, f := range files {
		if !isSet[stems[i]] || (!parts[i] && containerExts[ext(f)]) {
			out = append(out, []string{f})
			continue
		}
		if at, ok := setIndex[stems[i]]; ok {
			out[at] = append(out[at], f)
			continue
		}
		setIndex[stems[i]] = len(out)
		out = append(out, []string{f})
	}
	return out
}

func ext(name string) string { return strings.ToLower(filepath.Ext(name)) }

// orderedSources returns the mapping's sources with the primary first.
func orderedSources(m config.Mapping) []string {
	out := make([]string, 0, len(m.SourcePaths))
	for _, p := range m.SourcePaths {
		if p == m.PrimarySource {
			out = append(out, p)
		}
	}
	for _, p := range m.SourcePaths {
		if p != m.PrimarySource {
			out = append(out, p)
		}
	}
	return out
}

// selectMappings resolves ref (an ID, or a case-insensitive name) to the
// mappings to query; an empty ref selects them all.
func selectMappings(all []config.Mapping, ref string) ([]config.Mapping, error) {
	if ref == "" {
		return all, nil
	}
	var byName []config.Mapping
	for _, m := range all {
		if m.ID == ref {
			return []config.Mapping{m}, nil
		}
		if strings.EqualFold(m.Name, ref) {
			byName = append(byName, m)
		}
	}
	switch len(byName) {
	case 0:
		return nil, fmt.Errorf("%w: %q", ErrNotFound, ref)
	case 1:
		return byName, nil
	default:
		return nil, fmt.Errorf("%d mappings are named %q; use the mapping ID", len(byName), ref)
	}
}

func nextOffset(offset, returned, total int) int {
	if returned > 0 && offset+returned < total {
		return offset + returned
	}
	return 0
}

func pageLimit(limit, offset int) (int, error) {
	if limit < 0 || offset < 0 {
		return 0, errors.New("limit and offset must not be negative")
	}
	if limit == 0 {
		return DefaultLimit, nil
	}
	return min(limit, MaxLimit), nil
}

func export(vs []*variant, destDir string) []Variant {
	out := make([]Variant, 0, len(vs))
	for _, v := range vs {
		dest := make([]DestFile, 0, len(v.present)+len(v.converted))
		for _, f := range v.present {
			dest = append(dest, statDest(destDir, f))
		}
		for _, f := range v.converted {
			d := statDest(destDir, f)
			d.Converted = true
			dest = append(dest, d)
		}
		out = append(out, Variant{
			Tags:         v.parsed.VariantTags(),
			Status:       v.status(),
			SourceFiles:  v.files,
			MissingFiles: append([]string{}, v.missing...),
			DestFiles:    dest,
		})
	}
	return out
}

// statDest fills in size and time, leaving them zero if the file vanished
// since the directory was listed.
func statDest(dir, name string) DestFile {
	f := DestFile{Name: name}
	if info, err := os.Stat(filepath.Join(dir, name)); err == nil {
		f.Size = info.Size()
		f.Modified = info.ModTime().UTC()
	}
	return f
}

func prefixed(m config.Mapping, warnings []string) []string {
	out := make([]string, len(warnings))
	for i, w := range warnings {
		out[i] = m.Name + ": " + w
	}
	return out
}

func anyContains(files []fsutil.SourceFile, lowered string) bool {
	for _, f := range files {
		if strings.Contains(strings.ToLower(f.Name), lowered) {
			return true
		}
	}
	return false
}
