package fsutil

import (
	"errors"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// destWriter puts files into a destination directory without ever
// overwriting one that the current sync isn't deleting anyway. It asks the
// filesystem whether a name is taken instead of comparing strings, because
// many filesystems treat "Game.zip" and "game.zip" as one file.
type destWriter struct {
	dir      string
	listed   map[string]struct{} // names present when the sync began, as stored on disk
	deleting map[string]struct{} // names that may be replaced: those to be deleted, and any found to be superseded
	written  map[string]struct{} // names written by this sync
	sums     map[string]uint32   // CRC-32s already worked out by matches
	lower    map[string]struct{} // listed, lowercase; filled in by hasAll
}

// newDestWriter creates dir if needed. toDelete names the files in it that
// may be replaced.
func newDestWriter(dir string, toDelete []string) (*destWriter, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	names, err := ListFiles(dir)
	if err != nil {
		return nil, err
	}
	w := &destWriter{
		dir:      dir,
		listed:   make(map[string]struct{}, len(names)),
		deleting: make(map[string]struct{}, len(toDelete)),
		written:  make(map[string]struct{}),
		sums:     make(map[string]uint32),
	}
	for _, n := range names {
		w.listed[n] = struct{}{}
	}
	for _, n := range toDelete {
		w.deleting[n] = struct{}{}
	}
	return w, nil
}

// check reports whether name may be written. If that replaces a file this
// sync is deleting, replaces is that file's name on disk, which can differ
// from name in case or Unicode form.
func (w *destWriter) check(name string) (ok bool, replaces string, err error) {
	if _, found := w.written[name]; found {
		return false, "", nil
	}
	info, err := os.Lstat(filepath.Join(w.dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return true, "", nil
	}
	if err != nil {
		return false, "", err
	}
	if _, found := w.deleting[name]; found {
		return true, name, nil
	}
	if _, found := w.listed[name]; found {
		return false, "", nil
	}
	old, err := w.spelling(name, info)
	if err != nil {
		return false, "", err
	}
	if _, found := w.deleting[old]; found {
		return true, old, nil
	}
	return false, "", nil
}

// spelling returns the name under which the directory lists the existing
// file that name refers to, or "" if that can't be told for certain.
func (w *destWriter) spelling(name string, info os.FileInfo) (string, error) {
	entries, err := os.ReadDir(w.dir)
	if err != nil {
		return "", err
	}
	var folded, others []string
	for _, e := range entries {
		if e.Name() == name {
			return name, nil
		}
		if strings.EqualFold(e.Name(), name) {
			folded = append(folded, e.Name())
		} else {
			others = append(others, e.Name())
		}
	}
	// Names that differ only by case come first: they settle it without
	// checking every file, and a hard link elsewhere doesn't confuse it.
	// More than one match means any of them could be the one.
	for _, names := range [][]string{folded, others} {
		if same := w.sameFile(info, names); len(same) == 1 {
			return same[0], nil
		} else if len(same) > 1 {
			return "", nil
		}
	}
	// Some network drives report no usable file identity.
	if len(folded) == 1 {
		return folded[0], nil
	}
	return "", nil
}

// sameFile returns those of names that are the same file as info.
func (w *destWriter) sameFile(info os.FileInfo, names []string) []string {
	var same []string
	for _, n := range names {
		other, err := os.Lstat(filepath.Join(w.dir, n))
		if err == nil && os.SameFile(info, other) {
			same = append(same, n)
		}
	}
	return same
}

// existing returns the name on disk of the file that name refers to, or ""
// if this sync wrote it or it can't be identified.
func (w *destWriter) existing(name string) (string, error) {
	if _, found := w.written[name]; found {
		return "", nil
	}
	if _, found := w.listed[name]; found {
		return name, nil
	}
	info, err := os.Lstat(filepath.Join(w.dir, name))
	if err != nil {
		return "", err
	}
	old, err := w.spelling(name, info)
	if _, found := w.written[old]; found {
		return "", err
	}
	return old, err
}

// hasAll reports whether dir had a file for every entry, by name and
// ignoring case, when the sync began.
func (w *destWriter) hasAll(entries []zipEntry) bool {
	if w.lower == nil {
		w.lower = make(map[string]struct{}, len(w.listed))
		for n := range w.listed {
			w.lower[strings.ToLower(n)] = struct{}{}
		}
	}
	for _, e := range entries {
		if _, found := w.lower[e.name]; !found {
			return false
		}
	}
	return true
}

// matches reports whether name is a regular file with this size and CRC-32.
// It reads the file only if the size is right, and then only once.
func (w *destWriter) matches(name string, size uint64, crc uint32) bool {
	path := filepath.Join(w.dir, name)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || uint64(info.Size()) != size {
		return false
	}
	sum, known := w.sums[name]
	if !known {
		f, err := os.Open(path)
		if err != nil {
			return false
		}
		defer f.Close()
		h := crc32.NewIEEE()
		if _, err := io.Copy(h, f); err != nil {
			return false
		}
		sum = h.Sum32()
		w.sums[name] = sum
	}
	return sum == crc
}

// commit moves the finished file tmp, which must be on the same
// filesystem, into place as name. It returns false, leaving tmp where it
// is, if name is taken by a file that must be kept.
func (w *destWriter) commit(tmp, name string) (bool, error) {
	ok, replaces, err := w.check(name)
	if err != nil || !ok {
		return false, err
	}
	if replaces != "" && replaces != name {
		// Renaming over a differently spelled name keeps the old spelling,
		// so the old file has to go first.
		if err := os.Remove(filepath.Join(w.dir, replaces)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	if err := os.Rename(tmp, filepath.Join(w.dir, name)); err != nil {
		return false, err
	}
	delete(w.deleting, replaces)
	clear(w.sums) // the name may now hold a different file
	w.written[name] = struct{}{}
	return true, nil
}
