package extract

import (
	"reflect"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

func TestTraceKeyNamesWhatTracesReadLooksUp(t *testing.T) {
	t.Parallel()
	digest := strings.Repeat("a", 64)
	for _, tc := range []struct {
		kind, version string
		want          func() any
	}{
		{traces.KindBlackbox, "invented-decoder", func() any { return KeyFor(DecodeJob, digest, "invented-decoder") }},
		{traces.KindRadio, "ignored", func() any { return KeyFor(RadioJob, digest, "") }},
		{traces.KindVideo, "invented-ffmpeg", func() any { return cacheKey(traces.KindVideo, digest, "invented-ffmpeg") }},
	} {
		if got := TraceKey(tc.kind, digest, tc.version); !reflect.DeepEqual(got, tc.want()) {
			t.Errorf("%s key = %+v, want %+v", tc.kind, got, tc.want())
		}
	}
	// The decoder's version is part of a blackbox key and not of a radio key.
	if reflect.DeepEqual(TraceKey(traces.KindBlackbox, digest, "one"), TraceKey(traces.KindBlackbox, digest, "two")) {
		t.Error("the decoder version is not in the blackbox key")
	}
	if !reflect.DeepEqual(TraceKey(traces.KindRadio, digest, "one"), TraceKey(traces.KindRadio, digest, "two")) {
		t.Error("the radio key depends on a tool version")
	}
}
