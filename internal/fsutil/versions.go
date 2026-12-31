package fsutil

import (
	"archive/zip"
	"io"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/slosh/go-rom-manager/internal/games"
)

// zipVersions are the unselected source zips of the game a zip belongs to.
type zipVersions struct {
	others     []SourceFile // versions it can take the place of
	companions []SourceFile // other discs and the like, which belong beside it
}

// companionTag matches tags that mark a zip as one piece of a game rather
// than a version of it, such as "Disc 1", "CD2", "1 of 2" or "Update 1.2".
// Zips that differ in these are not alternatives.
var companionTag = regexp.MustCompile(`(?i)^(?:` +
	`(?:disc|disk|cd|dvd|side|part|track|tape|volume|vol)[\s.]*(?:\d+|[a-z]|[ivx]+|one|two|three|four)\b.*` +
	`|\d+\s*of\s*\d+` +
	`|.*\bdis[ck]` +
	`|(?:update|dlc|add-?on|expansion|bonus)\b.*)$`)

var anyTag = regexp.MustCompile(`[(\[]([^()\[\]]+)[)\]]`)

func companionTags(name string) []string {
	var out []string
	for _, m := range anyTag.FindAllStringSubmatch(name, -1) {
		if tag := strings.TrimSpace(m[1]); companionTag.MatchString(tag) {
			out = append(out, strings.ToLower(tag))
		}
	}
	slices.Sort(out)
	return out
}

// FindVersions looks up the other source zips of each game being copied.
// ExecuteSync uses them to recognise files extracted from the version the
// user is switching away from, which often have the same names as the new
// version's.
//
// available is every file in the mapping's sources; intended and
// manualGroups are as sent by the editor. Only call this when archives are
// extracted.
func (p *SyncPlan) FindVersions(intended, available []SourceFile, manualGroups map[string]string) {
	p.intended = make(map[string]struct{}, len(intended))
	selected := make(map[SourceFile]struct{}, len(intended))
	byName := map[string][]SourceFile{}
	var names []string
	add := func(f SourceFile) {
		if byName[f.Name] == nil {
			names = append(names, f.Name)
		}
		byName[f.Name] = append(byName[f.Name], f)
	}
	for _, f := range intended {
		p.intended[strings.ToLower(f.Name)] = struct{}{}
		if _, dup := selected[f]; !dup && isZip(f.Name) {
			selected[f] = struct{}{}
			p.selected = append(p.selected, f)
			add(f)
		}
	}
	for _, f := range available {
		if _, dup := selected[f]; !dup && isZip(f.Name) {
			add(f)
		}
	}

	groupOf := make(map[string]games.Group, len(names))
	for _, g := range games.GroupFiles(names, manualGroups) {
		for _, name := range g.Files {
			groupOf[name] = g
		}
	}
	p.gameOf = make(map[string]string, len(names))
	for name, g := range groupOf {
		p.gameOf[name] = g.Prefix
	}

	p.versions = map[SourceFile]zipVersions{}
	for _, f := range p.ToCopy {
		if !isZip(f.Name) {
			continue
		}
		var v zipVersions
		tags := companionTags(f.Name)
		for _, name := range groupOf[f.Name].Files {
			alternative := slices.Equal(tags, companionTags(name))
			for _, other := range byName[name] {
				if _, ok := selected[other]; ok {
					continue
				}
				if alternative {
					v.others = append(v.others, other)
				} else {
					v.companions = append(v.companions, other)
				}
			}
		}
		p.versions[f] = v
	}
}

func isZip(name string) bool { return strings.EqualFold(filepath.Ext(name), ".zip") }

// zipEntry is what a zip's index says about one file in it.
type zipEntry struct {
	name string // lowercase basename
	size uint64
	crc  uint32
}

type zipIndex struct {
	entries []zipEntry
	err     error
}

// versionFinder decides whether a destination file is left over from
// another version of a game. It reads each zip's index at most once.
type versionFinder struct {
	plan    SyncPlan
	dest    *destWriter
	indexes map[SourceFile]zipIndex
}

func (v *versionFinder) index(f SourceFile) zipIndex {
	if idx, ok := v.indexes[f]; ok {
		return idx
	}
	var idx zipIndex
	zr, err := zip.OpenReader(filepath.Join(f.Dir, f.Name))
	if err != nil {
		idx.err = err
	} else {
		for _, zf := range zr.File {
			if !zf.FileInfo().IsDir() {
				idx.entries = append(idx.entries, entryOf(zf))
			}
		}
		zr.Close()
	}
	v.indexes[f] = idx
	return idx
}

func entryOf(zf *zip.File) zipEntry {
	return zipEntry{strings.ToLower(path.Base(zf.Name)), zf.UncompressedSize64, zf.CRC32}
}

// superseded reports whether old, a destination file whose name is taken
// by an entry of the zip src, may be replaced: it must be an exact copy of
// a file in another version's zip that nothing else needs, and that zip
// must still be able to produce it.
func (v *versionFinder) superseded(src SourceFile, old string) bool {
	name := strings.ToLower(old)
	if _, wanted := v.plan.intended[name]; wanted {
		return false
	}
	versions := v.plan.versions[src]

	// Compare sizes first, so that the file is only read if it may match.
	for _, f := range versions.others {
		for _, e := range v.index(f).entries {
			if e.name != name || !v.dest.matches(old, e.size, e.crc) {
				continue
			}
			return !v.needed(src, e, versions.companions) && canExtract(f, e)
		}
	}
	return false
}

// needed reports whether want also belongs to a selected zip, or to a
// companion of src that looks synced. A selected zip of the same game that
// can't be read counts, since it might.
func (v *versionFinder) needed(src SourceFile, want zipEntry, companions []SourceFile) bool {
	for _, f := range companions {
		// Without allowed extensions an extracted disc doesn't show as
		// selected in the editor, so go by whether its files are there.
		entries := v.index(f).entries
		if slices.Contains(entries, want) && v.dest.hasAll(entries) {
			return true
		}
	}
	for _, f := range v.plan.selected {
		if f == src {
			continue
		}
		idx := v.index(f)
		if idx.err != nil && v.plan.gameOf[f.Name] == v.plan.gameOf[src.Name] {
			return true
		}
		if slices.Contains(idx.entries, want) {
			return true
		}
	}
	return false
}

// canExtract reads the entry through, which also verifies its checksum.
func canExtract(f SourceFile, want zipEntry) bool {
	zr, err := zip.OpenReader(filepath.Join(f.Dir, f.Name))
	if err != nil {
		return false
	}
	defer zr.Close()
	for _, zf := range zr.File {
		if entryOf(zf) != want {
			continue
		}
		rc, err := zf.Open()
		if err != nil {
			return false
		}
		_, err = io.Copy(io.Discard, rc)
		rc.Close()
		return err == nil
	}
	return false
}
