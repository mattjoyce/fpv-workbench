package propose

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/wire"
)

// recordings proposes each clip that was placed, with the time of the placement
// that rests on the least uncertainty among those the bars let through, and then
// every placement of the clip that the bars let through, on a log that is placed
// in this run. The recording's time rests on the best of them and the placements
// are each a statement of their own: which one a consumer uses is its call.
//
// The placements are proposed only when the live analysis.placement is version 2,
// the one that has rate_ppm and the one this code knows. Under version 1 they are
// reported and not written, since a reader that took a clip's offset at rate 1
// would be up to 245 ms out where a log meets the clip (review 3.3 P1, open
// question 4; Matt, 2026-12-13). A later version is not guessed at.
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
		b.holdRefusedFits(res, recID)
		if res.Clip.Outcome != "placed" {
			b.state[recID] = res.Clip.Reason
			b.hold("recording", res.File, res.Clip.Reason, res.Clip.Detail)
			continue
		}
		best, counting, reason := b.bestClipPlacement(res, recID)
		switch reason {
		case "":
		case ReasonReferenceNotPlaced:
			b.state[recID] = reason
			b.hold("recording", res.File, reason, "every log that places the clip within the bars is held, retired, failed or not placed in this run, so the clip has no time that rests on a placed log")
			continue
		default:
			b.state[recID] = ReasonBelowThreshold
			b.hold("recording", res.File, ReasonBelowThreshold, "no placement of the clip clears the bars, so it has no time to propose")
			continue
		}
		ev := b.evidence[res.File]
		probed, err := b.in.Probe.Probe(ctx, ev)
		if err != nil {
			b.fail("recording", res, "ffprobe: "+err.Error(), true)
			b.settleClips(recID, func(*ClipReport) string { return "not proposed: the clip's container could not be read" })
			continue
		}
		refID := boxID(best.ReferenceSHA256, best.ReferenceLog)
		note := fmt.Sprintf("First frame of the clip placed on the radio clock by %s on %s, through that log's own placement. Placement %s.",
			best.Method, refID, identity(Placement{Target: Ref{Source, TypeRecording, recID}, Reference: Ref{Source, TypeBlackbox, refID}, Method: best.Method}))
		rec := Recording{ID: recID, Path: res.File, SHA256: res.SHA256, Bytes: wire.Int(ev.Size), At: stamp(best.StartMs, b.offset),
			Timing: b.timing(best.StartMs, best.ChainUncertaintyMs, note), Kind: "dvr", SessionID: "session:" + b.in.Session, Note: b.note(recID)}
		rec.fromContainer(probed, b)
		// The recording's time is the start of the placement its note names. When Anam
		// holds that placement and the new fit moves it, the time follows the new fit
		// and the held time is not kept, so the two cannot disagree by what the window
		// allows. A placement that stands, or one Anam does not hold yet, leaves the
		// held time its own rule.
		if _, held := b.live[TypePlacement+"\x00"+b.clipPlacement(recID, best).ID]; !held || b.kept[b.clipPlacement(recID, best).ID] != "" {
			b.keepHeldTime(&rec, best, refID)
		}
		b.state[recID] = "placed:" + best.Method
		b.ids[recID] = true
		if err := b.add(TypeRecording, recID, rec); err != nil {
			return err
		}
		if err := b.clipPlacements(recID, best, counting); err != nil {
			return err
		}
	}
	slices.SortStableFunc(b.rep.ClipPlacements, func(a, c ClipReport) int {
		return cmp.Or(strings.Compare(a.Recording, c.Recording), strings.Compare(a.Reference, c.Reference))
	})
	return nil
}

// heldReference is the log a recording on Anam says its time rests on, read from
// the note that this producer wrote, or empty for a time that was not placed by it.
var heldReference = regexp.MustCompile(` on (bblog:[0-9a-f]{12}/[0-9]+),`)

// heldRecording is what Anam holds of a recording's time: its `at`, its timing,
// and the log the timing names.
func (b *build) heldRecording(id string) (at string, t Timing, ref string, ok bool) {
	e, found := b.live[TypeRecording+"\x00"+id]
	if !found {
		return "", Timing{}, "", false
	}
	var old struct {
		At     string `json:"at"`
		Timing Timing `json:"timing"`
	}
	if json.Unmarshal(e.Payload, &old) != nil || old.Timing.Basis != "synced" {
		return "", Timing{}, "", false
	}
	if m := heldReference.FindStringSubmatch(old.Timing.Note); m != nil {
		ref = m[1]
	}
	return old.At, old.Timing, ref, true
}

// keepHeldTime leaves the time Anam holds for the recording as it is when the new
// placement is the same statement known again: it rests on exactly the same log,
// the new start lies inside the window the held one states, the held time lies
// inside the new window, and the new uncertainty is within the bar's margin of the
// held one, either way. The picture's fit comes out a few milliseconds apart on
// another machine, and a start inside the window, with about the same window, is
// not a different time. A window that is much tighter is better knowledge and one
// that is much wider is worse, and either is sent (review 3.3 S2).
func (b *build) keepHeldTime(rec *Recording, best align.ClipPlacement, refID string) {
	at, held, heldRef, ok := b.heldRecording(rec.ID)
	if !ok || heldRef != refID || best.ChainUncertaintyMs == nil {
		return
	}
	lo, err1 := time.Parse(time.RFC3339Nano, held.Earliest)
	hi, err2 := time.Parse(time.RFC3339Nano, held.Latest)
	heldAt, err3 := time.Parse(time.RFC3339Nano, at)
	// The start is read as the held times are, on the radio's clock with the
	// session's offset, so that both are the same kind of instant.
	start, err4 := time.Parse(time.RFC3339Nano, stamp(best.StartMs, b.offset))
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
		return
	}
	unc, heldUnc := time.Duration(*best.ChainUncertaintyMs)*time.Millisecond, hi.Sub(lo)/2
	margin := Bars[best.Method].HeldMargin
	if start.Before(lo) || start.After(hi) || heldAt.Before(start.Add(-unc)) || heldAt.After(start.Add(unc)) ||
		heldUnc <= 0 || math.Abs(float64(unc-heldUnc)) > margin*float64(heldUnc) {
		return
	}
	rec.At, rec.Timing = at, held
	b.kept[rec.ID] = fmt.Sprintf("the new start, %s, lies inside the held window %s to %s on the same log, %s, and the held time inside the new one, so the held time stands",
		stamp(best.StartMs, b.offset), held.Earliest, held.Latest, refID)
}

// holdRefusedFits reports the fits of a clip that cleared align's bars and were
// refused because they start the clip somewhere else, and gives the reason to a
// placement Anam holds for one, which is then retired with it.
func (b *build) holdRefusedFits(res align.Result, recID string) {
	for _, f := range res.Clip.Fits {
		if f.Refused != "" && f.SHA256 != "" {
			b.hold("placement", fmt.Sprintf("%s on %s log %d", res.File, f.File, f.Log), f.Refused, f.Reason)
			pair := align.ClipPlacement{ReferenceSHA256: f.SHA256, ReferenceLog: f.Log, Method: align.MethodGyroMotion}
			b.pairState[b.clipPlacement(recID, pair).ID] = f.Refused
		}
	}
}

// bestClipPlacement reports every placement of the clip and picks the one the
// recording's time rests on. A placement counts when it clears the bars and its
// log is placed in this run, so that a recording never claims a synced time
// through a log whose placement is held or retired. Among those, the log the held
// time rests on if it still counts, then the least chain uncertainty, then the
// first by log. It returns the one picked and all that count, each with the fit
// values of the placement Anam holds where that stands (keepHeldPlacement), so
// that the recording's time rests on the numbers that are sent. The reason is
// empty when one is picked, ReasonReferenceNotPlaced when the bars let some
// through and every one's log is not placed, and ReasonBelowThreshold when none
// clears the bars. A pair that is held says why in pairState, which retirement
// reads. What becomes of each placement that counts is told by clipPlacements,
// once the recording is made.
func (b *build) bestClipPlacement(res align.Result, recID string) (best align.ClipPlacement, counting []align.ClipPlacement, reason string) {
	blocked := false
	_, _, heldRef, _ := b.heldRecording(recID)
	for _, cp := range res.ClipPlacements {
		refID := boxID(cp.ReferenceSHA256, cp.ReferenceLog)
		why, detail := judgeClip(cp)
		if why == "" && !strings.HasPrefix(b.state[refID], "placed:") {
			blocked = true
			why, detail = ReasonReferenceNotPlaced, "the log it is placed on is not placed in this run (it may be held, retired or failed)"
			if st := b.state[refID]; st != "" {
				detail += " (" + st + ")"
			}
		}
		r := ClipReport{Recording: recID, Reference: refID, Method: cp.Method, OffsetMs: cp.OffsetMs,
			UncertaintyMs: &cp.UncertaintyMs, ChainMs: cp.ChainUncertaintyMs, Correlation: cp.Correlation, ResidualPx: cp.ResidualPx, ClipRate: cp.ClipRate}
		if why != "" {
			r.Status = "held, " + why + ": " + detail
			b.pairState[b.clipPlacement(recID, cp).ID] = why
		} else {
			counting = append(counting, b.keepHeldPlacement(recID, cp))
		}
		b.rep.ClipPlacements = append(b.rep.ClipPlacements, r)
	}
	if len(counting) == 0 {
		if blocked {
			return align.ClipPlacement{}, nil, ReasonReferenceNotPlaced
		}
		return align.ClipPlacement{}, nil, ReasonBelowThreshold
	}
	slices.SortStableFunc(counting, func(a, c align.ClipPlacement) int {
		joined := 0 // a fit that joined another does not give the recording its time while another counts
		if a.Joined != c.Joined {
			joined = -1
			if a.Joined {
				joined = 1
			}
		}
		return cmp.Or(joined, cmp.Compare(*a.ChainUncertaintyMs, *c.ChainUncertaintyMs), strings.Compare(a.ReferenceFile, c.ReferenceFile), cmp.Compare(a.ReferenceLog, c.ReferenceLog))
	})
	// The log the held time rests on is kept while its uncertainty is within the
	// margin of the best one's, so that a placement is not given up for a gain that
	// is no more than the fit's own noise.
	best = counting[0]
	for _, cp := range counting[1:] {
		if cp.Joined == best.Joined && boxID(cp.ReferenceSHA256, cp.ReferenceLog) == heldRef &&
			float64(*cp.ChainUncertaintyMs) <= float64(*best.ChainUncertaintyMs)*(1+Bars[cp.Method].PreferMargin) {
			best = cp
			break
		}
	}
	return best, counting, ""
}

// clipVersionKnown says the live analysis.placement is the version a clip
// placement is written under. Version 1 has no field for the rate, and a later
// version is a shape this code has not been written for.
func (b *build) clipVersionKnown() bool { return b.defs[TypePlacement].Version == ClipPlacementVersion }

// ratePPM is a clip's clock rate in parts per million above one: how many
// seconds of the log pass for each second of the clip's clock, less one, times a
// million. 1.001 is 1000.
func ratePPM(clipRate float64) int64 { return int64(math.Round((clipRate - 1) * 1e6)) }

// rateMeasured says the clip's clock rate rests on the data, and not on the
// container's word: a rate that was assumed is left out of the placement, as the
// definition says, and the clocks are then taken to run alike (the uncertainty
// already carries the difference to an NTSC clock).
func rateMeasured(cp align.ClipPlacement) bool { return cp.ClipRateBasis != align.BasisAssumed }

// clipPlacement is the analysis.placement payload of a clip on a log, version 2's
// shape: the offset at the clip's start, its local uncertainty, the correlation
// and the picture's residual, and the clock rate that the offset needs.
func (b *build) clipPlacement(recID string, cp align.ClipPlacement) Placement {
	p := Placement{
		SessionAt: b.sessionAt, Method: cp.Method, Status: StatusPlaced,
		Target:    Ref{Source, TypeRecording, recID},
		Reference: Ref{Source, TypeBlackbox, boxID(cp.ReferenceSHA256, cp.ReferenceLog)},
		OffsetMs:  wire.Int(cp.OffsetMs), UncertaintyMs: wire.Int(cp.UncertaintyMs),
		Correlation: wire.Fixed(cp.Correlation, 3), ResidualPx: wire.Fixed(cp.ResidualPx, 3),
	}
	if rateMeasured(cp) {
		p.RatePPM = wire.Int(ratePPM(cp.ClipRate))
	}
	p.ID = identity(p)
	return p
}

// keepHeldPlacement gives the placement Anam holds for the same pair back as the
// fit, when the new fit is the same statement known again, so that a run on
// another machine, whose fit comes out a little apart, is a no-op and not a
// supersession. It stands when the offset is within the held uncertainty, the new
// uncertainty is within the margin of the held one either way (a much tighter
// window is better knowledge and is sent), the correlation and the picture
// residual are within the tolerances of the bar, and the rate is the same, present
// or absent. The start and the chain's uncertainty are derived again from the
// held offset and uncertainty, so the recording's time rests on the numbers that
// are sent. Otherwise the fit is returned as it is.
func (b *build) keepHeldPlacement(recID string, cp align.ClipPlacement) align.ClipPlacement {
	if !b.clipVersionKnown() {
		return cp
	}
	id := b.clipPlacement(recID, cp).ID
	e, ok := b.live[TypePlacement+"\x00"+id]
	if !ok {
		return cp
	}
	var held struct {
		Status        string   `json:"status"`
		OffsetMs      *int64   `json:"offset_ms"`
		UncertaintyMs *int64   `json:"uncertainty_ms"`
		Correlation   *float64 `json:"correlation"`
		ResidualPx    *float64 `json:"residual_px"`
		RatePPM       *int64   `json:"rate_ppm"`
	}
	if json.Unmarshal(e.Payload, &held) != nil || held.Status != StatusPlaced || held.OffsetMs == nil || held.UncertaintyMs == nil ||
		held.Correlation == nil || held.ResidualPx == nil || *held.UncertaintyMs <= 0 {
		return cp
	}
	bar := Bars[cp.Method]
	sameRate := (held.RatePPM != nil) == rateMeasured(cp) && (held.RatePPM == nil || *held.RatePPM == ratePPM(cp.ClipRate))
	heldUnc := float64(*held.UncertaintyMs)
	if !sameRate || math.Abs(float64(cp.OffsetMs-*held.OffsetMs)) > heldUnc ||
		math.Abs(float64(cp.UncertaintyMs)-heldUnc) > bar.HeldMargin*heldUnc ||
		math.Abs(cp.Correlation-*held.Correlation) > bar.HeldCorrelation || math.Abs(cp.ResidualPx-*held.ResidualPx) > bar.HeldResidualPx {
		return cp
	}
	// The start is the log's start plus the offset, and the chain's uncertainty the
	// log's plus the placement's, so each moves by the difference the held values make.
	kept := cp
	kept.OffsetMs, kept.UncertaintyMs, kept.Correlation, kept.ResidualPx = *held.OffsetMs, *held.UncertaintyMs, *held.Correlation, *held.ResidualPx
	kept.StartMs = cp.StartMs + (kept.OffsetMs - cp.OffsetMs)
	if cp.ChainUncertaintyMs != nil {
		chain := *cp.ChainUncertaintyMs + (kept.UncertaintyMs - cp.UncertaintyMs)
		kept.ChainUncertaintyMs = &chain
	}
	b.kept[id] = fmt.Sprintf("the new fit, an offset of %d ms, uncertainty %d ms, correlation %.3f and residual %.3f px, agrees with the held placement (%d ms, %d ms, %.3f, %.3f px) within its uncertainty and the tolerances of the bar, so the held placement stands",
		cp.OffsetMs, cp.UncertaintyMs, cp.Correlation, cp.ResidualPx, *held.OffsetMs, *held.UncertaintyMs, *held.Correlation, *held.ResidualPx)
	return kept
}

// settleClips gives each placement of the clip that has no status yet the one that
// say returns.
func (b *build) settleClips(recID string, say func(*ClipReport) string) {
	for i := range b.rep.ClipPlacements {
		r := &b.rep.ClipPlacements[i]
		if r.Recording == recID && r.Status == "" {
			r.Status = say(r)
		}
	}
}

// clipPlacements proposes the placements of a clip that count, in the order of
// their ids, once its recording is made, and says what became of each. They are
// proposed only when the live definition is a version that has a field for the
// clock rate, and the report never says "proposed" for one that was not.
func (b *build) clipPlacements(recID string, best align.ClipPlacement, counting []align.ClipPlacement) error {
	v := b.defs[TypePlacement].Version
	if !b.clipVersionKnown() {
		b.settleClips(recID, func(*ClipReport) string {
			if v < ClipPlacementVersion {
				return fmt.Sprintf("not written: the live analysis.placement is version %d and a clip's clock rate needs version %d", v, ClipPlacementVersion)
			}
			return fmt.Sprintf("not written: the live analysis.placement is version %d, which this producer does not know (it knows 1 and %d)", v, ClipPlacementVersion)
		})
		return nil
	}
	var out []Placement
	for _, cp := range counting {
		out = append(out, b.clipPlacement(recID, cp))
	}
	slices.SortFunc(out, func(a, c Placement) int { return strings.Compare(a.ID, c.ID) })
	for _, p := range out {
		b.placed[p.ID] = true
		if err := b.add(TypePlacement, p.ID, p); err != nil {
			return err
		}
	}
	bestID := b.clipPlacement(recID, best).ID
	b.settleClips(recID, func(r *ClipReport) string {
		id := identity(Placement{Target: Ref{Source, TypeRecording, recID}, Reference: Ref{Source, TypeBlackbox, r.Reference}, Method: r.Method})
		s := "proposed"
		if id == bestID {
			s += ", and the recording's time rests on it"
		}
		if _, ok := b.kept[id]; ok {
			s += ", as Anam holds it"
		}
		return s
	})
	return nil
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
// or recording fact Anam holds for the target says by the path of its file: two sessions on one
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
		if old.SessionAt != b.sessionAt || old.Target.Type != TypeBlackbox && old.Target.Type != TypeRecording || b.placed[old.ID] {
			continue
		}
		reason, mine := b.retirement(old)
		if !mine {
			continue
		}
		// With a definition this producer does not know, no clip placement is
		// proposed (clipPlacements), so "not proposed" says nothing about one Anam
		// holds. Leave it as it is.
		if old.Target.Type == TypeRecording && !b.clipVersionKnown() {
			b.hold("placement", old.ID, ReasonNotJudged, "the live analysis.placement is a version this producer does not write clip placements for, so the placement on Anam is left as it is")
			continue
		}
		if reason == "" {
			b.hold("placement", old.ID, ReasonNotJudged, "its target was not judged by this run, so the placement on Anam is left as it is")
			continue
		}
		out = append(out, held{old.ID, Placement{ID: old.ID, SessionAt: b.sessionAt, Target: old.Target, Reference: old.Reference,
			Method: old.Method, Status: StatusUnplaced, Reason: reason}})
	}
	slices.SortFunc(out, func(a, c held) int { return strings.Compare(a.id, c.id) })
	for _, h := range out {
		// The target's synced time may rest on a placement that is retired, which
		// stale_synced lists unless the run proposes the target again. A clip can have
		// several placements retired, and the first by id gives the reason.
		if _, ok := b.retired[h.p.Target.ID]; !ok {
			b.retired[h.p.Target.ID] = h.p.Reason
		}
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
		if !b.heldInThisFolder(old.Target.Type, old.Target.ID) {
			return "", false
		}
		return ReasonEvidenceMissing, true
	}
	// A clip's pair that this run judged and held has its own reason.
	if reason, ok := b.pairState[old.ID]; ok {
		return reason, true
	}
	st := b.state[old.Target.ID]
	switch {
	case st == "", st == ReasonNoPartner && b.radioFailed:
		return "", true
	case strings.HasPrefix(st, "placed:") && old.Target.Type == TypeRecording:
		// The clip is placed, but align no longer gives it this log by this method.
		return ReasonNoPartner, true
	case strings.HasPrefix(st, "placed:"):
		return ReasonMethodNA, true
	}
	return st, true
}

// heldInThisFolder says the fact Anam holds for the id, a blackbox log or a
// recording by its type, names a file of this session's folder.
func (b *build) heldInThisFolder(typ, id string) bool {
	e, ok := b.live[typ+"\x00"+id]
	if !ok {
		return false
	}
	var p struct {
		Path string `json:"path"`
		File struct {
			Path string `json:"path"`
		} `json:"file"`
	}
	if json.Unmarshal(e.Payload, &p) != nil {
		return false
	}
	path := p.File.Path
	if typ == TypeRecording {
		path = p.Path
	}
	return strings.HasPrefix(path, "flights/"+b.in.Session+"/")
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
