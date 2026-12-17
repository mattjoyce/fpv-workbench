package quality

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

func TestBin(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, kind, clock, column, key, want string
		times, values                        []int64
		decimals                             int
	}{
		{"gap and boundary", traces.KindRadio, "time_ms", "rqly", "rx_lq_min", "[80,null,60,50]", []int64{9000, 9999, 11000, 12000}, []int64{90, 80, 60, 50}, 0},
		{"missing skipped", traces.KindRadio, "time_ms", "rss1", "rx_rssi_min", "[-90,null,-80]", []int64{9000, 9100, 10000, 11000}, []int64{traces.Missing, -90, traces.Missing, -80}, 0},
		{"subsecond max", traces.KindRadio, "time_ms", "tpwr", "tx_power_max", "[250]", []int64{9000, 9400}, []int64{100, 250}, 0},
		{"snr", traces.KindRadio, "time_ms", "rsnr", "rx_snr_min", "[-3]", []int64{10, 20}, []int64{4, -3}, 0},
		{"tx quality", traces.KindRadio, "time_ms", "tqly", "tx_lq_min", "[20]", []int64{0, 10}, []int64{30, 20}, 0},
		{"tx signal", traces.KindRadio, "time_ms", "trss", "tx_rssi_min", "[-95]", []int64{0, 10}, []int64{-80, -95}, 0},
		{"throttle mean", traces.KindBlackbox, "time_us", "rc_throttle", "throttle_mean", "[25,null,100]", []int64{50000, 54999, 2050000}, []int64{1000, 1500, 2000}, 0},
		{"amps decimals", traces.KindBlackbox, "time_us", "current", "current_mean", "[2,null]", []int64{0, 10, 20, 1000000}, []int64{1000, traces.Missing, 3000, traces.Missing}, 3},
		{"voltage minimum", traces.KindBlackbox, "time_us", "vbat", "vbat_min", "[3.2]", []int64{1000000, 1000100}, []int64{4100, 3200}, 3},
		{"acceleration mean", traces.KindBlackbox, "time_us", "acc_z", "acc_z_mean", "[0.5]", []int64{0, 100}, []int64{-2048, 4096}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			log := traces.Log{Rows: len(tc.times), Columns: []traces.Column{{Name: tc.clock, Data: tc.times}, {Name: tc.column, Decimals: tc.decimals, Data: tc.values}}}
			got, err := Bin(tc.kind, log)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0].Key != tc.key {
				t.Fatalf("lanes %+v", got)
			}
			b, err := json.Marshal(got[0].V)
			if err != nil {
				t.Fatal(err)
			}
			if string(b) != tc.want {
				t.Errorf("values %s, want %s", b, tc.want)
			}
			again, err := Bin(tc.kind, log)
			if err != nil || !reflect.DeepEqual(got, again) {
				t.Fatal("not repeatable", err)
			}
		})
	}
}

func TestEmptyAndInvalidLogs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, kind string
		columns    []traces.Column
		bad, clock bool
	}{
		{"empty", traces.KindRadio, nil, false, false},
		{"absent column", traces.KindRadio, []traces.Column{{Name: "time_ms", Data: []int64{0}}}, false, false},
		{"unknown kind", "unsupported", nil, true, false},
		{"decreasing clock", traces.KindRadio, []traces.Column{{Name: "time_ms", Data: []int64{10, 0}}}, true, true},
		{"overflow", traces.KindRadio, []traces.Column{{Name: "time_ms", Data: []int64{-1, math.MaxInt64}}}, true, true},
		{"huge gap", traces.KindRadio, []traces.Column{{Name: "time_ms", Data: []int64{0, 1 << 62}}}, true, true},
		{"short column", traces.KindRadio, []traces.Column{{Name: "time_ms", Data: []int64{0}}, {Name: "rqly"}}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := Bin(tc.kind, traces.Log{Columns: tc.columns})
			if (err != nil) != tc.bad {
				t.Fatalf("lanes %v error %v", got, err)
			}
			if errors.Is(err, ErrClock) != tc.clock {
				t.Fatalf("error %v, want ErrClock %v", err, tc.clock)
			}
			if !tc.bad && (got == nil || len(got) != 0) {
				t.Fatalf("empty lanes %v", got)
			}
		})
	}
}

func TestAccelerationUsesHeaderOneG(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		info map[string]string
		want string
	}{
		{map[string]string{"acc_1g": "4096"}, "[0.25]"},
		{map[string]string{"acc_1g": "0"}, "[0.5]"},
		{nil, "[0.5]"},
	} {
		log := traces.Log{Info: tc.info, Columns: []traces.Column{{Name: "time_us", Data: []int64{0, 100}}, {Name: "acc_z", Data: []int64{-2048, 4096}}}}
		got, err := Bin(traces.KindBlackbox, log)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(got[0].V)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != tc.want {
			t.Errorf("acc_1g %v gives %s, want %s", tc.info, b, tc.want)
		}
	}
}

func TestRecordingMedians(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ kind, column, key, want string }{
		{traces.KindPicture, "luma_mean", "brightness", "[2.5,null,8]"},
		{traces.KindPicture, "luma_sd", "contrast", "[2.5,null,8]"},
		{traces.KindPicture, "sat", "saturation", "[2.5,null,8]"},
		{traces.KindPicture, "hf", "sharpness", "[2.5,null,8]"},
		{traces.KindPicture, "diff_prev", "motion", "[2.5,null,8]"},
		{traces.KindVideo, "quality", "match", "[2.5,null,8]"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			t.Parallel()
			log := traces.Log{Rows: 7, Columns: []traces.Column{
				{Name: "time_us", Data: []int64{0, 100000, 200000, 999999, 1000000, 2000000, 2100000}},
				{Name: tc.column, Decimals: 1, Data: []int64{10, 20, 30, 1000, traces.Missing, 80, traces.Missing}},
			}}
			got, err := Bin(tc.kind, log)
			if err != nil || len(got) != 1 || got[0].Key != tc.key {
				t.Fatalf("%+v %v", got, err)
			}
			b, err := json.Marshal(got[0].V)
			if err != nil || string(b) != tc.want {
				t.Fatalf("%s %v", b, err)
			}
		})
	}
}
