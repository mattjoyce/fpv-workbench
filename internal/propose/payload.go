package propose

import (
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/wire"
)

// The payload types are the fields of the Anam types the workbench sends.
// A payload holds no float: every number is a wire.Num, spelled once as Python's
// repr of the value rounded to its scale (review 3.3 H1 and Q1, Matt, 2026-12-13), and a
// test fails on any float32 or float64 reachable from these types. A field that
// is empty is left out, as anam_measure.py's clean() did, since the schemas are
// closed and an empty field is refused.

// Source is the Anam source of every type the workbench sends in this rung. The
// token that writes it is `analysis`, and anam_measure.py wrote the blackbox,
// radio and recording types under it too. Read live: all 130 facets of the four
// types carry this source.
const Source = "fpv-analysis"

// The Anam types.
const (
	TypeBlackbox     = "activity.flight.betaflight"
	TypeRadio        = "activity.flight.edgetx"
	TypeRecording    = "media.recording"
	TypePlacement    = "analysis.placement"
	TypeVideoQuality = "media.video-quality"
)

// Types lists what the workbench sends, in the order a file lists them.
var Types = []string{TypeRadio, TypeBlackbox, TypeRecording, TypePlacement, TypeVideoQuality}

// FileRef names an evidence file by its bytes.
type FileRef struct {
	Path   string   `json:"path"`
	SHA256 string   `json:"sha256"`
	Bytes  wire.Num `json:"bytes,omitzero"`
	Name   string   `json:"name,omitempty"`
}

// Timing says how a time is known, and between which bounds it must lie.
type Timing struct {
	Basis    string `json:"basis"`
	Earliest string `json:"earliest,omitempty"`
	Latest   string `json:"latest,omitempty"`
	Note     string `json:"note,omitempty"`
}

// Blackbox is an activity.flight.betaflight payload.
type Blackbox struct {
	ID          string      `json:"id"`
	File        FileRef     `json:"file"`
	LogIndex    wire.Num    `json:"log_index"`
	At          string      `json:"at"`
	Timing      Timing      `json:"timing"`
	Complete    *bool       `json:"complete,omitempty"`
	Firmware    *Firmware   `json:"firmware,omitempty"`
	CraftName   string      `json:"craft_name,omitempty"`
	Decoder     *Decoder    `json:"decoder,omitempty"`
	LogRateHz   wire.Num    `json:"log_rate_hz,omitzero"`
	DurationS   wire.Num    `json:"duration_s"`
	Frames      wire.Num    `json:"frames,omitzero"`
	FlightModes []string    `json:"flight_modes,omitempty"`
	Battery     *BoxBattery `json:"battery,omitempty"`
	Control     *BoxControl `json:"control,omitempty"`
	Motion      *BoxMotion  `json:"motion,omitempty"`
	Link        *BoxLink    `json:"link,omitempty"`
	Note        string      `json:"note,omitempty"`
}

// Firmware is what the log header says of the firmware.
type Firmware struct {
	Version  string `json:"version,omitempty"`
	Revision string `json:"revision,omitempty"`
	Date     string `json:"date,omitempty"`
	Board    string `json:"board,omitempty"`
}

// Decoder says how the log was decoded.
type Decoder struct {
	Tool    string `json:"tool"`
	Version string `json:"version,omitempty"`
	Args    string `json:"args,omitempty"`
}

// BoxBattery is the pack as the log saw it.
type BoxBattery struct {
	Cells          wire.Num `json:"cells,omitzero"`
	VbatStartV     wire.Num `json:"vbat_start_v,omitzero"`
	VbatEndV       wire.Num `json:"vbat_end_v,omitzero"`
	VbatMinV       wire.Num `json:"vbat_min_v,omitzero"`
	SecondsBelow33 wire.Num `json:"seconds_below_3v3,omitzero"`
	CurrentMeanA   wire.Num `json:"current_mean_a,omitzero"`
	CurrentMaxA    wire.Num `json:"current_max_a,omitzero"`
	MahFC          wire.Num `json:"mah_fc,omitzero"`
	MahIntegrated  wire.Num `json:"mah_integrated,omitzero"`
}

// BoxControl is the throttle.
type BoxControl struct {
	ThrottleMeanPct wire.Num `json:"throttle_mean_pct,omitzero"`
	ThrottleMaxPct  wire.Num `json:"throttle_max_pct,omitzero"`
}

// BoxMotion is the craft's movement.
type BoxMotion struct {
	GyroMaxDps wire.Num `json:"gyro_max_dps,omitzero"`
	AccelPeakG wire.Num `json:"accel_peak_g,omitzero"`
}

// BoxLink is the receiver's view of the link.
type BoxLink struct {
	FailsafeS wire.Num `json:"failsafe_s,omitzero"`
}

// Radio is an activity.flight.edgetx payload.
type Radio struct {
	ID          string        `json:"id"`
	File        FileRef       `json:"file"`
	At          string        `json:"at"`
	EndedAt     string        `json:"ended_at,omitempty"`
	SourceTime  SourceTime    `json:"source_time"`
	Context     string        `json:"context"`
	Model       string        `json:"model,omitempty"`
	Rows        wire.Num      `json:"rows"`
	IntervalS   wire.Num      `json:"interval_s,omitzero"`
	DurationS   wire.Num      `json:"duration_s,omitzero"`
	Sensors     []string      `json:"sensors,omitempty"`
	Link        *RadioLink    `json:"link,omitempty"`
	Battery     *RadioBattery `json:"battery,omitempty"`
	FlightModes []string      `json:"flight_modes,omitempty"`
	Note        string        `json:"note,omitempty"`
}

// SourceTime is the first row's time as the radio wrote it.
type SourceTime struct {
	Value string `json:"value"`
	Zone  string `json:"zone"`
	Basis string `json:"basis"`
}

// RadioLink summarises the link sensors.
type RadioLink struct {
	RSSI1MinDbm         wire.Num `json:"rssi_1_min_dbm,omitzero"`
	RSSI1MeanDbm        wire.Num `json:"rssi_1_mean_dbm,omitzero"`
	LinkQualityMinPct   wire.Num `json:"link_quality_min_pct,omitzero"`
	LinkQualityMeanPct  wire.Num `json:"link_quality_mean_pct,omitzero"`
	SNRMinDB            wire.Num `json:"snr_min_db,omitzero"`
	TxPowerMaxMw        wire.Num `json:"tx_power_max_mw,omitzero"`
	DownlinkRSSIMinDbm  wire.Num `json:"downlink_rssi_min_dbm,omitzero"`
	DownlinkQualityMinP wire.Num `json:"downlink_quality_min_pct,omitzero"`
}

// RadioBattery summarises the battery sensors.
type RadioBattery struct {
	RxBattStartV wire.Num `json:"rx_batt_start_v,omitzero"`
	RxBattMinV   wire.Num `json:"rx_batt_min_v,omitzero"`
	RxBattEndV   wire.Num `json:"rx_batt_end_v,omitzero"`
	CurrentMaxA  wire.Num `json:"current_max_a,omitzero"`
	CapacityMah  wire.Num `json:"capacity_mah,omitzero"`
	TxBattV      wire.Num `json:"tx_batt_v,omitzero"`
}

// Recording is a media.recording payload.
type Recording struct {
	ID              string    `json:"id"`
	Path            string    `json:"path"`
	SHA256          string    `json:"sha256"`
	Bytes           wire.Num  `json:"bytes,omitzero"`
	At              string    `json:"at"`
	Timing          Timing    `json:"timing"`
	Kind            string    `json:"kind"`
	Device          string    `json:"device,omitempty"`
	DeviceTimestamp string    `json:"device_timestamp,omitempty"`
	SessionID       string    `json:"session_id,omitempty"`
	DurationS       wire.Num  `json:"duration_s,omitzero"`
	Container       string    `json:"container,omitempty"`
	Video           *RecVideo `json:"video,omitempty"`
	Audio           *RecAudio `json:"audio,omitempty"`
	Note            string    `json:"note,omitempty"`
}

// RecVideo is the picture stream.
type RecVideo struct {
	Codec  string   `json:"codec,omitempty"`
	Width  wire.Num `json:"width,omitzero"`
	Height wire.Num `json:"height,omitzero"`
	FPS    wire.Num `json:"fps,omitzero"`
}

// RecAudio is the sound stream.
type RecAudio struct {
	Codec        string   `json:"codec,omitempty"`
	SampleRateHz wire.Num `json:"sample_rate_hz,omitzero"`
	Channels     wire.Num `json:"channels,omitzero"`
}

// Ref names an evidence fact by Anam source, type and payload id.
type Ref struct {
	Source string `json:"source"`
	Type   string `json:"type"`
	ID     string `json:"id"`
}

// Placement is an analysis.placement payload, of version 1 or 2. The last three
// numbers are version 2's: a payload that sets none of them is a version 1 payload
// and a valid version 2 one, so the log placements Anam holds stay what they are.
type Placement struct {
	ID            string   `json:"id"`
	SessionAt     string   `json:"session_at"`
	Target        Ref      `json:"target"`
	Reference     Ref      `json:"reference"`
	Method        string   `json:"method"`
	Status        string   `json:"status"`
	OffsetMs      wire.Num `json:"offset_ms,omitzero"`
	UncertaintyMs wire.Num `json:"uncertainty_ms,omitzero"`
	Correlation   wire.Num `json:"correlation,omitzero"`
	ResidualUs    wire.Num `json:"residual_us,omitzero"`
	Reason        string   `json:"reason,omitempty"`
	// ResidualPx is a clip placement's picture residual. SticksResidualUs is the
	// sticks fit's residual, which no log placement sends yet (see placement).
	// RatePPM is a clip's clock rate against its log's, in parts per million above
	// one. A reader must understand all three (the definition's must_understand).
	ResidualPx       wire.Num `json:"residual_px,omitzero"`
	SticksResidualUs wire.Num `json:"sticks_residual_us,omitzero"`
	RatePPM          wire.Num `json:"rate_ppm,omitzero"`
}

// ClipPlacementVersion is the version of analysis.placement that has a field for
// a clip's clock rate, and the one clip placements are written under. A live
// definition of version 1 has no such field, and a later one is a shape this
// code has not been written for, so under either they are reported and not written.
const ClipPlacementVersion = 2

// The statuses of a placement.
const (
	StatusPlaced   = "placed"
	StatusUnplaced = "unplaced"
)

// stamp is the one spelling of a time: RFC 3339 with exactly three fraction
// digits and the session's offset, as the radio logs on Anam already have
// ("05:37:33.450+11:00"). The blackbox and recording times were hand-spelled
// there (".43", ".9") and change spelling once.
func stamp(ms int64, offset string) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000") + offset
}
