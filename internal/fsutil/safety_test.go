package fsutil

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestEnsureFileName(t *testing.T) {
	good := []string{"Example Game 1 (USA).zip", ".hidden", "..Game.zip", "Game...zip", "Game [b1] & More!.bin"}
	bad := []string{"", ".", "..", "/", "/abs.zip", "../x.zip", "sub/x.zip", "sub/../x.zip", "./x.zip", "x.zip/", "x.zip/.."}
	onlyWindowsBad := []string{`..\x.zip`, `sub\x.zip`, `C:x.zip`, `C:\x.zip`, `x.zip:stream`, `NUL`}
	if runtime.GOOS == "windows" {
		bad = append(bad, onlyWindowsBad...)
	} else {
		good = append(good, onlyWindowsBad...)
	}
	for _, name := range good {
		if err := EnsureFileName(name); err != nil {
			t.Errorf("EnsureFileName(%q) = %v, want nil", name, err)
		}
	}
	for _, name := range bad {
		if EnsureFileName(name) == nil {
			t.Errorf("EnsureFileName(%q) = nil, want an error", name)
		}
	}
}

func TestExecuteSync_RefusesNamesThatEscape(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "in", "src")
	dst := filepath.Join(root, "out", "dest")
	writeFile(t, filepath.Join(src, "Game.zip"), "game")
	writeFile(t, filepath.Join(root, "in", "outside.txt"), "secret")
	writeFile(t, filepath.Join(root, "out", "outside.txt"), "original")
	writeFile(t, filepath.Join(dst, "Old.zip"), "old")

	for name, plan := range map[string]SyncPlan{
		"copy":   {ToCopy: intend(src, "Game.zip", "../outside.txt"), ToDelete: []string{"Old.zip"}},
		"delete": {ToCopy: intend(src, "Game.zip"), ToDelete: []string{"Old.zip", "../outside.txt"}},
	} {
		if _, err := ExecuteSync(dst, plan, false); err == nil {
			t.Errorf("%s: expected an error", name)
		}
		if got, _ := os.ReadFile(filepath.Join(root, "out", "outside.txt")); string(got) != "original" {
			t.Errorf("%s: file outside dest = %q, want it untouched", name, got)
		}
		if _, err := os.Stat(filepath.Join(dst, "Game.zip")); err == nil {
			t.Errorf("%s: copied a file despite refusing the plan", name)
		}
		if _, err := os.Stat(filepath.Join(dst, "Old.zip")); err != nil {
			t.Errorf("%s: deleted a file despite refusing the plan", name)
		}
	}
}
