package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
	"github.com/mattjoyce/fpv-workbench/internal/blackbox"
	"github.com/mattjoyce/fpv-workbench/internal/clean"
	"github.com/mattjoyce/fpv-workbench/internal/clip"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
	"github.com/mattjoyce/fpv-workbench/internal/session"
	"github.com/mattjoyce/fpv-workbench/internal/traces"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

const typeBlackbox = "activity.flight.betaflight"

type timedClip struct {
	clip.Clip
	Start     float64
	DurationS float64
}

type timedBlackbox struct {
	ID        string
	Start     float64
	DurationS float64
	SHA256    string
	LogIndex  int
}

func cleanSession(ctx context.Context, cfgPath, rawName, profileSpec, only string, cli clean.Config, setFlags map[string]bool, reader session.Reader, stdout, stderr io.Writer) error {
	name := extract.SessionName(rawName)
	if name == "" || strings.Contains(name, "/") || !resolver.ValidEvidencePath(name) {
		return errors.New(cleanUsage)
	}
	want := only
	if want != "" {
		if !recordingID.MatchString(want) {
			return errors.New("--clip takes a recording id such as rec:0123456789ab")
		}
		want = "rec:" + strings.TrimPrefix(want, "rec:")
	}
	if err := rejectSessionOverrides(setFlags); err != nil {
		return err
	}
	cfg, err := config.Load(cfgPath, nil)
	if err != nil {
		return err
	}
	if !setFlags["encoder"] && cfg.CleanEncoder != "" {
		cli.Encoder = cfg.CleanEncoder
	}
	profile, err := clean.ResolveProfile(profileSpec, cfg.ProfilesDir)
	if err != nil {
		return err
	}
	clips, bbs, err := sessionMedia(ctx, cfg, name, want, reader)
	if err != nil {
		return err
	}
	if len(clips) == 0 {
		_, err := fmt.Fprintf(stdout, "no clips in session %s\n", name)
		return err
	}
	return cleanClips(ctx, cfg, profile, cli, setFlags, clips, bbs, stdout, stderr)
}

func rejectSessionOverrides(setFlags map[string]bool) error {
	for _, k := range []string{"mode", "grid", "luma-lo", "luma-hi", "grade", "osd-restore", "tilt", "focal"} {
		if setFlags[k] {
			return fmt.Errorf("session mode uses --profile instead of -%s", k)
		}
	}
	return nil
}

func sessionMedia(ctx context.Context, cfg config.Config, name, want string, reader session.Reader) ([]timedClip, []timedBlackbox, error) {
	if reader == nil {
		c, err := anam.New(cfg.AnamURL, cfg.TokenFile, 10*time.Second)
		if err != nil {
			return nil, nil, err
		}
		defer c.Close()
		reader = anam.NewReader(c)
	}
	readCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	snap, err := reader.ReadSnapshot(readCtx, "session:"+name)
	if err != nil {
		return nil, nil, exitError{exitDependency, fmt.Errorf("reading the session from Anam: %w", err)}
	}
	if len(snap.Facts()) == 0 {
		return nil, nil, fmt.Errorf("Anam holds no session %s", name) //nolint:staticcheck // Anam is the service's proper name.
	}
	clips, bbs := parseSessionMedia(snap)
	if want == "" {
		return clips, bbs, nil
	}
	for _, c := range clips {
		if c.ID == want {
			return []timedClip{c}, bbs, nil
		}
	}
	return nil, nil, fmt.Errorf("%s is not a video recording of session %s", want, name)
}

func parseSessionMedia(snap session.Snapshot) ([]timedClip, []timedBlackbox) {
	var clips []timedClip
	var bbs []timedBlackbox
	for _, f := range snap.Facts() {
		switch f.Type {
		case typeRecording:
			var p struct {
				ID        string  `json:"id"`
				At        string  `json:"at"`
				Path      string  `json:"path"`
				SHA256    string  `json:"sha256"`
				Kind      string  `json:"kind"`
				DurationS float64 `json:"duration_s"`
			}
			_ = json.Unmarshal([]byte(f.Payload), &p)
			if p.Kind == "sound" {
				continue
			}
			clips = append(clips, timedClip{
				Clip:      clip.Clip{ID: p.ID, Path: p.Path, SHA256: p.SHA256},
				Start:     parseInstant(p.At),
				DurationS: p.DurationS,
			})
		case typeBlackbox:
			var p struct {
				ID        string  `json:"id"`
				At        string  `json:"at"`
				DurationS float64 `json:"duration_s"`
				LogIndex  int     `json:"log_index"`
				File      struct {
					SHA256 string `json:"sha256"`
				} `json:"file"`
			}
			_ = json.Unmarshal([]byte(f.Payload), &p)
			if p.File.SHA256 == "" || p.At == "" {
				continue
			}
			idx := p.LogIndex
			if idx <= 0 {
				idx = 1
			}
			bbs = append(bbs, timedBlackbox{
				ID:        p.ID,
				Start:     parseInstant(p.At),
				DurationS: p.DurationS,
				SHA256:    p.File.SHA256,
				LogIndex:  idx,
			})
		}
	}
	return clips, bbs
}

func parseInstant(s string) float64 {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return math.NaN()
	}
	return float64(t.UnixNano()) / 1e9
}

func cleanClips(ctx context.Context, cfg config.Config, profile clean.Profile, cli clean.Config, setFlags map[string]bool, timed []timedClip, bbs []timedBlackbox, stdout, stderr io.Writer) (err error) {
	ffmpeg, version, err := video.Version(ctx, cfg.FFmpeg)
	if err != nil {
		return exitError{exitDependency, fmt.Errorf("ffmpeg unavailable: %w", err)}
	}
	if _, e := fmt.Fprintf(stderr, "clean: profile %s (%s), ffmpeg %s, %s\n", profile.ID, profile.Label, ffmpeg, version); e != nil {
		return e
	}
	store, err := jobs.Open(cfg.CacheDir)
	if err != nil {
		return exitError{exitDependency, err}
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	timeout := cli.Timeout
	if !setFlags["timeout"] {
		timeout = max(cfg.JobTimeout, 30*time.Minute)
	}
	queue, err := jobs.NewQueue(store, jobs.Policy{Timeout: timeout, Restarts: cfg.WorkerRestarts, Window: cfg.WorkerRestartWindow})
	if err != nil {
		return err
	}
	defer queue.Close()
	defer context.AfterFunc(ctx, queue.Close)()

	decVer := decoderVersionForClean(ctx, cfg)
	gyro := newClipGyroCache(store, decVer, timed, bbs)
	var reportsMu sync.Mutex
	reports := map[string]clean.Report{}
	job, err := clip.Clean(clip.CleanSpec{
		Tools:         video.Tools{FFmpeg: ffmpeg, FFprobe: cfg.FFprobe},
		FFmpegVersion: version,
		Profile:       profile,
		Encoder:       cli.Encoder,
		Workers:       cli.Workers,
		Timeout:       timeout,
		GyroFor:       gyro.forClip,
		OnReport: func(c clip.Clip, rep clean.Report) {
			reportsMu.Lock()
			reports[c.ID] = rep
			reportsMu.Unlock()
		},
	})
	if err != nil {
		return err
	}
	clips := make([]clip.Clip, len(timed))
	for i, tc := range timed {
		clips[i] = tc.Clip
	}
	maker := clip.Maker{Store: store, Queue: queue, DataRoot: cfg.DataRoot, CacheDir: cfg.CacheDir, Timeout: cfg.JobTimeout}
	var out error
	results, runErr := maker.Fill(ctx, clips, job, func(r clip.Result) {
		reportsMu.Lock()
		rep, hasRep := reports[r.Clip.ID]
		reportsMu.Unlock()
		if _, e := fmt.Fprintln(stdout, cleanResultLine(r, profile.ID, gyro.count(r.Clip.ID), rep, hasRep)); e != nil {
			out = errors.Join(out, e)
		}
	})
	return summarizeCleanRun(results, len(clips), profile.ID, runErr, out, stderr)
}

func summarizeCleanRun(results []clip.Result, total int, profileID string, runErr, out error, stderr io.Writer) error {
	counts := map[clip.Status]int{}
	for _, r := range results {
		counts[r.Status]++
	}
	tally := fmt.Sprintf("%d made, %d cached, %d failed", counts[clip.Made], counts[clip.Cached], counts[clip.Failed])
	switch {
	case runErr != nil:
		return errors.Join(out, exitError{exitDependency, fmt.Errorf("clean stopped at clip %d of %d (%s): %w", len(results), total, tally, runErr)})
	case counts[clip.Failed] > 0:
		return errors.Join(out, exitError{1, fmt.Errorf("clean: %d of %d clips failed (%s)", counts[clip.Failed], total, tally)})
	}
	_, e := fmt.Fprintf(stderr, "clean: %s of %d (profile %s)\n", tally, total, profileID)
	return errors.Join(out, e)
}

func cleanResultLine(r clip.Result, profileID string, gyroCount int, rep clean.Report, hasRep bool) string {
	if r.Status == clip.Made && hasRep {
		return fmt.Sprintf("%s %s: made (profile=%s, gyro=%d, %d frames, %.1f fps)", r.Clip.ID, r.Clip.Path, profileID, gyroCount, rep.Frames, rep.ThroughputFPS)
	}
	if r.Status == clip.Cached {
		return fmt.Sprintf("%s %s: cached (profile=%s, gyro=%d)", r.Clip.ID, r.Clip.Path, profileID, gyroCount)
	}
	return resultLine(r)
}

func decoderVersionForClean(ctx context.Context, cfg config.Config) string {
	_, ver, err := blackbox.Version(ctx, cfg.BlackboxDecode)
	if err != nil {
		return ""
	}
	return ver
}

type clipGyroEntry struct {
	spans  []clean.GyroSpan
	digest string
}

type clipGyroCache struct {
	store  *jobs.Store
	decVer string
	timed  map[string]timedClip
	bbs    []timedBlackbox
	mu     sync.Mutex
	byClip map[string]clipGyroEntry
	files  map[string]traces.File
}

func newClipGyroCache(store *jobs.Store, decVer string, clips []timedClip, bbs []timedBlackbox) *clipGyroCache {
	tm := make(map[string]timedClip, len(clips))
	for _, c := range clips {
		tm[c.ID] = c
	}
	return &clipGyroCache{
		store:  store,
		decVer: decVer,
		timed:  tm,
		bbs:    bbs,
		byClip: map[string]clipGyroEntry{},
		files:  map[string]traces.File{},
	}
}

func (g *clipGyroCache) count(clipID string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.byClip[clipID].spans)
}

func (g *clipGyroCache) forClip(c clip.Clip) ([]clean.GyroSpan, string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if entry, ok := g.byClip[c.ID]; ok {
		return entry.spans, entry.digest, nil
	}
	tc, ok := g.timed[c.ID]
	if !ok || g.decVer == "" || math.IsNaN(tc.Start) || tc.DurationS <= 0 {
		entry := clipGyroEntry{digest: "none"}
		g.byClip[c.ID] = entry
		return nil, "none", nil
	}
	c0, c1 := tc.Start, tc.Start+tc.DurationS
	var spans []clean.GyroSpan
	var refs []clip.GyroRef
	for _, bb := range g.bbs {
		if math.IsNaN(bb.Start) {
			continue
		}
		b1 := bb.Start + max(0, bb.DurationS)
		if b1 < c0-1 || bb.Start > c1+1 {
			continue
		}
		log, ok := g.readLog(bb.SHA256, bb.LogIndex)
		if !ok {
			continue
		}
		offset := bb.Start - c0
		sp, err := clean.GyroSpanFromTrace(log, offset)
		if err != nil {
			continue
		}
		spans = append(spans, sp)
		refs = append(refs, clip.GyroRef{
			SHA256:   bb.SHA256,
			LogIndex: bb.LogIndex,
			OffsetMs: int64(math.Round(offset * 1000)),
		})
	}
	entry := clipGyroEntry{spans: spans, digest: clip.GyroDigest(refs)}
	g.byClip[c.ID] = entry
	return entry.spans, entry.digest, nil
}

func (g *clipGyroCache) readLog(sha string, idx int) (traces.Log, bool) {
	f, ok := g.files[sha]
	if !ok {
		key := extract.TraceKey(traces.KindBlackbox, sha, g.decVer)
		m, err := g.store.Lookup(key)
		if err != nil || m.Result != "ok" {
			return traces.Log{}, false
		}
		b, err := g.store.ReadVerified(key)
		if err != nil {
			return traces.Log{}, false
		}
		f, err = traces.Read(bytes.NewReader(b))
		if err != nil {
			return traces.Log{}, false
		}
		g.files[sha] = f
	}
	for _, l := range f.Logs {
		if l.Index == idx {
			return l, true
		}
	}
	return traces.Log{}, false
}
