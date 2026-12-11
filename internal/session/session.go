// Package session combines a flight folder and the facts admitted for it at W.
package session

import (
	"context"
	"errors"
	"slices"
)

// Reader returns the complete admitted facts for one session at a single W.
// The adapter owns selection, including indirectly related facts, and pagination.
type Reader interface {
	ReadSnapshot(ctx context.Context, sessionID string) (Snapshot, error)
}

// Fact carries the Anam type and its unchanged JSON payload, including timing bounds.
type Fact struct{ Type, Payload string }

// Snapshot is an immutable, session-scoped read. Its zero value means no read.
type Snapshot struct {
	sessionID string
	w         uint64
	facts     []Fact
}

// NewSnapshot fixes the reader's result at w, including an empty read at W=0.
func NewSnapshot(sessionID string, w uint64, facts []Fact) Snapshot {
	return Snapshot{sessionID, w, slices.Clone(facts)}
}

// Watermark reports whether a read was made, and at which W.
func (s Snapshot) Watermark() (uint64, bool) { return s.w, s.sessionID != "" }

// Facts returns a detached slice of admitted facts.
func (s Snapshot) Facts() []Fact { return slices.Clone(s.facts) }

// Folder holds a filesystem inventory and the optional ingest file.
type Folder struct {
	id       string
	evidence []Evidence
	metadata Metadata
}

// ID returns the session fact ID derived from the folder name.
func (f Folder) ID() string { return f.id }

// Evidence returns files in path order, including files without a manifest entry.
func (f Folder) Evidence() []Evidence { return slices.Clone(f.evidence) }

// Metadata returns a detached copy. Older folders may lack a session file.
func (f Folder) Metadata() (Metadata, bool) { return f.metadata.clone(), f.metadata.Version != 0 }

// Session joins local inputs and an optional snapshot.
type Session struct {
	folder   Folder
	snapshot Snapshot
}

// Folder returns the local inputs.
func (s Session) Folder() Folder { return s.folder }

// Snapshot returns the facts as the reader saw them.
func (s Session) Snapshot() Snapshot { return s.snapshot }

// Build joins its inputs without IO or mutation.
func Build(folder Folder, snapshot Snapshot) (Session, error) {
	if folder.id == "" || (snapshot.sessionID != "" && snapshot.sessionID != folder.id) {
		return Session{}, errors.New("missing folder or snapshot belongs to another session")
	}
	return Session{folder, snapshot}, nil
}

// Read joins a folder with a fresh read. Pass nil for local-only work.
func Read(ctx context.Context, folder Folder, reader Reader) (Session, error) {
	var s Snapshot
	if reader != nil {
		var err error
		s, err = reader.ReadSnapshot(ctx, folder.ID())
		if err != nil {
			return Session{}, err
		}
		if s.sessionID == "" {
			return Session{}, errors.New("reader returned no snapshot")
		}
	}
	return Build(folder, s)
}
