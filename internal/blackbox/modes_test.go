package blackbox

import (
	"slices"
	"testing"
)

func TestClassifyOn2026Alpha(t *testing.T) {
	t.Parallel()
	table, ok := ModeTable("Betaflight 2026.6.0-alpha")
	if !ok {
		t.Fatal("the table for the firmware that needs it is missing")
	}
	for _, tc := range []struct {
		label    string
		want     int
		unmapped []string
	}{
		{"0", Disarmed, nil},
		{"", Disarmed, nil},
		// Bit 0 is ARM on this firmware, though the decoder prints it ANGLE_MODE.
		{"ANGLE_MODE", Acro, nil},
		{"ANGLE_MODE|HORIZON_MODE", Angle, nil},
		{"ANGLE_MODE|MAG", Horizon, nil},
		{"ANGLE_MODE|MAG_MODE", Horizon, nil},
		{"ANGLE_MODE|HORIZON_MODE|MAG", Angle, nil},
		// Without the arm bit nothing is flying, whatever else is set.
		{"HORIZON_MODE", Disarmed, nil},
		{"MAG", Disarmed, nil},
		{"ANGLE_MODE|BARO", Acro, []string{"BARO"}},
		{" ANGLE_MODE | HORIZON_MODE ", Angle, nil},
	} {
		got, unmapped := Classify(table, tc.label)
		if got != tc.want || !slices.Equal(unmapped, tc.unmapped) {
			t.Errorf("%q: got %s %v, want %s %v", tc.label, ModeNames[got], unmapped, ModeNames[tc.want], tc.unmapped)
		}
	}
}

// A firmware that is not in the table is reported, not guessed. The decoder's
// own labels are not a safe default: on 2026.6 alpha they are one bit off.
func TestUnknownFirmwareHasNoTable(t *testing.T) {
	t.Parallel()
	for _, fw := range []string{"", "Betaflight 4.5.1", "Betaflight 2026.6.0", "betaflight 2026.6.0-alpha", "INAV 2026.6.0-alpha"} {
		if _, ok := ModeTable(fw); ok {
			t.Errorf("%q has a table", fw)
		}
	}
	if got := ModeFirmwares(); !slices.Equal(got, []string{"Betaflight 2026.6.0-alpha"}) {
		t.Fatalf("tables for %v", got)
	}
}

func TestEveryTableNamesArm(t *testing.T) {
	t.Parallel()
	for fw, table := range modeTables {
		var arm bool
		for _, name := range table {
			arm = arm || name == trueArm
		}
		if !arm {
			t.Errorf("%s: no decoder label maps to ARM, so no frame could be armed", fw)
		}
	}
}
