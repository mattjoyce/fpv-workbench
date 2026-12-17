package radiolog

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

const head = "Date,Time,1RSS(dBm),2RSS(dBm),RQly(%),RSNR(dB),TPWR(mW),TRSS(dBm),TQly(%),RxBt(V),Curr(A),Capa(mAh),FM,Rud,CH1(us),CH2(us),CH3(us),CH4(us),CH5(us),TxBat(V),TSNR(dB),RFMD\n"

const body = `2026-01-02,10:00:00.100,-50,0,100,12,50,-32,99,4.2,0.0,1,"AIR*",0,1500,1501,996,1500,2012,8.0,8,7
2026-01-02,10:00:00.200,-51,0,98,11,50,-33,97,4.15,1.5,3,"AIR",0,1500,1502,1200,1500,2012,8.0,8,7
2026-01-02,10:00:00.300,-52,0,,10,100,-34,96,4.1,16.9,9,"AIR!",0,1500,1503,1400,1500,2012,7.9,-3,6
`

func col(t *testing.T, l traces.Log, name string) traces.Column {
	t.Helper()
	c, ok := l.Column(name)
	if !ok {
		t.Fatalf("no column %s", name)
	}
	return c
}

func TestParseTypedTraces(t *testing.T) {
	t.Parallel()
	l, err := Parse(strings.NewReader(head + body))
	if err != nil {
		t.Fatal(err)
	}
	if l.Rows != 3 || l.DurationUs != 200_000 || l.Index != 1 {
		t.Fatalf("rows %d, duration %d", l.Rows, l.DurationUs)
	}
	time := col(t, l, "time_ms").Data
	if time[1]-time[0] != 100 {
		t.Fatalf("time %v", time)
	}
	if !slices.Equal(col(t, l, "stick_throttle").Data, []int64{996, 1200, 1400}) {
		t.Fatal("throttle")
	}
	if got := col(t, l, "rqly").Data; got[0] != 100 || got[2] != traces.Missing {
		t.Fatalf("an empty cell should be missing: %v", got)
	}
	if got := col(t, l, "tsnr"); got.Unit != "dB" || !slices.Equal(got.Data, []int64{8, 8, -3}) {
		t.Fatal(got)
	}
	if got := col(t, l, "rfmd"); !slices.Equal(got.Data, []int64{7, 7, 6}) {
		t.Fatal(got)
	}
	fm := col(t, l, "fm")
	if !slices.Equal(fm.Strings, []string{"AIR*", "AIR", "AIR!"}) || !slices.Equal(fm.Data, []int64{0, 1, 2}) {
		t.Fatalf("fm %+v", fm)
	}
	for _, name := range []string{"rss1", "tqly", "tpwr", "stick_roll", "stick_pitch", "stick_yaw", "tsnr", "rfmd"} {
		col(t, l, name)
	}
	if l.Info["start"] != "2026-01-02T10:00:00.100" || l.Info["end"] != "2026-01-02T10:00:00.300" || l.Info["flight_modes"] != "AIR,AIR!,AIR*" {
		t.Fatalf("info %v", l.Info)
	}
	if len(l.Notes) != 1 || !strings.Contains(l.Notes[0], "unreadable cells") {
		t.Fatalf("notes %v", l.Notes)
	}
}

func TestMissingSensorsAreNoted(t *testing.T) {
	t.Parallel()
	l, err := Parse(strings.NewReader("Date,Time,FM,CH3(us)\n2026-01-02,10:00:00.100,AIR,1000\n2026-01-02,10:00:01.100,AIR,1100\n"))
	if err != nil {
		t.Fatal(err)
	}
	if l.DurationUs != 1_000_000 || len(l.Notes) != 1 || !strings.Contains(l.Notes[0], "1RSS(dBm)") {
		t.Fatalf("%+v", l)
	}
	if _, ok := l.Column("rss1"); ok {
		t.Fatal("a column that is not in the file was made up")
	}
}

func TestByteOrderMarkAndShortRows(t *testing.T) {
	t.Parallel()
	in := "\xef\xbb\xbf" + head + body + "2026-01-02,10:00:00.4\n"
	l, err := Parse(strings.NewReader(in))
	if err != nil || l.Rows != 3 || !slices.Contains(l.Notes, "1 unreadable rows skipped") {
		t.Fatalf("%v %+v", err, l)
	}
}

func TestRefusesWhatIsNotARadioLog(t *testing.T) {
	t.Parallel()
	if _, err := Parse(strings.NewReader("a,b\n1,2\n")); !errors.Is(err, ErrNotRadioLog) {
		t.Errorf("a table without Date and Time: %v", err)
	}
	if _, err := Parse(strings.NewReader("")); err == nil {
		t.Error("empty file accepted")
	}
	if _, err := Parse(strings.NewReader(head)); err == nil {
		t.Error("a file with no rows accepted")
	}
	if _, err := Parse(strings.NewReader(head + "garbage,row,x,x,x,x,x,x,x,x,x,x,x,x\n")); err == nil {
		t.Error("a file with no readable row accepted")
	}
}
