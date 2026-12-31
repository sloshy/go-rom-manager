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
// whose extraction would overwrite it.) Pass nil for the original strict-name behavior.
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
	// (haveAnyVariants): they may be extracted, which would overwrite the
	// very files that already represent them.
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

// ExecuteSync applies a SyncPlan: it copies each ToCopy file from its own
// source directory into destDir (atomically, via a temp file + rename)
// and removes each ToDelete file from destDir. Source directories are
// never modified.
//
// When extractArchives is true, ToCopy entries with a .zip extension
// are extracted into destDir (preserving each entry's basename, with
// any subdirectory structure flattened) instead of copied verbatim —
// see ExtractZip. Non-zip entries are always copied as-is.
//
// Every name in the plan must be a plain file name (see EnsureFileName);
// otherwise nothing is copied or deleted.
//
// destDir is created if it does not exist.
func ExecuteSync(destDir string, plan SyncPlan, extractArchives bool) error {
	for _, f := range plan.ToCopy {
		if err := EnsureFileName(f.Name); err != nil {
			return err
		}
	}
	for _, name := range plan.ToDelete {
		if err := EnsureFileName(name); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return fmt.Errorf("create dest dir: %w", err)
	}
	for _, f := range plan.ToCopy {
		src := filepath.Join(f.Dir, f.Name)
		if extractArchives && strings.EqualFold(filepath.Ext(f.Name), ".zip") {
			if _, err := ExtractZip(src, destDir); err != nil {
				return fmt.Errorf("extract %s: %w", f.Name, err)
			}
			continue
		}
		dst := filepath.Join(destDir, f.Name)
		if err := copyAtomic(src, dst); err != nil {
			return fmt.Errorf("copy %s: %w", f.Name, err)
		}
	}
	for _, name := range plan.ToDelete {
		dst := filepath.Join(destDir, name)
		if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("delete %s: %w", name, err)
		}
	}
	return nil
}

func copyAtomic(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp, err := os.CreateTemp(filepath.Dir(dst), ".sync-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, dst)
}
