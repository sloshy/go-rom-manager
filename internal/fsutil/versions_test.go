package fsutil

import (
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"
)

const (
	usa    = "Game (USA).zip"
	europe = "Game (Europe).zip"
	japan  = "Other Title (Japan).zip"
)

// syncZips runs a whole sync of the zips in src, as the server does with
// archive extraction on. Every file in sources counts as available.
func syncZips(t *testing.T, sources []string, dst string, manual map[string]string, intended ...SourceFile) SyncResult {
	t.Helper()
	return syncZipsExt(t, sources, dst, manual, nil, intended...)
}

func syncZipsExt(t *testing.T, sources []string, dst string, manual map[string]string, exts []string, intended ...SourceFile) SyncResult {
	t.Helper()
	var names []string
	var available []SourceFile
	for _, dir := range sources {
		files, err := ListFiles(dir)
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, files...)
		available = append(available, intend(dir, files...)...)
	}
	plan, err := ComputeSync(intended, names, dst, exts)
	if err != nil {
		t.Fatal(err)
	}
	plan.FindVersions(intended, available, manual)
	res, err := ExecuteSync(dst, plan, true)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func wantFile(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Errorf("%s = %q (%v), want %q", filepath.Base(path), got, err, want)
	}
}

func versionFixture(t *testing.T) (src, dst, rom string) {
	t.Helper()
	src, dst = t.TempDir(), t.TempDir()
	// Same length, so only the checksum tells them apart.
	makeZip(t, filepath.Join(src, usa), map[string]string{"rom.bin": "usa-"})
	makeZip(t, filepath.Join(src, europe), map[string]string{"rom.bin": "euro"})
	makeZip(t, filepath.Join(src, japan), map[string]string{"rom.bin": "japa"})
	return src, dst, filepath.Join(dst, "rom.bin")
}

func TestVersions_SwitchingBackAndForth(t *testing.T) {
	src, dst, rom := versionFixture(t)
	for _, step := range []struct {
		zip, want string
		replaces  bool
	}{
		{usa, "usa-", false}, {europe, "euro", true}, {europe, "euro", false}, {usa, "usa-", true},
	} {
		if res := syncZips(t, []string{src}, dst, nil, intend(src, step.zip)...); len(res.Kept) != 0 {
			t.Errorf("%s: kept %v", step.zip, res.Kept)
		} else if (len(res.Replaced) == 1) != step.replaces {
			t.Errorf("%s: replaced %v", step.zip, res.Replaced)
		}
		wantFile(t, rom, step.want)
	}
	if got := contents(t, dst); len(got) != 1 {
		t.Errorf("dest = %v, want only rom.bin", got)
	}
}

func TestVersions_KeepsFilesFromElsewhere(t *testing.T) {
	for name, existing := range map[string]string{
		"patched":      "usa+",
		"another game": "japa",
	} {
		t.Run(name, func(t *testing.T) {
			src, dst, rom := versionFixture(t)
			writeFile(t, rom, existing)
			res := syncZips(t, []string{src}, dst, nil, intend(src, europe)...)
			if len(res.Kept) != 1 || len(res.Copied) != 0 {
				t.Errorf("result = %+v, want rom.bin kept", res)
			}
			wantFile(t, rom, existing)
		})
	}
}

func TestVersions_ManualGroupCountsAsSameGame(t *testing.T) {
	src, dst, rom := versionFixture(t)
	writeFile(t, rom, "japa")
	syncZips(t, []string{src}, dst, map[string]string{japan: "Game"}, intend(src, europe)...)
	wantFile(t, rom, "euro")
}

func TestVersions_BothSelectedKeepsTheFirst(t *testing.T) {
	src, dst, rom := versionFixture(t)
	writeFile(t, rom, "usa-")
	for range 2 {
		res := syncZips(t, []string{src}, dst, nil, intend(src, europe, usa)...)
		if len(res.Kept) != 1 {
			t.Errorf("result = %+v, want rom.bin kept", res)
		}
		wantFile(t, rom, "usa-")
	}
}

// If a selected version can't be read, the file might be its own.
func TestVersions_UnreadableSelectedVersion(t *testing.T) {
	src, dst, rom := versionFixture(t)
	const beta = "Game (Beta).zip"
	writeFile(t, filepath.Join(src, beta), "not a zip")
	writeFile(t, rom, "usa-")
	intended := intend(src, europe, beta)
	plan := SyncPlan{ToCopy: intended[:1]}
	plan.FindVersions(intended, intend(src, usa, europe, beta), nil)
	res, err := ExecuteSync(dst, plan, true)
	if err != nil || len(res.Kept) != 1 {
		t.Errorf("result = %+v, %v; want rom.bin kept", res, err)
	}
	wantFile(t, rom, "usa-")
}

func TestVersions_UnreadableUnselectedVersionIsIgnored(t *testing.T) {
	src, dst, rom := versionFixture(t)
	writeFile(t, filepath.Join(src, "Game (Beta).zip"), "not a zip")
	writeFile(t, rom, "usa-")
	syncZips(t, []string{src}, dst, nil, intend(src, europe)...)
	wantFile(t, rom, "euro")
}

// The same zip name in two sources is still two versions.
func TestVersions_SameZipNameInAnotherSource(t *testing.T) {
	a, dst, rom := versionFixture(t)
	b := t.TempDir()
	makeZip(t, filepath.Join(b, usa), map[string]string{"rom.bin": "bbbb"})
	writeFile(t, rom, "usa-")
	syncZips(t, []string{a, b}, dst, nil, intend(b, usa)...)
	wantFile(t, rom, "bbbb")
}

// A loose file the user selected stays, whatever its contents.
func TestVersions_SelectedLooseFileIsKept(t *testing.T) {
	src, dst, rom := versionFixture(t)
	writeFile(t, filepath.Join(src, "rom.bin"), "usa-")
	writeFile(t, rom, "usa-")
	res := syncZips(t, []string{src}, dst, nil, intend(src, europe, "rom.bin")...)
	if len(res.Kept) != 1 {
		t.Errorf("result = %+v, want rom.bin kept", res)
	}
	wantFile(t, rom, "usa-")
}

func TestVersions_NameDifferingByCase(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	needsCaseInsensitive(t, dst)
	makeZip(t, filepath.Join(src, usa), map[string]string{"ROM.BIN": "usa-"})
	makeZip(t, filepath.Join(src, europe), map[string]string{"rom.bin": "euro"})
	syncZips(t, []string{src}, dst, nil, intend(src, usa)...)
	syncZips(t, []string{src}, dst, nil, intend(src, europe)...)
	if got := contents(t, dst); len(got) != 1 || got["rom.bin"] != "euro" {
		t.Errorf("dest = %v, want only rom.bin from Europe", got)
	}
}

func TestVersions_CompanionsAreNotVersions(t *testing.T) {
	for _, c := range [][2]string{
		{"Game (USA) (Disc 1).zip", "Game (USA) (Disc 2).zip"},
		{"Game (Side A).zip", "Game (Side B).zip"},
		{"Game (USA).zip", "Game (USA) (Update).zip"},
	} {
		src, dst := t.TempDir(), t.TempDir()
		makeZip(t, filepath.Join(src, c[0]), map[string]string{"track01.bin": "1111"})
		makeZip(t, filepath.Join(src, c[1]), map[string]string{"track01.bin": "2222"})
		syncZips(t, []string{src}, dst, nil, intend(src, c[0])...)
		if res := syncZips(t, []string{src}, dst, nil, intend(src, c[1])...); len(res.Kept) != 1 {
			t.Errorf("%s after %s: %+v, want track01.bin kept", c[1], c[0], res)
		}
		wantFile(t, filepath.Join(dst, "track01.bin"), "1111")
	}
}

func TestVersions_SameDiscOfAnotherVersionIsReplaced(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	makeZip(t, filepath.Join(src, "Game (USA) (Disc 1).zip"), map[string]string{"track01.bin": "usa-"})
	makeZip(t, filepath.Join(src, "Game (Europe) (Disc 1).zip"), map[string]string{"track01.bin": "euro"})
	syncZips(t, []string{src}, dst, nil, intend(src, "Game (USA) (Disc 1).zip")...)
	syncZips(t, []string{src}, dst, nil, intend(src, "Game (Europe) (Disc 1).zip")...)
	wantFile(t, filepath.Join(dst, "track01.bin"), "euro")
}

// The unselected USA zip has the same file, but something selected needs it.
func TestVersions_KeepsFileSomethingSelectedNeeds(t *testing.T) {
	for _, needs := range []string{"Game (Alt).zip", "Another Game.zip"} {
		t.Run(needs, func(t *testing.T) {
			src, dst, rom := versionFixture(t)
			makeZip(t, filepath.Join(src, needs), map[string]string{"rom.bin": "usa-", "Another Game.bin": "x"})
			writeFile(t, rom, "usa-")
			writeFile(t, filepath.Join(dst, "Another Game.bin"), "x")
			res := syncZipsExt(t, []string{src}, dst, nil, []string{".bin"}, intend(src, europe, needs)...)
			if len(res.Kept) != 1 {
				t.Errorf("result = %+v, want rom.bin kept", res)
			}
			wantFile(t, rom, "usa-")
		})
	}
}

// USA is selected but gone from the source, so the match in Alt doesn't
// show that the file is unneeded.
func TestVersions_MissingSelectedVersion(t *testing.T) {
	src, dst, rom := versionFixture(t)
	makeZip(t, filepath.Join(src, "Game (Alt).zip"), map[string]string{"rom.bin": "usa-"})
	if err := os.Remove(filepath.Join(src, usa)); err != nil {
		t.Fatal(err)
	}
	writeFile(t, rom, "usa-")
	intended := intend(src, europe, usa)
	plan := SyncPlan{ToCopy: intended[:1]}
	plan.FindVersions(intended, intend(src, europe, japan, "Game (Alt).zip"), nil)
	if res, err := ExecuteSync(dst, plan, true); err != nil || len(res.Kept) != 1 {
		t.Errorf("result = %+v, %v; want rom.bin kept", res, err)
	}
	wantFile(t, rom, "usa-")
}

func TestVersions_SelectedLooseFileDifferingByCase(t *testing.T) {
	src, dst, _ := versionFixture(t)
	needsCaseInsensitive(t, dst)
	writeFile(t, filepath.Join(src, "ROM.BIN"), "usa-")
	writeFile(t, filepath.Join(dst, "ROM.BIN"), "usa-")
	res := syncZips(t, []string{src}, dst, nil, intend(src, europe, "ROM.BIN")...)
	if got := contents(t, dst); len(res.Kept) != 1 || got["ROM.BIN"] != "usa-" {
		t.Errorf("result = %+v, dest = %v; want ROM.BIN kept", res, got)
	}
}

// If the old zip can no longer produce the file, the extracted copy may be
// the last good one.
func TestVersions_KeepsFileIfItsZipIsDamaged(t *testing.T) {
	src, dst, rom := versionFixture(t)
	path := filepath.Join(src, usa)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[len("PK\x03\x04")+26+len("rom.bin")] ^= 0xff // first byte of the file's data
	writeFile(t, path, string(data))
	writeFile(t, rom, "usa-")
	if res := syncZips(t, []string{src}, dst, nil, intend(src, europe)...); len(res.Kept) != 1 {
		t.Errorf("result = %+v, want rom.bin kept", res)
	}
	wantFile(t, rom, "usa-")
}

func TestVersions_NestedFolderInZip(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	makeZip(t, filepath.Join(src, usa), map[string]string{"usa/rom.bin": "usa-"})
	makeZip(t, filepath.Join(src, europe), map[string]string{"eur/rom.bin": "euro"})
	syncZips(t, []string{src}, dst, nil, intend(src, usa)...)
	syncZips(t, []string{src}, dst, nil, intend(src, europe)...)
	wantFile(t, filepath.Join(dst, "rom.bin"), "euro")
}

func TestDestWriter_MatchesReadsOnlyWhenSizeFits(t *testing.T) {
	dst := t.TempDir()
	writeFile(t, filepath.Join(dst, "Game.bin"), "data")
	w, err := newDestWriter(dst, nil)
	if err != nil {
		t.Fatal(err)
	}
	if w.matches("Game.bin", 5, 0) || len(w.sums) != 0 {
		t.Error("a file of another size should be ruled out without reading it")
	}
	if !w.matches("Game.bin", 4, crc32.ChecksumIEEE([]byte("data"))) {
		t.Error("want a match")
	}
}

func TestCompanionTags(t *testing.T) {
	for name, want := range map[string]int{
		"Game (USA) (Rev 1).zip": 0, "Game (Beta) [b1].zip": 0, "Game (CD Version).zip": 0, "Game (Discovery).zip": 0,
		"Game (Disc 1).zip": 1, "Game (Disc1).zip": 1, "Game (CD2).zip": 1, "Game (Disk B).zip": 1,
		"Game [Disc 1].zip": 1, "Game (1 of 2).zip": 1, "Game (Disc Two).zip": 1, "Game (Vol. 2).zip": 1,
		"Game (Update 1.2).zip": 1, "Game (DLC Pack 1).zip": 1, "Game (Bonus Disc).zip": 1,
		"Game (USA) (Disc 1) (Side A).zip": 2,
	} {
		if got := companionTags(name); len(got) != want {
			t.Errorf("companionTags(%q) = %q, want %d", name, got, want)
		}
	}
}

// Both USA discs contain the same track01.bin. Switching disc 1 to Europe
// may replace it only if disc 2 isn't there to need it.
func TestVersions_CompanionSharingTheFile(t *testing.T) {
	const disc1, disc2, euro1 = "Game (USA) (Disc 1).zip", "Game (USA) (Disc 2).zip", "Game (Europe) (Disc 1).zip"
	for _, c := range []struct {
		synced []string
		want   string
	}{
		{[]string{disc1}, "euro"},
		{[]string{disc1, disc2}, "same"},
	} {
		src, dst := t.TempDir(), t.TempDir()
		makeZip(t, filepath.Join(src, disc1), map[string]string{"track01.bin": "same", "one.cue": "1"})
		makeZip(t, filepath.Join(src, disc2), map[string]string{"d/": "", "d/track01.bin": "same", "two.cue": "2"})
		makeZip(t, filepath.Join(src, euro1), map[string]string{"track01.bin": "euro"})
		syncZips(t, []string{src}, dst, nil, intend(src, c.synced...)...)
		syncZips(t, []string{src}, dst, nil, intend(src, euro1)...)
		wantFile(t, filepath.Join(dst, "track01.bin"), c.want)
	}
}
