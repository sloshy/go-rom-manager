package library

import (
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/slosh/go-rom-manager/internal/config"
	"github.com/slosh/go-rom-manager/internal/fsutil"
)

// Runs on synctest's fake clock, so the real timeout costs no real time.
func TestHungFolderDoesNotBlockOtherMappings(t *testing.T) {
	full := dirWith(t, "Game.zip")
	mappings := []config.Mapping{
		{ID: "bad", Name: "Bad", SourcePaths: []string{"/hung"}, DestPath: full},
		{ID: "good", Name: "Good", SourcePaths: []string{full}, DestPath: full},
	}
	original := folders
	t.Cleanup(func() { folders = original })

	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var hungReads atomic.Int32
		folders = &lister{timeout: original.timeout, read: func(dir string) ([]string, error) {
			if dir == "/hung" {
				hungReads.Add(1)
				<-release
				return []string{"Game.zip"}, nil
			}
			return fsutil.ListFiles(dir)
		}}

		for i, wantWait := range []time.Duration{original.timeout, 0, 0} {
			start := time.Now()
			s := Summaries(mappings)
			if waited := time.Since(start); waited != wantWait {
				t.Errorf("query %d waited %s, want %s", i, waited, wantWait)
			}
			if len(s[0].Warnings) != 1 || !strings.Contains(s[0].Warnings[0], "/hung") {
				t.Errorf("hung mapping warnings = %v, want one naming the folder", s[0].Warnings)
			}
			if s[1].SyncedGames != 1 || len(s[1].Warnings) != 0 {
				t.Errorf("healthy mapping = %+v, want it unaffected", s[1])
			}
			time.Sleep(time.Hour)
		}
		if n := hungReads.Load(); n != 1 {
			t.Errorf("hung folder was read %d times, want 1 shared read", n)
		}

		close(release)
		synctest.Wait()
		if s := Summaries(mappings)[0]; s.SyncedGames != 1 || len(s.Warnings) != 0 {
			t.Errorf("after the folder responds: %+v, want it recovered", s)
		}
	})
}

func TestBlockedMappingFoldersAreNotRead(t *testing.T) {
	original := folders
	t.Cleanup(func() { folders = original })
	var reads atomic.Int32
	folders = &lister{timeout: original.timeout, read: func(string) ([]string, error) {
		reads.Add(1)
		return nil, nil
	}}
	mappings := []config.Mapping{{ID: "x", Name: "X", SourcePaths: []string{"/s"}, DestPath: "/d", Blocked: "off limits"}}

	Summaries(mappings)
	if _, err := Games(mappings, Query{Status: StatusAll}); err != nil {
		t.Fatal(err)
	}
	if _, err := Untracked(mappings, "", 0, 0); err != nil {
		t.Fatal(err)
	}
	if n := reads.Load(); n != 0 {
		t.Errorf("read %d folders of a blocked mapping", n)
	}
}
