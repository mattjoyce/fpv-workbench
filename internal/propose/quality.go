package propose

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/align"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/quality"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/wire"
)

// VideoQuality follows the v1 definition. Frames counts analysed picture
// frames, and the note reports no-picture duration outside that denominator.
type VideoQuality struct {
	ID          string         `json:"id"`
	RecordingID string         `json:"recording_id"`
	At          string         `json:"at"`
	Method      QualityMethod  `json:"method"`
	Range       QualityRange   `json:"range"`
	FPS         wire.Num       `json:"fps"`
	Frames      wire.Num       `json:"frames"`
	Breakup     QualityBreakup `json:"breakup"`
	Bins        []QualityBin   `json:"bins,omitempty"`
	Note        string         `json:"note"`
}

// QualityMethod identifies the producer and its complete threshold value.
type QualityMethod struct {
	Script  string              `json:"script"`
	Version string              `json:"version"`
	Params  map[string]wire.Num `json:"params"`
}

// QualityRange is the analysed range on the clip's own clock.
type QualityRange struct {
	FromS wire.Num `json:"from_s"`
	ToS   wire.Num `json:"to_s"`
}

// QualityBreakup describes damage fractions and the merged runs.
type QualityBreakup struct {
	Fraction wire.Num `json:"fraction"`
	Events   wire.Num `json:"events"`
	TotalS   wire.Num `json:"total_s"`
	LongestS wire.Num `json:"longest_s"`
	MedianS  wire.Num `json:"median_s"`
}

// QualityBin is one 30 second range of picture-frame breakup fraction.
type QualityBin struct {
	FromS    wire.Num `json:"from_s"`
	ToS      wire.Num `json:"to_s"`
	Fraction wire.Num `json:"fraction"`
}

func (b *build) videoQuality(ctx context.Context) error {
	clips, err := b.qualityClips(ctx)
	if err != nil {
		return err
	}
	p := quality.DefaultParams()
	analysed, err := quality.Analyze(clips, p)
	if err != nil {
		return fmt.Errorf("%w: video quality: %w", ErrInvalid, err)
	}
	byID := make(map[string]quality.Clip, len(clips))
	for _, c := range clips {
		byID[c.ID] = c
	}
	for _, q := range analysed {
		if err := b.addVideoQuality(byID[q.ID], q, p); err != nil {
			return err
		}
	}
	return nil
}

func (b *build) qualityClips(ctx context.Context) ([]quality.Clip, error) {
	var clips []quality.Clip
	evidence := b.in.Folder.Evidence()
	slices.SortFunc(evidence, func(a, c session.Evidence) int { return strings.Compare(a.Path, c.Path) })
	for _, ev := range evidence {
		kind, _ := extract.Kind(ev)
		if kind != traces.KindVideo {
			continue
		}
		c, err := b.qualityClip(ctx, ev)
		if cerr := ctx.Err(); cerr != nil {
			return nil, fmt.Errorf("%w: reading picture-stats: %w", ErrNotAnswering, cerr)
		}
		if err != nil {
			var failed *extract.FailedError
			if errors.Is(err, extract.ErrNotExtracted) || errors.As(err, &failed) && !failed.RetryMayHelp {
				b.hold("video quality", ev.Path, "picture-stats-unavailable", err.Error())
			} else {
				b.fail("video quality", align.Result{File: ev.Path, SHA256: b.qualityDigest(ev)}, err.Error(), true)
			}
			continue
		}
		clips = append(clips, c)
	}
	return clips, nil
}

func (b *build) addVideoQuality(c quality.Clip, q quality.ClipQuality, p quality.Params) error {
	digest := b.qualityDigest(b.evidence[q.ID])
	if len(shaPrefix(digest)) < 12 {
		b.hold("video quality", q.ID, "digest-unavailable", "the clip has no sha256 in the evidence or align report")
		return nil
	}
	recID := "rec:" + idPrefix(digest)
	at, err := b.qualityAt(recID)
	if err != nil {
		return err
	}
	if at == "" {
		b.hold("video quality", q.ID, "recording-time-unavailable", "neither this proposal nor Anam holds the recording's start time")
		return nil
	}
	s, err := quality.Summarize(c, q.Baseline, p)
	if err != nil {
		return fmt.Errorf("%w: video quality of %s: %w", ErrInvalid, q.ID, err)
	}
	payload, err := qualityPayload(recID, at, s, q, p)
	if err != nil {
		return fmt.Errorf("%w: video quality of %s: %w", ErrInvalid, q.ID, err)
	}
	return b.add(TypeVideoQuality, payload.ID, payload)
}

func (b *build) qualityDigest(ev session.Evidence) string {
	if ev.SHA256 != "" {
		return ev.SHA256
	}
	for _, res := range b.in.Align.Results {
		if res.File == ev.Path {
			return res.SHA256
		}
	}
	return ""
}

func (b *build) qualityClip(ctx context.Context, ev session.Evidence) (quality.Clip, error) {
	f, err := b.in.Traces.ReadPicture(ctx, ev)
	if err != nil {
		return quality.Clip{}, err
	}
	if f.Kind != traces.KindPicture || len(f.Logs) != 1 || f.Logs[0].Rows == 0 {
		return quality.Clip{}, &extract.FailedError{File: ev.Path, Reason: "picture-stats must contain one nonempty picture log"}
	}
	var motion *traces.Log
	m, err := b.in.Traces.Read(ctx, ev)
	switch {
	case errors.Is(err, extract.ErrNotExtracted):
		// Only a missing camera-motion cache permits a lower-bound summary.
	case err != nil:
		return quality.Clip{}, fmt.Errorf("camera-motion: %w", err)
	case m.Kind != traces.KindVideo || len(m.Logs) != 1:
		return quality.Clip{}, errors.New("camera-motion must contain one video log")
	default:
		motion = &m.Logs[0]
	}
	c, err := quality.PictureClip(ev.Path, f.Logs[0], motion)
	if err != nil {
		return quality.Clip{}, &extract.FailedError{File: ev.Path, Reason: err.Error()}
	}
	return c, nil
}

// qualityAt follows the recording proposed on this run, or its held time when
// the clip could not be placed again. The range itself never uses a placement.
func (b *build) qualityAt(recID string) (string, error) {
	var payload json.RawMessage
	for _, l := range b.lines {
		if l.typ == TypeRecording && l.id == recID {
			payload = l.payload
			break
		}
	}
	if payload == nil {
		if e, ok := b.live[TypeRecording+"\x00"+recID]; ok {
			payload = e.Payload
		}
	}
	if payload == nil {
		return "", nil
	}
	var rec struct {
		At string `json:"at"`
	}
	if err := json.Unmarshal(payload, &rec); err != nil {
		return "", fmt.Errorf("%w: recording time of %s: %w", ErrInvalid, recID, err)
	}
	return rec.At, nil
}

func qualityPayload(recID, at string, s quality.Summary, q quality.ClipQuality, params quality.Params) (VideoQuality, error) {
	values, err := qualityParams(params, s.FPS)
	if err != nil {
		return VideoQuality{}, err
	}
	out := VideoQuality{ID: "vq:" + strings.TrimPrefix(recID, "rec:") + "/" + quality.SummaryMethod,
		RecordingID: recID, At: at, Method: QualityMethod{Script: "fpv-workbench quality", Version: quality.SummaryMethod, Params: values},
		Range: QualityRange{wire.Fixed(0, 2), wire.Fixed(s.DurationSeconds, 2)}, FPS: wire.Fixed(s.FPS, 2), Frames: wire.Int(int64(s.Frames)),
		Breakup: QualityBreakup{wire.Fixed(s.Fraction, 3), wire.Int(int64(s.Events)), wire.Fixed(s.TotalSeconds, 2), wire.Fixed(s.LongestSeconds, 2), wire.Fixed(s.MedianSeconds, 2)},
		Bins:    []QualityBin{},
		Note:    "Whole clip on its own clock. No picture " + wire.Fixed(s.NoPictureSeconds, 2).String() + " s. Frames and breakup fractions exclude no-picture frames. Merged run durations include intervening gaps. Baseline " + q.BaselineBasis + " from " + strings.Join(q.BaselineClips, ", ") + "."}
	for _, bin := range s.Bins {
		out.Bins = append(out.Bins, QualityBin{wire.Fixed(bin.From, 2), wire.Fixed(bin.To, 2), wire.Fixed(bin.Fraction, 3)})
	}
	matched, picture, regional, shifts := 0, 0, 0, 0
	for _, sec := range q.Seconds {
		shifts += sec.RowShiftMeasuredFrames
		matched += sec.MatchedFrames
		regional += sec.RegionalMeasuredFrames
		picture += sec.PictureFrames
	}
	if matched < picture {
		out.Note += " Incoming camera match is missing for some picture frames, so breakup is a lower bound."
	}
	if matched == picture && regional < picture {
		out.Note += " Regional colour change is missing for some picture frames, so breakup is a lower bound."
	}
	if shifts < picture {
		out.Note += " Horizontal row alignment is missing for some picture frames, so breakup is a lower bound."
	}
	if q.BaselineNote != "" {
		out.Note += " " + q.BaselineNote + "."
	}
	return out, nil
}

func qualityParams(params quality.Params, fps float64) (map[string]wire.Num, error) {
	// Decode as numbers to preserve Params' integer and float spelling while
	// ensuring a newly added threshold cannot silently disappear at this seam.
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	var numbers map[string]json.Number
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&numbers); err != nil {
		return nil, err
	}
	values := make(map[string]wire.Num, len(numbers)+3)
	for k, n := range numbers {
		if v, err := strconv.ParseInt(n.String(), 10, 64); err == nil {
			values[k] = wire.Int(v)
		} else {
			v, err := n.Float64()
			if err != nil {
				return nil, err
			}
			values[k] = wire.Exact(v)
		}
	}
	values["fps"], values["bin_s"], values["merge_gap_s"] = wire.Fixed(fps, 2), wire.Int(quality.SummaryBinSeconds), wire.Exact(quality.SummaryMergeGapSeconds)
	return values, nil
}
