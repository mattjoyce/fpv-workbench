package video

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/jobs"
)

// Container is what ffprobe says about a recording as a file: its format, length
// and streams. It is the measured part of a media.recording fact (rung 3.3), as
// distinct from Info, which says what the camera motion needs.
type Container struct {
	// Format is the first name ffprobe gives the container, such as "mov".
	Format string
	// DurationS is the container's length in seconds.
	DurationS float64
	// CreationTime is the container's creation_time tag as written, or empty.
	CreationTime string
	Video        ContainerVideo
	// Audio is nil when the file has no sound.
	Audio *ContainerAudio
}

// ContainerVideo is the first picture stream.
type ContainerVideo struct {
	Codec          string
	Width, Height  int
	FPSNum, FPSDen int
}

// ContainerAudio is the first sound stream.
type ContainerAudio struct {
	Codec      string
	SampleRate int
	Channels   int
}

// ProbeContainer asks ffprobe about a recording's format and streams. It reads
// the container's index and not the picture, so it is quick even on a large file
// over the share, and it runs as a supervised tool.
func ProbeContainer(ctx context.Context, ffprobe, path string) (Container, error) {
	var out, errb capped
	out.max, errb.max = maxProbe, 4096
	cmd := exec.Command(ffprobe, "-v", "error", "-show_format", "-show_streams", "-of", "json", path) //nolint:gosec,nolintlint // The machine config names ffprobe.
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := jobs.RunTool(ctx, cmd); err != nil {
		if ctx.Err() != nil {
			return Container{}, fmt.Errorf("ffprobe stopped: %w", ctx.Err())
		}
		return Container{}, fmt.Errorf("ffprobe failed: %w: %s", err, errb.String())
	}
	return parseContainer(out.b)
}

func parseContainer(b []byte) (Container, error) {
	var doc struct {
		Format struct {
			Name     string            `json:"format_name"`
			Duration string            `json:"duration"`
			Tags     map[string]string `json:"tags"`
		} `json:"format"`
		Streams []struct {
			Type       string `json:"codec_type"`
			Codec      string `json:"codec_name"`
			Width      int    `json:"width"`
			Height     int    `json:"height"`
			RFrame     string `json:"r_frame_rate"`
			SampleRate string `json:"sample_rate"`
			Channels   int    `json:"channels"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return Container{}, fmt.Errorf("ffprobe output: %w", err)
	}
	dur, err := strconv.ParseFloat(doc.Format.Duration, 64)
	if err != nil || dur < 0 {
		return Container{}, errors.New("the container does not give a length")
	}
	c := Container{DurationS: dur, CreationTime: doc.Format.Tags["creation_time"]}
	c.Format, _, _ = strings.Cut(doc.Format.Name, ",")
	var haveVideo bool
	for _, s := range doc.Streams {
		switch {
		case s.Type == "video" && !haveVideo:
			haveVideo = true
			c.Video = ContainerVideo{Codec: s.Codec, Width: s.Width, Height: s.Height}
			c.Video.FPSNum, c.Video.FPSDen, _ = fraction(s.RFrame)
		case s.Type == "audio" && c.Audio == nil:
			rate, _ := strconv.Atoi(s.SampleRate)
			c.Audio = &ContainerAudio{Codec: s.Codec, SampleRate: rate, Channels: s.Channels}
		}
	}
	if !haveVideo {
		return Container{}, errors.New("the file has no picture stream")
	}
	return c, nil
}
