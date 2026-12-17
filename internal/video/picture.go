package video

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
)

// StreamYUV decodes full-size yuv420p frames with the motion decoder's bit-exact
// flags and no scaling or rate conversion. The callback borrows each buffer.
// The probe rejects variable rates and decoded frame counts are checked.
func StreamYUV(ctx context.Context, tools Tools, path string, each func(Info, []byte)) (Info, int, error) {
	info, err := Probe(ctx, tools.FFprobe, path)
	if err != nil {
		return Info{}, 0, err
	}
	w, h := info.Width, info.Height
	if w > 1<<16 || h > 1<<16 || int64(w)*int64(h) > 1<<28 {
		return Info{}, 0, errors.New("picture dimensions exceed decode limit")
	}
	size := w*h + 2*((w+1)/2)*((h+1)/2)
	cmd := exec.Command(tools.FFmpeg, "-nostdin", "-v", "error", "-flags", "+bitexact", "-i", path, //nolint:gosec,nolintlint // The machine config names ffmpeg.
		"-map", "0:v:0", "-an", "-sn", "-dn", "-sws_flags", "accurate_rnd+bitexact+full_chroma_int",
		"-fps_mode", "passthrough", "-f", "rawvideo", "-pix_fmt", "yuv420p", "pipe:1")
	frames := 0
	err = pipeFrames(ctx, cmd, size, func(b []byte) { each(info, b); frames++ })
	if err != nil {
		return Info{}, 0, err
	}
	if frames == 0 {
		return Info{}, 0, errors.New("the clip has no pictures")
	}
	if info.Frames > 0 && frames != info.Frames {
		return Info{}, 0, fmt.Errorf("ffmpeg gave %d pictures and the container counts %d, so the clip is damaged or cut short", frames, info.Frames)
	}
	return info, frames, nil
}
