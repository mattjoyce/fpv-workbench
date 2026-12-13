package propose

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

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
		if res.Job != align.VideoJob || res.Status != align.StatusOK || res.Clip == nil {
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
// (review 3.3 H5, pending Matt), so it is left out and listed as a difference.
func (r *Recording) fromContainer(p Probed, b *build) {
	c := p.Container
	r.DurationS = wire.Fixed(c.DurationS, 2)
	r.Container = c.Format
	r.DeviceTimestamp = c.CreationTime
	if r.DeviceTimestamp == "" && !p.ModTime.IsZero() {
		r.DeviceTimestamp = p.ModTime.In(b.zone).Format("2006-01-02T15:04:05")
	}
	r.Video = &RecVideo{Codec: c.Video.Codec, Width: wire.Int(int64(c.Video.Width)), Height: wire.Int(int64(c.Video.Height))}
	if c.Video.FPSDen > 0 {
		r.Video.FPS = wire.Fixed(float64(c.Video.FPSNum)/float64(c.Video.FPSDen), 2)
	}
	if c.Audio != nil {
		r.Audio = &RecAudio{Codec: c.Audio.Codec, SampleRateHz: wire.Exact(float64(c.Audio.SampleRate)), Channels: wire.Int(int64(c.Audio.Channels))}
	}
}

// retire sends, as unplaced, every placement of this session that Anam holds and
// this run does not place. The producer is the one writer of its identities and
// retracts nothing: a log a better aligner moved to another method, or one that no
// longer clears a bar, is answered with a reason code (review 3.3 H3, open
// question 6, Matt, 2026-12-13). Placements of another session are not touched: a
// session's placements are the ones at its anchor.
// livePlacement is the part of a placement Anam holds that identifies it. The
// numbers are left out: this side never reads one back.
type livePlacement struct {
	ID        string `json:"id"`
	SessionAt string `json:"session_at"`
	Method    string `json:"method"`
	Target    Ref    `json:"target"`
	Reference Ref    `json:"reference"`
}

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
		reason := ReasonEvidenceMissing
		switch st := b.state[old.Target.ID]; {
		case strings.HasPrefix(st, "placed:"):
			reason = ReasonMethodNA
		case st != "":
			reason = st
		}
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
