package library

import (
	"fmt"
	"sync"
	"time"

	"github.com/slosh/go-rom-manager/internal/config"
	"github.com/slosh/go-rom-manager/internal/fsutil"
)

// folders lists every folder the package reads. The timeout is long
// enough for a sleeping hard drive to spin up.
var folders = &lister{read: fsutil.ListFiles, timeout: 20 * time.Second}

type listing struct {
	files []string
	err   error
}

// lister reads folders with a deadline. A read from a dead network mount
// can block forever and cannot be cancelled, so a stuck read is left
// running and later calls join it instead of starting another; at most one
// goroutine is ever stuck per folder. The deadline counts from when the
// read began, so only the first query after a drive hangs has to wait.
//
// Joining means a query that overlaps a slow read can see the folder as it
// was when that read began. Only listings are covered: looking up the size
// of a returned file (statDest) can still block if the drive hangs between
// the two.
type lister struct {
	read    func(string) ([]string, error)
	timeout time.Duration

	mu      sync.Mutex
	pending map[string]*pendingRead
}

type pendingRead struct {
	started time.Time
	done    chan struct{} // closed once result is set
	result  listing
}

// listAll reads every folder the mappings use, all at once, so that stuck
// folders cost one timeout in total and don't hide the others.
func (l *lister) listAll(mappings []config.Mapping) map[string]listing {
	reads := map[string]*pendingRead{}
	for _, m := range mappings {
		if m.Blocked != "" {
			continue
		}
		for _, dir := range append([]string{m.DestPath}, m.SourcePaths...) {
			if reads[dir] == nil {
				reads[dir] = l.start(dir)
			}
		}
	}
	out := make(map[string]listing, len(reads))
	for dir, p := range reads {
		timer := time.NewTimer(time.Until(p.started.Add(l.timeout)))
		select {
		case <-p.done:
			out[dir] = p.result
		case <-timer.C:
			select { // both may be ready; prefer the result
			case <-p.done:
				out[dir] = p.result
			default:
				out[dir] = listing{err: fmt.Errorf(
					"%s: no response within %s, the drive may be offline or very slow", dir, l.timeout)}
			}
		}
		timer.Stop()
	}
	return out
}

// start begins reading dir, or joins a read that is already under way.
func (l *lister) start(dir string) *pendingRead {
	l.mu.Lock()
	defer l.mu.Unlock()
	if p := l.pending[dir]; p != nil {
		return p
	}
	if l.pending == nil {
		l.pending = map[string]*pendingRead{}
	}
	p := &pendingRead{started: time.Now(), done: make(chan struct{})}
	l.pending[dir] = p
	go func() {
		files, err := l.read(dir)
		p.result = listing{files, err}
		l.mu.Lock()
		delete(l.pending, dir)
		l.mu.Unlock()
		close(p.done)
	}()
	return p
}
