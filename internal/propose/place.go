package propose

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/wire"
)

// recordings proposes each clip that was placed, with the time of the placement
// that rests on the least uncertainty among those the bars let through. Its
// placements are reported and not written, since analysis.placement v1 has no
// field for a clip's clock rate, and a reader that took the offset at rate 1
// would be up to 245 ms out where a log meets the clip (review 3.3 P1, open
// question 4; Matt, 2026-12-13: until version 2 adds rate_ppm).
func (b *build) recordings(ctx context.Context) error {
	for _, res := range b.in.Align.Results {
		if res.Job != align.VideoJob {
			continue
		}
		if res.Status != align.StatusOK {
			b.fail("recording", res, res.Reason, res.RetryMayHelp)
			continue
		}
		if res.Clip == nil {
			continue
		}
		recID := "rec:" + idPrefix(res.SHA256)
		if res.Clip.Outcome != "placed" {
			b.state[recID] = res.Clip.Reason
			b.hold("recording", res.File, res.Clip.Reason, res.Clip.Detail)
			continue
		}
		best, ok := b.bestClipPlacement(res, recID)
		if !ok {
			b.state[recID] = ReasonBelowThreshold
			b.hold("recording", res.File, ReasonBelowThreshold, "no placement of the clip clears the bars, so it has no time to propose")
			continue
		}
		ev := b.evidence[res.File]
		probed, err := b.in.Probe.Probe(ctx, ev)
		if err != nil {
			b.hold("recording", res.File, "not-probed", err.Error())
			continue
		}
		refID := boxID(best.ReferenceSHA256, best.ReferenceLog)
		note := fmt.Sprintf("First frame of the clip placed on the radio clock by %s on %s, through that log's own placement. Placement %s.",
			best.Method, refID, identity(Placement{Target: Ref{Source, TypeRecording, recID}, Reference: Ref{Source, TypeBlackbox, refID}, Method: best.Method}))
		rec := Recording{ID: recID, Path: res.File, SHA256: res.SHA256, Bytes: wire.Int(ev.Size), At: stamp(best.StartMs, b.offset),
			Timing: b.timing(best.StartMs, best.ChainUncertaintyMs, note), Kind: "dvr", SessionID: "session:" + b.in.Session, Note: b.note(recID)}
		rec.fromContainer(probed, b)
		b.keepHeldTime(&rec, best, refID)
		b.state[recID] = "placed:" + best.Method
		b.ids[recID] = true
		if err := b.add(TypeRecording, recID, rec); err != nil {
			return err
		}
	}
	slices.SortStableFunc(b.rep.ClipPlacements, func(a, c ClipReport) int {
		return cmp.Or(strings.Compare(a.Recording, c.Recording), strings.Compare(a.Reference, c.Reference))
	})
	return nil
}

// keepHeldTime leaves the time Anam holds for the recording as it is when the new
// start falls inside the window the held one states and rests on the same log.
// The picture's fit comes out a few milliseconds apart on another machine, and a
// window is the author's own statement of how far that may be: a start inside it
// is the same time known again, and sending it as new would supersede a fact for
// nothing (review 3.3 S2).
func (b *build) keepHeldTime(rec *Recording, best align.ClipPlacement, refID string) {
	e, ok := b.live[TypeRecording+"\x00"+rec.ID]
	if !ok {
		return
	}
	var old struct {
		At     string `json:"at"`
		Timing Timing `json:"timing"`
	}
	if json.Unmarshal(e.Payload, &old) != nil || old.Timing.Basis != "synced" || !strings.Contains(old.Timing.Note, refID) {
		return
	}
	lo, err1 := time.Parse(time.RFC3339Nano, old.Timing.Earliest)
	hi, err2 := time.Parse(time.RFC3339Nano, old.Timing.Latest)
	// The start is read as the held times are, on the radio's clock with the
	// session's offset, so that both are the same kind of instant.
	start, err3 := time.Parse(time.RFC3339Nano, stamp(best.StartMs, b.offset))
	if err1 != nil || err2 != nil || err3 != nil || start.Before(lo) || start.After(hi) {
		return
	}
	rec.At, rec.Timing = old.At, old.Timing
	b.kept[rec.ID] = fmt.Sprintf("the new start, %s, lies inside the held window %s to %s on the same log, %s, so the held time stands",
		stamp(best.StartMs, b.offset), old.Timing.Earliest, old.Timing.Latest, refID)
}

// bestClipPlacement reports every placement of the clip and picks the one the
// recording's time rests on: the least chain uncertainty among those that pass,
// then the first by log.
func (b *build) bestClipPlacement(res align.Result, recID string) (align.ClipPlacement, bool) {
	var passing []align.ClipPlacement
	for _, cp := range res.ClipPlacements {
		reason, detail := judgeClip(cp)
		r := ClipReport{Recording: recID, Reference: boxID(cp.ReferenceSHA256, cp.ReferenceLog), Method: cp.Method, OffsetMs: cp.OffsetMs,
			UncertaintyMs: &cp.UncertaintyMs, ChainMs: cp.ChainUncertaintyMs, Correlation: cp.Correlation, ResidualPx: cp.ResidualPx, ClipRate: cp.ClipRate,
			Status: "not written: analysis.placement v1 has no clock rate field (until version 2, question 4)"}
		if reason != "" {
			r.Status = "held, " + reason + ": " + detail
		} else {
			passing = append(passing, cp)
		}
		b.rep.ClipPlacements = append(b.rep.ClipPlacements, r)
	}
	if len(passing) == 0 {
		return align.ClipPlacement{}, false
	}
	slices.SortStableFunc(passing, func(a, c align.ClipPlacement) int {
		return cmp.Or(cmp.Compare(*a.ChainUncertaintyMs, *c.ChainUncertaintyMs), strings.Compare(a.ReferenceFile, c.ReferenceFile), cmp.Compare(a.ReferenceLog, c.ReferenceLog))
	})
	return passing[0], true
}

// fromContainer fills the recording from what ffprobe said of it. The device the
// goggles are is not measured, and has no home until the session file has one
// (version 2 adds devices), so it is carried forward from the fact Anam holds. So
// is the device's own timestamp when the container has no creation_time, since
// the file's modification time is the copy's and not the picture's.
func (r *Recording) fromContainer(p Probed, b *build) {
	c := p.Container
	r.DurationS = wire.Fixed(c.DurationS, 2)
	r.Container = c.Format
	r.DeviceTimestamp = creationTime(c.CreationTime)
	r.Video = &RecVideo{Codec: c.Video.Codec, Width: wire.Int(int64(c.Video.Width)), Height: wire.Int(int64(c.Video.Height))}
	if c.Video.FPSDen > 0 {
		r.Video.FPS = wire.Fixed(float64(c.Video.FPSNum)/float64(c.Video.FPSDen), 2)
	}
	if c.Audio != nil {
		r.Audio = &RecAudio{Codec: c.Audio.Codec, SampleRateHz: wire.Exact(float64(c.Audio.SampleRate)), Channels: wire.Int(int64(c.Audio.Channels))}
	}
	if old, ok := b.live[TypeRecording+"\x00"+r.ID]; ok {
		var held struct {
			Device          string `json:"device"`
			DeviceTimestamp string `json:"device_timestamp"`
		}
		_ = json.Unmarshal(old.Payload, &held)
		if r.Device == "" && held.Device != "" {
			r.Device = held.Device
			b.carry(TypeRecording, "device", r.ID, "the goggles are not measured, and the session file has no devices until its version 2")
		}
		if r.DeviceTimestamp == "" && held.DeviceTimestamp != "" {
			r.DeviceTimestamp = held.DeviceTimestamp
			b.carry(TypeRecording, "device_timestamp", r.ID, "the container has no creation_time to measure it from")
		}
	}
}

// creationTime is the container's creation_time spelled one way, as UTC to the
// second, "2006-01-02T15:04:05Z". A time with no zone is read as UTC, which is how
// ffmpeg writes it. Empty when the container has none or it is not a time.
func creationTime(s string) string {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format("2006-01-02T15:04:05Z")
		}
	}
	return ""
}

// livePlacement is the part of a placement Anam holds that identifies it. The
// numbers are left out: this side never reads one back.
type livePlacement struct {
	ID        string `json:"id"`
	SessionAt string `json:"session_at"`
	Method    string `json:"method"`
	Target    Ref    `json:"target"`
	Reference Ref    `json:"reference"`
}

// retire sends, as unplaced, the placements of this session that Anam holds and
// this run judged and does not place. The producer is the one writer of its
// identities and retracts nothing: a log a better aligner moved to another
// method, or one that no longer clears a bar, is answered with a reason code
// (review 3.3 H3, open question 6, Matt, 2026-12-13).
//
// A placement is this session's when its target is a file of this session's
// folder, by the digest prefix in the id, or is gone from it, which the blackbox
// fact Anam holds for the target says by the path of its file: two sessions on one
// date share the anchor, and can share a radio log, so neither says whose
// placement it is. A placement is retired only when this run judged its target, or
// when the target is gone from the folder. A target whose file failed, or that
// this run did not judge, is left as it is and reported (review 3.3 B1).
func (b *build) retire() error {
	type held struct {
		id string
		p  Placement
	}
	var out []held
	for _, e := range b.facets.Entries {
		if e.Type != TypePlacement {
			continue
		}
		var old livePlacement
		if err := json.Unmarshal(e.Payload, &old); err != nil {
			return fmt.Errorf("%w: a live %s fact is not a payload this version reads: %w", ErrInvalid, TypePlacement, err)
		}
		if old.SessionAt != b.sessionAt || old.Target.Type != TypeBlackbox || b.placed[old.ID] {
			continue
		}
		reason, mine := b.retirement(old)
		if !mine {
			continue
		}
		if reason == "" {
			b.hold("placement", old.ID, ReasonNotJudged, "its target was not judged by this run, so the placement on Anam is left as it is")
			continue
		}
		b.retired[old.Target.ID] = reason
		out = append(out, held{old.ID, Placement{ID: old.ID, SessionAt: b.sessionAt, Target: old.Target, Reference: old.Reference,
			Method: old.Method, Status: StatusUnplaced, Reason: reason}})
	}
	slices.SortFunc(out, func(a, c held) int { return strings.Compare(a.id, c.id) })
	for _, h := range out {
		if err := b.add(TypePlacement, h.id, h.p); err != nil {
			return err
		}
	}
	return nil
}

// retirement says what this run does with a live placement of the anchor's date.
// mine is false for a placement of another session. For one that is this
// session's, an empty reason says it is left as it is.
func (b *build) retirement(old livePlacement) (reason string, mine bool) {
	if !b.folderSHA[idSHA(old.Target.ID)] {
		// The target is not in the folder. It is gone from this session's folder
		// only if the fact Anam holds for it says it lay there: a radio log can be
		// the same file in two sessions, so the reference says nothing of whose
		// placement this is.
		if !b.heldInThisFolder(old.Target.ID) {
			return "", false
		}
		return ReasonEvidenceMissing, true
	}
	st := b.state[old.Target.ID]
	switch {
	case st == "", st == ReasonNoPartner && b.radioFailed:
		return "", true
	case strings.HasPrefix(st, "placed:"):
		return ReasonMethodNA, true
	}
	return st, true
}

// heldInThisFolder says the blackbox fact Anam holds for the id names a file of
// this session's folder.
func (b *build) heldInThisFolder(id string) bool {
	e, ok := b.live[TypeBlackbox+"\x00"+id]
	if !ok {
		return false
	}
	var p struct {
		File struct {
			Path string `json:"path"`
		} `json:"file"`
	}
	return json.Unmarshal(e.Payload, &p) == nil && strings.HasPrefix(p.File.Path, "flights/"+b.in.Session+"/")
}

// staleSynced lists the evidence facts of this session that Anam holds with a
// synced time and that this run does not propose again, because their placement
// is held or retired: the time they carry rests on a placement that no longer
// stands, and nothing here supersedes it (review 3.3 S6).
func (b *build) staleSynced() {
	for _, e := range b.facets.Entries {
		if e.Type != TypeBlackbox && e.Type != TypeRecording {
			continue
		}
		var p struct {
			ID     string `json:"id"`
			Timing struct {
				Basis string `json:"basis"`
			} `json:"timing"`
		}
		if json.Unmarshal(e.Payload, &p) != nil || p.ID == "" || p.Timing.Basis != "synced" || b.ids[p.ID] {
			continue
		}
		if _, gone := b.retired[p.ID]; !b.folderSHA[idSHA(p.ID)] && !gone {
			continue
		}
		why := b.state[p.ID]
		switch {
		case b.retired[p.ID] != "":
			why = "its placement is retired as " + b.retired[p.ID]
		case b.failedSHA[idSHA(p.ID)]:
			why = ReasonFileFailed + ", so it was not measured again"
		case strings.HasPrefix(why, "placed:"):
			why = "not proposed again: " + why
		case why == "":
			why = "this run did not judge it"
		}
		b.rep.StaleSynced = append(b.rep.StaleSynced, Stale{Type: e.Type, ID: p.ID, Basis: p.Timing.Basis, Why: why})
	}
	slices.SortFunc(b.rep.StaleSynced, func(a, c Stale) int { return cmp.Or(strings.Compare(a.Type, c.Type), strings.Compare(a.ID, c.ID)) })
}
