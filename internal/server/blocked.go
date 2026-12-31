package server

import (
	"fmt"

	"github.com/slosh/go-rom-manager/internal/config"
	"github.com/slosh/go-rom-manager/internal/fsutil"
)

// blockedReason explains why a stored mapping may not be used, or returns
// "" if it may. Folders are checked when a mapping is saved, but the
// server can later be restarted with a different --source or --dest, and
// those options are the only limit on what a client can reach. A blocked
// mapping's folders must not be read or written; it can still be edited
// (which checks the new folders) or deleted.
func (s *Server) blockedReason(m config.Mapping) string {
	if _, err := fsutil.EnsureUnderRoot(m.DestPath, s.cfg.Dests); err != nil {
		return fmt.Sprintf("destination folder %q is outside the --dest folders this server was started with", m.DestPath)
	}
	for _, p := range m.SourcePaths {
		if _, err := fsutil.EnsureUnderRoot(p, s.cfg.Sources); err != nil {
			return fmt.Sprintf("source folder %q is outside the --source folders this server was started with", p)
		}
	}
	return ""
}

// mappings returns every stored mapping with Blocked filled in. Use it
// instead of store.All for anything that goes on to read the folders.
func (s *Server) mappings() []config.Mapping {
	all := s.store.All()
	for i := range all {
		all[i].Blocked = s.blockedReason(all[i])
	}
	return all
}

// listedMapping is a mapping as the list endpoint returns it.
type listedMapping struct {
	config.Mapping
	Blocked string `json:"blocked,omitempty"`
}
