package fsutil

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
)

type extractResult struct {
	produced []string // every file written
	replaced []string // those of them that took the place of a superseded file
	kept     []string // files not written, see extractZip
}

// extractZip extracts srcZip into dest, preserving each entry's
// original basename. Subdirectory structure inside the zip is flattened
// (every entry lands directly in dest), so two entries with the
// same basename in different subdirs produce a duplicate-name error.
//
// Atomicity is best-effort, not transactional: every entry is first
// written to a sibling temp directory, then renamed into dest. A
// failure during the write phase leaves no files in dest (the temp
// dir is wholly removed). A failure during the rename phase, however,
// can leave the entries already moved into dest in place — POSIX
// has no atomic multi-file move and rolling back successful renames
// would itself need to be atomic. In practice rename within the same
// filesystem rarely fails after MkdirTemp has succeeded; callers
// should treat a non-nil error from extractZip as "dest may be in
// a mixed state" and surface it to the user.
//
// An entry whose name is already taken in dest by a file that must be kept
// is not extracted. It is returned in kept, unless the two files are
// identical: a mapping without the right allowed extensions extracts the
// same zip on every sync, and that isn't worth reporting. superseded may
// allow such a file to be replaced after all; it is given its name on disk.
//
// The result lists basenames, sorted.
//
// Whether the produced files round-trip via the mapping's alt-extension
// rules depends entirely on the zip's inner naming — alt-ext matching
// uses games.VariantKey (prefix + non-track tags), so a zip's `.cue`
// plus its `(Track N).bin` files stay linked to the source zip even
// though their stems differ. Inner files whose names don't share a
// variant key with any source file appear as orange "no source
// counterpart" entries and must be managed manually.
func extractZip(srcZip string, dest *destWriter, superseded func(old string) bool) (res extractResult, err error) {
	zr, err := zip.OpenReader(srcZip)
	if err != nil {
		return res, fmt.Errorf("open zip: %w", err)
	}
	defer zr.Close()

	if len(zr.File) == 0 {
		return res, errors.New("zip contained no extractable files")
	}

	tmpDir, err := os.MkdirTemp(dest.dir, ".extract-*")
	if err != nil {
		return res, fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	var extracted []string
	replacing := map[string]bool{}
	planned := make(map[string]string, len(zr.File))
	for _, zf := range zr.File {
		if zf.FileInfo().IsDir() {
			continue
		}
		// Use the inner path's basename only — flatten subdirectories.
		// path.Base handles forward slashes (zip's standard separator),
		// which reduces "../escape.bin" to "escape.bin". EnsureFileName
		// refuses what is left, such as "..\\escape.bin" on Windows.
		inner := path.Base(zf.Name)
		if inner == "" || inner == "." || inner == "/" {
			continue
		}
		if err := EnsureFileName(inner); err != nil {
			return res, fmt.Errorf("zip entry %q: %w", zf.Name, err)
		}
		if existing, ok := planned[inner]; ok {
			return res, fmt.Errorf("zip contains multiple entries that would flatten to %q (e.g. %q and %q)", inner, existing, zf.Name)
		}
		planned[inner] = zf.Name

		ok, _, err := dest.check(inner)
		if err != nil {
			return res, err
		}
		if !ok {
			old, err := dest.existing(inner)
			if err != nil {
				return res, err
			}
			if dest.matches(inner, zf.UncompressedSize64, zf.CRC32) {
				continue
			}
			if old == "" || !superseded(old) {
				res.kept = append(res.kept, inner)
				continue
			}
			dest.deleting[old] = struct{}{}
			replacing[inner] = true
		}
		extracted = append(extracted, inner)

		dstPath := filepath.Join(tmpDir, inner)
		if err := writeZipEntry(zf, dstPath); err != nil {
			return res, fmt.Errorf("extract %s: %w", zf.Name, err)
		}
	}
	if len(planned) == 0 {
		return res, errors.New("zip contained no extractable files")
	}

	sort.Strings(extracted)
	for _, name := range extracted {
		placed, err := dest.commit(filepath.Join(tmpDir, name), name)
		if err != nil {
			return res, fmt.Errorf("move %s into place: %w", name, err)
		}
		if !placed {
			res.kept = append(res.kept, name)
			continue
		}
		res.produced = append(res.produced, name)
		if replacing[name] {
			res.replaced = append(res.replaced, name)
		}
	}
	sort.Strings(res.kept)
	return res, nil
}

func writeZipEntry(zf *zip.File, dstPath string) error {
	rc, err := zf.Open()
	if err != nil {
		return err
	}
	defer rc.Close()

	// O_EXCL catches two entries whose names the filesystem treats as one,
	// such as "a.bin" and "A.bin", before anything reaches the destination.
	out, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, rc); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
