// Package blackbox decodes Betaflight blackbox logs into typed traces.
package blackbox

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mattjoyce/fpv-workbench/internal/traces"
)

// ModeTableRevision belongs in the decode job's version. Change it whenever a
// table below changes, so cached traces are derived again.
const ModeTableRevision = 1

// Armed, angle and horizon are the true names the tables map to.
const (
	trueArm     = "ARM"
	trueAngle   = "ANGLE"
	trueHorizon = "HORIZON"
)

// The stored flight_mode values are indexes into ModeNames.
const (
	Disarmed = iota
	Acro
	Angle
	Horizon
)

// ModeNames lists the flight_mode strings in stored order.
var ModeNames = []string{"disarmed", "acro", "angle", "horizon"}

// modeTables remap the labels blackbox_decode prints for flightModeFlags to what
// the flags mean in a firmware. The decoder labels bits with an older layout.
// On Betaflight 2026.6.0-alpha, bit 0 is ARM, bit 1 is ANGLE and bit 2 is
// HORIZON, but the decoder prints them as ANGLE_MODE, HORIZON_MODE and MAG.
// Confirmed in the 12-12 session (lab notes, "Decoder notes"): roll setpoint
// follows the acro rate curve with a correlation of 0.9995 while the decoder
// said ANGLE_MODE alone, and the OSD showed AIR.
//
// The key is "<firmware type> <version>" from the log header. A firmware that
// is not here is reported, never guessed.
var modeTables = map[string]map[string]string{
	"Betaflight 2026.6.0-alpha": {
		"ANGLE_MODE":   trueArm,
		"HORIZON_MODE": trueAngle,
		"MAG":          trueHorizon,
		"MAG_MODE":     trueHorizon, // an older decoder spells the third label this way
	},
}

// ModeTable returns the remap for a firmware key, and whether it is known.
func ModeTable(firmware string) (map[string]string, bool) {
	t, ok := modeTables[firmware]
	return t, ok
}

// ModeFirmwares lists the firmware keys with a table, in order.
func ModeFirmwares() []string {
	keys := make([]string, 0, len(modeTables))
	for k := range modeTables {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// Classify gives the flight mode of one decoder flag label under a table, and
// the labels the table does not name. A label of "0" has no flags set. Angle
// wins over horizon, and both win over acro, as in the legacy measuring script.
func Classify(table map[string]string, label string) (mode int, unmapped []string) {
	armed, angle, horizon := false, false, false
	label = strings.TrimSpace(label)
	if label == "" || label == "0" {
		return Disarmed, nil
	}
	for part := range strings.SplitSeq(label, "|") {
		part = strings.TrimSpace(part)
		switch table[part] {
		case trueArm:
			armed = true
		case trueAngle:
			angle = true
		case trueHorizon:
			horizon = true
		default:
			unmapped = append(unmapped, part)
		}
	}
	switch {
	case !armed:
		return Disarmed, unmapped
	case angle:
		return Angle, unmapped
	case horizon:
		return Horizon, unmapped
	}
	return Acro, unmapped
}

// addModes derives the flight_mode column from the raw labels, or notes why it
// cannot. It also lists the armed modes seen, as the legacy script did, in the
// order angle, horizon, acro.
func addModes(l *traces.Log, firmware string, flagIdx int) {
	flags := l.Columns[flagIdx]
	table, ok := ModeTable(firmware)
	if !ok {
		what := "firmware " + firmware
		if firmware == "" {
			what = "an unreadable firmware"
		}
		l.Notes = append(l.Notes, fmt.Sprintf("%s is not in the mode table, so flight modes are not derived; the decoder labels are in flags_raw", what))
		return
	}
	modeOf := make([]int, len(flags.Strings))
	unmapped := map[string]bool{}
	for i, label := range flags.Strings {
		var u []string
		modeOf[i], u = Classify(table, label)
		for _, name := range u {
			unmapped[name] = true
		}
	}
	data := make([]int64, len(flags.Data))
	var seen [4]bool
	for i, v := range flags.Data {
		if v == traces.Missing {
			data[i] = traces.Missing
			continue
		}
		data[i] = int64(modeOf[v])
		seen[modeOf[v]] = true
	}
	var armed []string
	for _, m := range []int{Angle, Horizon, Acro} {
		if seen[m] {
			armed = append(armed, ModeNames[m])
		}
	}
	l.Columns = append(l.Columns, traces.Column{Name: "flight_mode", Type: traces.I32, Strings: ModeNames, Data: data})
	l.Info["flight_modes"] = strings.Join(armed, ",")
	if len(unmapped) > 0 {
		names := make([]string, 0, len(unmapped))
		for n := range unmapped {
			names = append(names, n)
		}
		slices.Sort(names)
		l.Notes = append(l.Notes, "decoder flag labels the mode table does not name: "+strings.Join(names, ", "))
	}
}
