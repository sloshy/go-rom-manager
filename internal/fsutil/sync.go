package fsutil

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/slosh/go-rom-manager/internal/games"
)

// SourceFile pairs a filename (basename) with the absolute source
// directory it lives in. It carries per-file origin through sync so a
// destination fed by multiple source directories knows which directory
// to copy each file from.
type SourceFile struct {
	Name string `json:"name"`
	Dir  string `json:"dir"`
}

// SyncPlan captures the file-level diff between an intended destination
// state (the set of filenames that should exist in destDir) and what is
// currently on disk in destDir.
type SyncPlan struct {
	ToCopy   []SourceFile // files present in intended but missing from dest, tagged with their source dir
	ToDelete []string     // files present in dest but not in intended

	// Set by FindVersions.
	intended map[string]struct{} // names, lowercase
	selected []SourceFile        // intended zips
	gameOf   map[string]string   // zip name to game title
	versions map[SourceFile]zipVersions
}

// ComputeSync diffs an intended file set against the live destination
// directory and returns the operations needed to make them match.
//
// intended carries each wanted file's source directory so multi-source
// mappings copy from the right place; ToCopy entries inherit that dir.
// Filenames are expected to be unique across intended (the editor keeps
// the selection keyed by filename, so a name maps to exactly one dir);
// if a name appears more than once the first occurrence wins.
//
// sourceFiles is the union of every source directory's basenames — it is
// the "could this mapping have produced it?" oracle for deletion. A dest
// file is eligible for deletion only if it has a counterpart in
// sourceFiles. Files in dest with no source counterpart ("orange
// extras") are left in place; they are the only files the sync is
// forbidden from touching.
//
// allowedExts is an optional list of dest-side alt-format extensions
// (e.g. ".rvz", ".cso") — if a dest file's extension is in the list
// and its games.VariantKey matches a source file's VariantKey, the two
// are treated as the same file for both copy-skip and managed-deletion
// purposes. Variant-key matching (rather than plain stem matching)
// keeps multi-file games together: a `.zip` source and the `.cue`
// + `(Track N).bin` files extracted from it all share one variant key
// (the prefix + non-track tags), so the .bin files trace back to the
// .zip on the next sync. The exception is a dest file that is itself in
// intended: it satisfies only its own entry, so the missing tracks of a
// partly copied set are still copied. (It still stands in for a .zip,
// which may have been extracted into it.) Pass nil for the original strict-name behavior.
//
// All file names are basenames (no path separators); destDir is read via
// ListFiles.
func ComputeSync(intended []SourceFile, sourceFiles []string, destDir string, allowedExts []string) (SyncPlan, error) {
	dest, err := ListFiles(destDir)
	if err != nil {
		if !os.IsNotExist(err) {
			return SyncPlan{}, err
		}
		dest = nil
	}

	wantSet := make(map[string]struct{}, len(intended))
	for _, f := range intended {
		wantSet[f.Name] = struct{}{}
	}
	wantVariants := make(map[string]struct{}, len(intended))
	for _, f := range intended {
		wantVariants[games.VariantKey(f.Name)] = struct{}{}
	}
	haveSet := make(map[string]struct{}, len(dest))
	for _, f := range dest {
		haveSet[f] = struct{}{}
	}
	// A dest file that is itself intended represents only itself. Letting
	// it stand in for the rest of its variant would mean a lone .cue hides
	// that the tracks beside it were never copied. Zips are the exception
	// (haveAnyVariants): the files already there may have come from the
	// zip, so extracting it on every sync would achieve nothing.
	haveAltVariants := make(map[string]struct{}, len(dest))
	haveAnyVariants := make(map[string]struct{}, len(dest))
	for _, f := range dest {
		if !ExtAllowed(f, allowedExts) {
			continue
		}
		key := games.VariantKey(f)
		haveAnyVariants[key] = struct{}{}
		if _, want := wantSet[f]; !want {
			haveAltVariants[key] = struct{}{}
		}
	}
	sourceSet := make(map[string]struct{}, len(sourceFiles))
	for _, f := range sourceFiles {
		sourceSet[f] = struct{}{}
	}
	sourceVariants := make(map[string]struct{}, len(sourceFiles))
	for _, f := range sourceFiles {
		sourceVariants[games.VariantKey(f)] = struct{}{}
	}

	plan := SyncPlan{}
	copied := make(map[string]struct{}, len(intended))
	for _, f := range intended {
		if _, dup := copied[f.Name]; dup {
			continue
		}
		copied[f.Name] = struct{}{}
		if _, ok := haveSet[f.Name]; ok {
			continue
		}
		standIns := haveAltVariants
		if strings.EqualFold(filepath.Ext(f.Name), ".zip") {
			standIns = haveAnyVariants
		}
		if _, ok := standIns[games.VariantKey(f.Name)]; ok {
			continue
		}
		plan.ToCopy = append(plan.ToCopy, f)
	}
	for f := range haveSet {
		if _, want := wantSet[f]; want {
			continue
		}
		if ExtAllowed(f, allowedExts) {
			if _, want := wantVariants[games.VariantKey(f)]; want {
				continue
			}
		}
		managed := false
		if _, ok := sourceSet[f]; ok {
			managed = true
		} else if ExtAllowed(f, allowedExts) {
			if _, ok := sourceVariants[games.VariantKey(f)]; ok {
				managed = true
			}
		}
		if !managed {
			continue
		}
		plan.ToDelete = append(plan.ToDelete, f)
	}
	return plan, nil
}

// ExtAllowed reports whether the file's extension appears in the allowed
// list. The allowed list is expected to be normalized to lowercase with a
// leading dot (e.g. ".rvz"); the file's extension is lowercased before
// comparison so case differences on disk are tolerated.
func ExtAllowed(name string, allowed []string) bool {
	if len(allowed) == 0 {
		return false
	}
	ext := strings.ToLower(filepath.Ext(name))
	for _, a := range allowed {
		if a == ext {
			return true
		}
	}
	return false
}

// SyncResult lists what ExecuteSync did, by filename.
type SyncResult struct {
	Copied  []string // plan entries copied, or archives that had files extracted
	Deleted []string // files removed from the destination
	// Kept lists files that were not written because the destination
	// already had a file by that name which this sync wasn't deleting,
	// or had just written. Each name appears once.
	Kept     []string
	Replaced []string // extracted files that took the place of another version's
}

// ExecuteSync applies a SyncPlan: it copies each ToCopy file from its own
// source directory into destDir (atomically, via a temp file + rename)
// and removes each ToDelete file from destDir. Source directories are
// never modified.
//
// Only two kinds of file are ever replaced: those in ToDelete, and, if
// FindVersions was called, files that came from an unselected version of
// the same game (see versionFinder.superseded). If anything else already
// has the name of a file to be written, it is left alone and reported in
// SyncResult.Kept; see destWriter for how names are compared.
//
// When extractArchives is true, ToCopy entries with a .zip extension
// are extracted into destDir (preserving each entry's basename, with
// any subdirectory structure flattened) instead of copied verbatim —
// see extractZip. Non-zip entries are always copied as-is.
//
// Every name in the plan must be a plain file name (see EnsureFileName);
// otherwise nothing is copied or deleted.
//
// destDir is created if it does not exist.
func ExecuteSync(destDir string, plan SyncPlan, extractArchives bool) (SyncResult, error) {
	var res SyncResult
	for _, f := range plan.ToCopy {
		if err := EnsureFileName(f.Name); err != nil {
			return res, err
		}
	}
	for _, name := range plan.ToDelete {
		if err := EnsureFileName(name); err != nil {
			return res, err
		}
	}
	dest, err := newDestWriter(destDir, plan.ToDelete)
	if err != nil {
		return res, fmt.Errorf("open dest dir: %w", err)
	}
	reported := map[string]struct{}{}
	keep := func(name string) {
		if _, dup := reported[name]; !dup {
			reported[name] = struct{}{}
			res.Kept = append(res.Kept, name)
		}
	}
	finder := versionFinder{plan: plan, dest: dest, indexes: map[SourceFile]zipIndex{}}
	for _, f := range plan.ToCopy {
		src := filepath.Join(f.Dir, f.Name)
		if extractArchives && isZip(f.Name) {
			ex, err := extractZip(src, dest, func(old string) bool { return finder.superseded(f, old) })
			res.Replaced = append(res.Replaced, ex.replaced...)
			for _, name := range ex.kept {
				keep(name)
			}
			if err != nil {
				return res, fmt.Errorf("extract %s: %w", f.Name, err)
			}
			if len(ex.produced) > 0 {
				res.Copied = append(res.Copied, f.Name)
			}
			continue
		}
		copied, err := copyInto(src, dest, f.Name)
		if err != nil {
			return res, fmt.Errorf("copy %s: %w", f.Name, err)
		}
		if copied {
			res.Copied = append(res.Copied, f.Name)
		} else {
			keep(f.Name)
		}
	}
	for _, name := range plan.ToDelete {
		if _, ok := dest.written[name]; ok { // replaced, not gone
			continue
		}
		if _, ok := dest.deleting[name]; ok {
			if err := os.Remove(filepath.Join(destDir, name)); err != nil && !os.IsNotExist(err) {
				return res, fmt.Errorf("delete %s: %w", name, err)
			}
		}
		res.Deleted = append(res.Deleted, name)
	}
	return res, nil
}

// copyInto copies src into dest as name, via a temp file so that a failure
// never leaves a partial file. It returns false if dest kept its own file.
func copyInto(src string, dest *destWriter, name string) (bool, error) {
	if ok, _, err := dest.check(name); err != nil || !ok {
		return false, err
	}
	in, err := os.Open(src)
	if err != nil {
		return false, err
	}
	defer in.Close()

	tmp, err := os.CreateTemp(dest.dir, ".sync-*.tmp")
	if err != nil {
		return false, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		return false, err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	return dest.commit(tmpName, name)
}
