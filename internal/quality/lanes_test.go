package quality

import (
	"encoding/json"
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
		bad        bool
	}{
		{"empty", traces.KindRadio, nil, false},
		{"absent column", traces.KindRadio, []traces.Column{{Name: "time_ms", Data: []int64{0}}}, false},
		{"unknown kind", "video", nil, true},
		{"decreasing clock", traces.KindRadio, []traces.Column{{Name: "time_ms", Data: []int64{10, 0}}}, true},
		{"overflow", traces.KindRadio, []traces.Column{{Name: "time_ms", Data: []int64{-1, math.MaxInt64}}}, true},
		{"huge gap", traces.KindRadio, []traces.Column{{Name: "time_ms", Data: []int64{0, 1 << 62}}}, true},
		{"short column", traces.KindRadio, []traces.Column{{Name: "time_ms", Data: []int64{0}}, {Name: "rqly"}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := Bin(tc.kind, traces.Log{Columns: tc.columns})
			if (err != nil) != tc.bad {
				t.Fatalf("lanes %v error %v", got, err)
			}
			if !tc.bad && (got == nil || len(got) != 0) {
				t.Fatalf("empty lanes %v", got)
			}
		})
	}
}
