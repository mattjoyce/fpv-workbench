package propose

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/wire"
)

// ReasonAwaitingDefinition holds a sound recording, and its placements, while the
// live media.recording admits no sound file: its kind is one of a few that name
// a camera or a screen, and its description says one video file. The measurement
// stands in the align report. fpv's media.recording version 2 (21 Dec) admits a
// sound file as kind sound.
const ReasonAwaitingDefinition = "awaiting-definition"

// soundKinds are the values of a recording's kind that this producer will write
// for a sound file. It writes one only when the live definition lists it:
// media.recording version 2 names sound, "a sound recorder at the field, such as
// the Zoom H3-VR".
var soundKinds = []string{"sound"}

// soundKind is the kind the live media.recording admits for a sound file, or "".
func (b *build) soundKind() string { return soundKindOf(b.defs[TypeRecording]) }

func soundKindOf(def *definition) string {
	if def == nil {
		return ""
	}
	for _, k := range soundKinds {
		if slices.Contains(def.Kinds, k) {
			return k
		}
	}
	return ""
}

// soundRecordings proposes each Zoom recording that was placed, as recordings
// proposes each clip: a recording whose time rests on the placement of least
// uncertainty along its chain among those the bars let through, and a placement
// of the recording on each log that clears them. Under the definitions as they
// stand nothing is written: each recording and its placements are held with
// ReasonAwaitingDefinition, and no other line of the proposal is touched.
func (b *build) soundRecordings() error {
	kind := b.soundKind()
	if kind == "" {
		b.holdUnmeasured()
	}
	for _, res := range b.in.Align.Results {
		if res.Job != align.AudioJob {
			continue
		}
		recID := ""
		if sha := shaPrefix(res.SHA256); sha != "" {
			recID = "rec:" + sha
		}
		if kind == "" {
			b.holdSound(res, recID)
			continue
		}
		if res.Status != align.StatusOK {
			b.fail("recording", res, res.Reason, res.RetryMayHelp)
			continue
		}
		if res.Audio == nil || recID == "" {
			continue
		}
		if res.Audio.Outcome != "placed" {
			b.state[recID] = res.Audio.Reason
			b.hold("recording", res.File, res.Audio.Reason, res.Audio.Detail)
			continue
		}
		counting := b.countingAudio(res, recID)
		if len(counting) == 0 {
			b.state[recID] = ReasonBelowThreshold
			b.hold("recording", res.File, ReasonBelowThreshold, "no placement of the recording clears the bars, so it has no time to propose")
			continue
		}
		slices.SortStableFunc(counting, func(a, c align.AudioPlacement) int {
			return cmp.Or(cmp.Compare(*a.ChainUncertaintyMs, *c.ChainUncertaintyMs), strings.Compare(a.ReferenceFile, c.ReferenceFile), cmp.Compare(a.ReferenceLog, c.ReferenceLog))
		})
		best := counting[0]
		if err := b.addSound(res, recID, kind, best, counting); err != nil {
			return err
		}
	}
	return nil
}

// holdUnmeasured holds each recording of the folder that align was not asked
// about, so that a session whose definition admits no sound is not made to read
// its recordings to say so.
func (b *build) holdUnmeasured() {
	measured := map[string]bool{}
	for _, res := range b.in.Align.Results {
		measured[res.File] = res.Job == align.AudioJob
	}
	def := b.defs[TypeRecording]
	for _, ev := range b.in.Folder.Evidence() {
		if extract.JobFor(ev.Path) != extract.AudioJob || measured[ev.Path] {
			continue
		}
		v, kinds := 0, "none"
		if def != nil {
			v, kinds = def.Version, strings.Join(def.Kinds, ", ")
		}
		b.hold("recording", ev.Path, ReasonAwaitingDefinition, fmt.Sprintf("the live media.recording (version %d) is one video file, and its kind is one of %s, so a sound recording is not admitted; it was not measured in this run, so no placement is known", v, kinds))
	}
}

// holdSound reports a recording and its placements as held, since the live
// definition has no kind for a sound file.
func (b *build) holdSound(res align.Result, recID string) {
	def := b.defs[TypeRecording]
	v, kinds := 0, "none"
	if def != nil {
		v, kinds = def.Version, strings.Join(def.Kinds, ", ")
	}
	what := "it was not measured"
	if res.Audio != nil {
		what = "it was " + res.Audio.Outcome
		if res.Audio.Outcome == "placed" {
			what += fmt.Sprintf(" on %d logs, at %s confidence", len(res.AudioPlacements), res.Audio.Confidence)
		} else if res.Audio.Reason != "" {
			what += " (" + res.Audio.Reason + ")"
		}
	}
	b.hold("recording", res.File, ReasonAwaitingDefinition, fmt.Sprintf("the live media.recording (version %d) is one video file, and its kind is one of %s, so a sound recording is not admitted; %s", v, kinds, what))
	for _, p := range res.AudioPlacements {
		b.hold("placement", fmt.Sprintf("%s on %s", recID, boxID(p.ReferenceSHA256, p.ReferenceLog)), ReasonAwaitingDefinition,
			fmt.Sprintf("%s, an offset of %d ms and an uncertainty of %d ms (%s confidence), is not written until a recording of sound is admitted", p.Method, p.OffsetMs, p.UncertaintyMs, p.Confidence))
	}
}

// judgeAudio says why a recording's placement on a log is not sent, or "" when
// it is. A placement of low confidence is reported and never sent.
func judgeAudio(p align.AudioPlacement) (reason, detail string) {
	bar, ok := Bars[p.Method]
	switch {
	case !ok:
		return ReasonMethodNotSent, p.Method + " is not a method the workbench sends"
	case p.Confidence == align.Low:
		return ReasonLowConfidence, "confidence is low"
	case p.ChainUncertaintyMs == nil:
		return ReasonBelowThreshold, "the chain's uncertainty is not known"
	case *p.ChainUncertaintyMs > bar.MaxUncertaintyMs:
		return ReasonBelowThreshold, fmt.Sprintf("chain uncertainty %d ms is over %d ms", *p.ChainUncertaintyMs, bar.MaxUncertaintyMs)
	}
	return "", ""
}

// countingAudio lists the placements that clear the bars and whose log is placed
// in this run, each as Anam holds it where the held one stands.
func (b *build) countingAudio(res align.Result, recID string) []align.AudioPlacement {
	var out []align.AudioPlacement
	for _, p := range res.AudioPlacements {
		refID := boxID(p.ReferenceSHA256, p.ReferenceLog)
		why, detail := judgeAudio(p)
		if why == "" && !strings.HasPrefix(b.state[refID], "placed:") {
			why, detail = ReasonReferenceNotPlaced, "the log it is placed on is not placed in this run (it may be held, retired or failed)"
		}
		if why != "" {
			b.pairState[b.audioPlacement(recID, p).ID] = why
			b.hold("placement", fmt.Sprintf("%s on %s", recID, refID), why, detail)
			continue
		}
		out = append(out, b.keepHeldAudio(recID, p))
	}
	return out
}

// audioPlacement is the analysis.placement payload of a recording on a log, in
// the shape version 2 has: the offset at the recording's first sample, its local
// uncertainty, the correlation and the clock rate when it was settled.
func (b *build) audioPlacement(recID string, p align.AudioPlacement) Placement {
	pl := Placement{
		SessionAt: b.sessionAt, Method: p.Method, Status: StatusPlaced,
		Target:    Ref{Source, TypeRecording, recID},
		Reference: Ref{Source, TypeBlackbox, boxID(p.ReferenceSHA256, p.ReferenceLog)},
		OffsetMs:  wire.Int(p.OffsetMs), UncertaintyMs: wire.Int(p.UncertaintyMs),
		Correlation: wire.Fixed(p.Correlation, 3),
	}
	if p.RatePPM != nil {
		pl.RatePPM = wire.Int(int64(math.Round(*p.RatePPM)))
	}
	pl.ID = identity(pl)
	return pl
}

// keepHeldAudio gives the placement Anam holds for the same pair back as the
// fit, when the new fit is the same statement known again: the offset is within
// the held uncertainty and the new uncertainty is within the bar's margin of the
// held one, either way. The start and the chain's uncertainty move with it, so
// the recording's time rests on the numbers that are sent.
func (b *build) keepHeldAudio(recID string, p align.AudioPlacement) align.AudioPlacement {
	id := b.audioPlacement(recID, p).ID
	e, ok := b.live[TypePlacement+"\x00"+id]
	if !ok || !b.clipVersionKnown() {
		return p
	}
	var held struct {
		Status        string   `json:"status"`
		OffsetMs      *int64   `json:"offset_ms"`
		UncertaintyMs *int64   `json:"uncertainty_ms"`
		Correlation   *float64 `json:"correlation"`
		RatePPM       *int64   `json:"rate_ppm"`
	}
	if json.Unmarshal(e.Payload, &held) != nil || held.Status != StatusPlaced || held.OffsetMs == nil || held.UncertaintyMs == nil || *held.UncertaintyMs <= 0 {
		return p
	}
	bar := Bars[p.Method]
	sameRate := (held.RatePPM != nil) == (p.RatePPM != nil) && (held.RatePPM == nil || *held.RatePPM == int64(math.Round(*p.RatePPM)))
	heldUnc := float64(*held.UncertaintyMs)
	if !sameRate || math.Abs(float64(p.OffsetMs-*held.OffsetMs)) > heldUnc || math.Abs(float64(p.UncertaintyMs)-heldUnc) > bar.HeldMargin*heldUnc {
		return p
	}
	kept := p
	kept.OffsetMs, kept.UncertaintyMs = *held.OffsetMs, *held.UncertaintyMs
	kept.StartMs = p.StartMs + (kept.OffsetMs - p.OffsetMs)
	if p.ChainUncertaintyMs != nil {
		chain := *p.ChainUncertaintyMs + (kept.UncertaintyMs - p.UncertaintyMs)
		kept.ChainUncertaintyMs = &chain
	}
	b.kept[id] = fmt.Sprintf("the new fit, an offset of %d ms and an uncertainty of %d ms, agrees with the held placement (%d ms, %d ms) within its uncertainty and the bar's margin, so the held placement stands",
		p.OffsetMs, p.UncertaintyMs, *held.OffsetMs, *held.UncertaintyMs)
	return kept
}

// addSound writes the recording and the placements that count.
func (b *build) addSound(res align.Result, recID, kind string, best align.AudioPlacement, counting []align.AudioPlacement) error {
	ev := b.evidence[res.File]
	refID := boxID(best.ReferenceSHA256, best.ReferenceLog)
	note := fmt.Sprintf("First sample of the recording placed on the radio clock by %s on %s, through that log's own placement, in step with the motors (the sound's travel time is in it). Placement %s.",
		best.Method, refID, identity(Placement{Target: Ref{Source, TypeRecording, recID}, Reference: Ref{Source, TypeBlackbox, refID}, Method: best.Method}))
	rec := Recording{ID: recID, Path: res.File, SHA256: res.SHA256, Bytes: wire.Int(ev.Size), At: stamp(best.StartMs, b.offset),
		Timing: b.timing(best.StartMs, best.ChainUncertaintyMs, note), Kind: kind, SessionID: "session:" + b.in.Session, Note: b.note(recID), Container: "wav"}
	if a := res.Audio; a != nil {
		rec.DurationS = wire.Fixed(a.Recording.DurationS, 2)
		rec.DeviceTimestamp = a.HeaderStart
		rec.Audio = &RecAudio{Codec: a.Recording.Codec(), SampleRateHz: wire.Exact(float64(a.Recording.SampleRate)), Channels: wire.Int(int64(a.Recording.Channels))}
	}
	b.state[recID] = "placed:" + best.Method
	b.ids[recID] = true
	if err := b.add(TypeRecording, recID, rec); err != nil {
		return err
	}
	if !b.clipVersionKnown() {
		b.hold("placement", recID, ReasonNotJudged, fmt.Sprintf("the live analysis.placement is version %d, which this producer does not write a recording's placements for", b.defs[TypePlacement].Version))
		return nil
	}
	var out []Placement
	for _, p := range counting {
		out = append(out, b.audioPlacement(recID, p))
	}
	slices.SortFunc(out, func(a, c Placement) int { return strings.Compare(a.ID, c.ID) })
	for _, p := range out {
		b.placed[p.ID] = true
		if err := b.add(TypePlacement, p.ID, p); err != nil {
			return err
		}
	}
	return nil
}
