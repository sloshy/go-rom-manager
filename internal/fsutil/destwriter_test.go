package fsutil

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

// needsCaseInsensitive skips the test unless dir treats names that differ
// only by case as one file (the default on macOS and Windows).
func needsCaseInsensitive(t *testing.T, dir string) {
	t.Helper()
	probe := filepath.Join(dir, "probe")
	writeFile(t, probe, "")
	_, err := os.Lstat(filepath.Join(dir, "PROBE"))
	os.Remove(probe)
	if err != nil {
		t.Skip("filesystem is case-sensitive")
	}
}

// contents maps every entry in dir, temp leftovers included, to its text.
func contents(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		data, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		out[e.Name()] = string(data)
	}
	return out
}

func checkSync(t *testing.T, dst string, plan SyncPlan, extract bool, want map[string]string, wantRes SyncResult) {
	t.Helper()
	res, err := ExecuteSync(dst, plan, extract)
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(res.Deleted)
	if got := contents(t, dst); !reflect.DeepEqual(got, want) {
		t.Errorf("dest = %v, want %v", got, want)
	}
	if !reflect.DeepEqual(res, wantRes) {
		t.Errorf("result = %+v, want %+v", res, wantRes)
	}
}

func TestExecuteSync_SwitchingToNameDifferingByCase(t *testing.T) {
	a, b, dst := t.TempDir(), t.TempDir(), t.TempDir()
	needsCaseInsensitive(t, dst)
	writeFile(t, filepath.Join(a, "Game.zip"), "from a")
	writeFile(t, filepath.Join(b, "game.zip"), "from b")
	writeFile(t, filepath.Join(dst, "Game.zip"), "from a")

	plan, err := ComputeSync(intend(b, "game.zip"), []string{"Game.zip", "game.zip"}, dst, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkSync(t, dst, plan, false, map[string]string{"game.zip": "from b"},
		SyncResult{Copied: []string{"game.zip"}, Deleted: []string{"Game.zip"}})
}

func TestExecuteSync_KeepsUnmanagedFileDifferingByCase(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	needsCaseInsensitive(t, dst)
	writeFile(t, filepath.Join(src, "Other.zip"), "new")
	writeFile(t, filepath.Join(dst, "OTHER.zip"), "mine")

	checkSync(t, dst, SyncPlan{ToCopy: intend(src, "Other.zip")}, false,
		map[string]string{"OTHER.zip": "mine"}, SyncResult{Kept: []string{"Other.zip"}})
}

func TestExecuteSync_TwoNewFilesDifferingByCase(t *testing.T) {
	a, b, dst := t.TempDir(), t.TempDir(), t.TempDir()
	needsCaseInsensitive(t, dst)
	writeFile(t, filepath.Join(a, "Game.zip"), "from a")
	writeFile(t, filepath.Join(b, "game.zip"), "from b")

	plan := SyncPlan{ToCopy: append(intend(a, "Game.zip"), intend(b, "game.zip")...)}
	checkSync(t, dst, plan, false, map[string]string{"Game.zip": "from a"},
		SyncResult{Copied: []string{"Game.zip"}, Kept: []string{"game.zip"}})
}

func TestExecuteSync_ZipKeepsExistingFiles(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	makeZip(t, filepath.Join(src, "Game.zip"), map[string]string{
		"x/notes.txt": "theirs", "Game.bin": "BIN", "same.txt": "same",
	})
	writeFile(t, filepath.Join(dst, "notes.txt"), "mine")
	writeFile(t, filepath.Join(dst, "same.txt"), "same")

	want := map[string]string{"notes.txt": "mine", "Game.bin": "BIN", "same.txt": "same"}
	plan := SyncPlan{ToCopy: intend(src, "Game.zip")}
	res := SyncResult{Copied: []string{"Game.zip"}, Kept: []string{"notes.txt"}}
	checkSync(t, dst, plan, true, want, res)
	res.Copied = nil // extracting again changes nothing
	checkSync(t, dst, plan, true, want, res)
}

// Switching from a loose file to a zip that contains it: the extracted file
// takes the place of the one being deleted and must survive the deletion.
func TestExecuteSync_ZipReplacesFileBeingDeleted(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	makeZip(t, filepath.Join(src, "Game.zip"), map[string]string{"Game.bin": "zipped", "Old.bin": "same"})
	for name, text := range map[string]string{"Game.bin": "loose", "Old.bin": "same", "Gone.bin": "x"} {
		writeFile(t, filepath.Join(dst, name), text)
	}
	plan := SyncPlan{ToCopy: intend(src, "Game.zip"), ToDelete: []string{"Game.bin", "Old.bin", "Gone.bin"}}
	checkSync(t, dst, plan, true, map[string]string{"Game.bin": "zipped", "Old.bin": "same"},
		SyncResult{Copied: []string{"Game.zip"}, Deleted: []string{"Gone.bin"}})
}

func TestExecuteSync_ZipEntriesDifferingByCase(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	needsCaseInsensitive(t, dst)
	makeZip(t, filepath.Join(src, "Game.zip"), map[string]string{"q.bin": "1", "Q.bin": "2"})

	if _, err := ExecuteSync(dst, SyncPlan{ToCopy: intend(src, "Game.zip")}, true); err == nil {
		t.Error("expected an error")
	}
	if got := contents(t, dst); len(got) != 0 {
		t.Errorf("dest = %v, want it left empty", got)
	}
}

func TestExecuteSync_ZipKeepsSameSizedDifferentFile(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	makeZip(t, filepath.Join(src, "Game.zip"), map[string]string{"Game.bin": "new"})
	writeFile(t, filepath.Join(dst, "Game.bin"), "old")
	checkSync(t, dst, SyncPlan{ToCopy: intend(src, "Game.zip")}, true,
		map[string]string{"Game.bin": "old"}, SyncResult{Kept: []string{"Game.bin"}})
}

// The entry's name differs from the deleted file's by case only. On a
// case-sensitive filesystem they are unrelated; elsewhere the first zip
// replaces it. Either way the later zips must not overwrite the first.
func TestExecuteSync_ZipsSharingAnEntryName(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	for _, n := range []string{"A", "B", "C"} {
		makeZip(t, filepath.Join(src, n+".zip"), map[string]string{"game.bin": "from " + n})
	}
	writeFile(t, filepath.Join(dst, "Game.bin"), "old")
	plan := SyncPlan{ToCopy: intend(src, "A.zip", "B.zip", "C.zip"), ToDelete: []string{"Game.bin"}}
	checkSync(t, dst, plan, true, map[string]string{"game.bin": "from A"},
		SyncResult{Copied: []string{"A.zip"}, Deleted: []string{"Game.bin"}, Kept: []string{"game.bin"}})
}

func TestExecuteSync_KeepsUnmanagedFileBesideCaseVariantBeingDeleted(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(dst, "Game.bin"), "old")
	if _, err := os.Lstat(filepath.Join(dst, "game.bin")); err == nil {
		t.Skip("filesystem is not case-sensitive")
	}
	writeFile(t, filepath.Join(dst, "game.bin"), "mine")
	writeFile(t, filepath.Join(src, "game.bin"), "new")
	checkSync(t, dst, SyncPlan{ToCopy: intend(src, "game.bin"), ToDelete: []string{"Game.bin"}}, false,
		map[string]string{"game.bin": "mine"},
		SyncResult{Deleted: []string{"Game.bin"}, Kept: []string{"game.bin"}})
}

// A folder can't be replaced by a file, so it is kept like any other
// entry rather than failing the sync.
func TestExecuteSync_KeepsDirectoryWithSameName(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(src, "Game.zip"), "new")
	writeFile(t, filepath.Join(dst, "Game.zip", "inner"), "mine")
	res, err := ExecuteSync(dst, SyncPlan{ToCopy: intend(src, "Game.zip")}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res, SyncResult{Kept: []string{"Game.zip"}}) {
		t.Errorf("result = %+v", res)
	}
}

func TestExecuteSync_HardLinkToDeletedFileIsKept(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	needsCaseInsensitive(t, dst)
	writeFile(t, filepath.Join(src, "Other.zip"), "new")
	writeFile(t, filepath.Join(dst, "Old.zip"), "mine")
	if err := os.Link(filepath.Join(dst, "Old.zip"), filepath.Join(dst, "OTHER.zip")); err != nil {
		t.Skip(err)
	}
	checkSync(t, dst, SyncPlan{ToCopy: intend(src, "Other.zip"), ToDelete: []string{"Old.zip"}}, false,
		map[string]string{"OTHER.zip": "mine"},
		SyncResult{Deleted: []string{"Old.zip"}, Kept: []string{"Other.zip"}})
}

// Go folds the long s to s, but some filesystems (exFAT, HFS+) don't.
func TestDestWriter_SpellingPicksTheSameFile(t *testing.T) {
	dst := t.TempDir()
	writeFile(t, filepath.Join(dst, "Game s.zip"), "mine")
	writeFile(t, filepath.Join(dst, "Game \u017f.zip"), "old")
	if len(contents(t, dst)) != 2 {
		t.Skip("filesystem treats both names as one")
	}
	w, err := newDestWriter(dst, nil)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(filepath.Join(dst, "Game s.zip"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := w.spelling("Game S.zip", info); got != "Game s.zip" || err != nil {
		t.Errorf("spelling = %q, %v; want \"Game s.zip\"", got, err)
	}
}

func TestExecuteSync_SwitchingToNameDifferingByUnicodeForm(t *testing.T) {
	const composed, decomposed = "Caf\u00e9.zip", "Cafe\u0301.zip"
	src, dst := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(src, composed), "new")
	writeFile(t, filepath.Join(dst, decomposed), "old")
	if _, err := os.Lstat(filepath.Join(dst, composed)); err != nil {
		t.Skip("filesystem tells Unicode forms apart")
	}
	checkSync(t, dst, SyncPlan{ToCopy: intend(src, composed), ToDelete: []string{decomposed}}, false,
		map[string]string{composed: "new"},
		SyncResult{Copied: []string{composed}, Deleted: []string{decomposed}})
}

// Another program can take the name while a long copy is running.
func TestDestWriter_CommitRechecksName(t *testing.T) {
	dst := t.TempDir()
	w, err := newDestWriter(dst, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _, err := w.check("Game.zip"); !ok || err != nil {
		t.Fatalf("check = %v, %v; want the name to be free", ok, err)
	}
	writeFile(t, filepath.Join(dst, "Game.zip"), "mine")
	tmp := filepath.Join(dst, ".tmp")
	writeFile(t, tmp, "new")
	if ok, err := w.commit(tmp, "Game.zip"); ok || err != nil {
		t.Errorf("commit = %v, %v; want it refused", ok, err)
	}
	if got := contents(t, dst)["Game.zip"]; got != "mine" {
		t.Errorf("Game.zip = %q, want it untouched", got)
	}
}
