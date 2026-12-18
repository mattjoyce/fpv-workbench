package anam

import (
	"context"
	"strings"
)

// FileFact is one live fact that names an evidence file by its bytes.
type FileFact struct {
	Type   string // the Anam type, such as activity.flight.betaflight
	ID     string // the payload's id, such as bblog:48f9da638566/1
	Path   string // relative to the data root, as the fact wrote it
	SHA256 string // lower-case hex
}

// Holdings is what Anam holds for one session's files, at one watermark.
type Holdings struct {
	W uint64
	// Session says whether a live activity.session fact carries the session id.
	Session bool
	// Files lists every live fact of a type that names a file: blackbox logs,
	// radio logs and recordings, of any session. A file's bytes are its
	// identity, so a caller matches by sha256 and needs no session link.
	Files []FileFact
	// Entries keeps proposal identities and hashes at the same W as Files.
	Entries []Entry
}

// filePayload is the part of a file fact the match reads. A blackbox or radio
// log names its file under "file", a recording at the top level.
type filePayload struct {
	ID     string `json:"id"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	File   *struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
	} `json:"file"`
}

// Holdings reads, at one watermark, whether Anam holds the session and every
// live evidence and proposal fact. Each read follows every page, so a
// list is whole or the call fails.
func (r *Reader) Holdings(ctx context.Context, sessionID string) (Holdings, error) {
	rd := &read{c: r.c}
	sessions, err := live[sessionPayload](ctx, rd, typeSession, window{})
	if err != nil {
		return Holdings{}, err
	}
	var h Holdings
	for _, it := range sessions {
		if it.p.ID == sessionID {
			h.Session = true
			break
		}
	}
	for _, typ := range []string{typeBlackbox, typeRadio, typeRecord, "analysis.placement", "media.video-quality", typeFlight, typeEvent} {
		facts, err := live[filePayload](ctx, rd, typ, window{})
		if err != nil {
			return Holdings{}, err
		}
		for _, it := range facts {
			h.Entries = append(h.Entries, it.e)
			if typ != typeBlackbox && typ != typeRadio && typ != typeRecord {
				continue
			}
			f := FileFact{Type: typ, ID: it.p.ID, Path: it.p.Path, SHA256: it.p.SHA256}
			if it.p.File != nil {
				f.Path, f.SHA256 = it.p.File.Path, it.p.File.SHA256
			}
			f.SHA256 = strings.ToLower(f.SHA256)
			h.Files = append(h.Files, f)
		}
	}
	h.W = rd.w
	return h, nil
}
