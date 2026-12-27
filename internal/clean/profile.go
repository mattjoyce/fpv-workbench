package clean

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/grade"
)

// Profile is a named, serializable bundle of cleaner and colour-grade settings.
type Profile struct {
	ID          string     `json:"id"`
	Label       string     `json:"label"`
	Description string     `json:"description,omitempty"`
	Mode        string     `json:"mode"`
	Grid        int        `json:"grid"`
	LumaLo      float32    `json:"luma_lo"`
	LumaHi      float32    `json:"luma_hi"`
	OSDRestore  bool       `json:"osd_restore"`
	TiltDeg     float64    `json:"tilt_deg"`
	FocalPx     float64    `json:"focal_px"`
	Grade       grade.Spec `json:"grade"`
}

var profileIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// DefaultProfileValues returns the settled cleaner defaults with neutral grading.
func DefaultProfileValues() Profile {
	d := DefaultConfig()
	return Profile{
		Mode:       d.Mode,
		Grid:       d.Grid,
		LumaLo:     d.LumaLo,
		LumaHi:     d.LumaHi,
		OSDRestore: d.OSDRestore,
		TiltDeg:    d.TiltDeg,
		FocalPx:    d.FocalPx,
		Grade:      grade.Spec{Saturation: 1},
	}
}

// Builtins returns the canonical built-in profiles, one for each grade preset.
func Builtins() []Profile {
	ids := grade.IDs()
	out := make([]Profile, 0, len(ids))
	for _, id := range ids {
		spec, err := grade.Lookup(id)
		if err != nil {
			continue
		}
		p := DefaultProfileValues()
		p.ID = spec.ID
		p.Label = spec.Label
		p.Description = spec.Description
		p.Grade = spec
		out = append(out, p)
	}
	return out
}

// Validate checks that a profile's ID, cleaner settings and grade recipe are valid.
func (p Profile) Validate() error {
	if !profileIDPattern.MatchString(p.ID) || strings.HasSuffix(p.ID, ".") || p.ID == "original" {
		return fmt.Errorf("invalid profile id %q (lowercase letters, digits, ., _, -; cannot be 'original')", p.ID)
	}
	if p.Mode != "full" && p.Mode != "stageA" {
		return fmt.Errorf("profile %q: invalid mode %q (expected full or stageA)", p.ID, p.Mode)
	}
	if p.FocalPx <= 0 || math.IsNaN(p.FocalPx) || math.IsInf(p.FocalPx, 0) {
		return fmt.Errorf("profile %q: invalid focal_px %.3f (must be > 0)", p.ID, p.FocalPx)
	}
	if p.Grid < 0 || p.Grid > 128 {
		return fmt.Errorf("profile %q: invalid grid %d (must be in [0, 128])", p.ID, p.Grid)
	}
	if !finite(float64(p.LumaLo)) || !finite(float64(p.LumaHi)) || p.LumaLo < 0 || p.LumaHi <= p.LumaLo {
		return fmt.Errorf("profile %q: invalid luma thresholds %.2f..%.2f", p.ID, p.LumaLo, p.LumaHi)
	}
	if !finite(p.TiltDeg) {
		return fmt.Errorf("profile %q: tilt_deg must be finite", p.ID)
	}
	if err := p.Grade.Validate(); err != nil {
		return fmt.Errorf("profile %q: %w", p.ID, err)
	}
	return nil
}

// canonicalSettings holds only pixel-affecting settings so display metadata
// (label, description) does not invalidate cached videos.
type canonicalSettings struct {
	Mode       string               `json:"mode"`
	Grid       int                  `json:"grid"`
	LumaLo     float32              `json:"luma_lo"`
	LumaHi     float32              `json:"luma_hi"`
	OSDRestore bool                 `json:"osd_restore"`
	TiltDeg    float64              `json:"tilt_deg"`
	FocalPx    float64              `json:"focal_px"`
	Grade      canonicalGradeRecipe `json:"grade"`
}

type canonicalGradeRecipe struct {
	Gamma      float64              `json:"gamma"`
	Contrast   float64              `json:"contrast"`
	Brightness float64              `json:"brightness"`
	Points     []grade.ControlPoint `json:"points,omitempty"`
	Saturation float64              `json:"saturation"`
	Warmth     float64              `json:"warmth"`
	Tint       float64              `json:"tint"`
	Sharpen    float64              `json:"sharpen"`
}

// SettingsDigest returns the deterministic 64-hex SHA256 of the profile's
// output-affecting settings.
func (p Profile) SettingsDigest() string {
	c := canonicalSettings{
		Mode:       p.Mode,
		Grid:       p.Grid,
		LumaLo:     p.LumaLo,
		LumaHi:     p.LumaHi,
		OSDRestore: p.OSDRestore,
		TiltDeg:    p.TiltDeg,
		FocalPx:    p.FocalPx,
		Grade: canonicalGradeRecipe{
			Gamma:      p.Grade.Gamma,
			Contrast:   p.Grade.Contrast,
			Brightness: p.Grade.Brightness,
			Points:     p.Grade.Points,
			Saturation: p.Grade.Saturation,
			Warmth:     p.Grade.Warmth,
			Tint:       p.Grade.Tint,
			Sharpen:    p.Grade.Sharpen,
		},
	}
	b, _ := json.Marshal(c)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ToConfig turns a validated profile and execution bounds into a Config.
func (p Profile) ToConfig(encoder string, workers int, timeout time.Duration) (Config, error) {
	if err := p.Validate(); err != nil {
		return Config{}, err
	}
	d := DefaultConfig()
	if encoder == "" {
		encoder = d.Encoder
	}
	if workers <= 0 {
		workers = d.Workers
	}
	if timeout <= 0 {
		timeout = d.Timeout
	}
	g := p.Grade
	if g.ID == "" {
		g.ID = p.ID
	}
	if g.Label == "" {
		g.Label = p.Label
	}
	gradeJSON, err := json.Marshal(g)
	if err != nil {
		return Config{}, err
	}
	cfg := Config{
		Mode:       p.Mode,
		TiltDeg:    p.TiltDeg,
		FocalPx:    p.FocalPx,
		Workers:    workers,
		Encoder:    encoder,
		Timeout:    timeout,
		Grid:       p.Grid,
		LumaLo:     p.LumaLo,
		LumaHi:     p.LumaHi,
		Grade:      string(gradeJSON),
		OSDRestore: p.OSDRestore,
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// LoadProfiles returns built-in profiles merged with any *.json files in dir.
// A blank or nonexistent dir returns built-ins without error.
func LoadProfiles(dir string) ([]Profile, error) {
	list := Builtins()
	if strings.TrimSpace(dir) == "" {
		return list, nil
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return list, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read profiles dir %s: %w", dir, err)
	}
	byID := make(map[string]int, len(list))
	for i, p := range list {
		byID[p.ID] = i
	}
	var custom []Profile
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			continue
		}
		p, err := readProfileFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		if idx, ok := byID[p.ID]; ok {
			list[idx] = p
		} else {
			custom = append(custom, p)
		}
	}
	slices.SortFunc(custom, func(a, b Profile) int { return strings.Compare(a.ID, b.ID) })
	return append(list, custom...), nil
}

// ResolveProfile loads a profile by ID (from built-ins and profilesDir) or from @path.json.
func ResolveProfile(spec, profilesDir string) (Profile, error) {
	s := strings.TrimSpace(spec)
	if s == "" {
		s = "none"
	}
	if strings.HasPrefix(s, "@") {
		return readProfileFile(s[1:])
	}
	profiles, err := LoadProfiles(profilesDir)
	if err != nil {
		return Profile{}, err
	}
	for _, p := range profiles {
		if p.ID == s {
			return p, nil
		}
	}
	ids := make([]string, len(profiles))
	for i, p := range profiles {
		ids[i] = p.ID
	}
	return Profile{}, fmt.Errorf("unknown cleaner profile %q (available: %s)", s, strings.Join(ids, ", "))
}

// SaveProfile writes a validated profile atomically as <dir>/<id>.json.
func SaveProfile(dir string, p Profile) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", errors.New("profiles_dir is not configured")
	}
	if p.Label == "" {
		p.Label = p.ID
	}
	if err := p.Validate(); err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return "", err
	}
	b = append(b, '\n')
	dst := filepath.Join(dir, p.ID+".json")
	if err := writeFileAtomic(dst, b); err != nil {
		return "", err
	}
	return dst, nil
}

func readProfileFile(path string) (Profile, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // User-selected or profiles_dir profile file.
	if err != nil {
		return Profile{}, fmt.Errorf("read profile %s: %w", path, err)
	}
	p := DefaultProfileValues()
	if err := json.Unmarshal(raw, &p); err != nil {
		return Profile{}, fmt.Errorf("parse profile %s: %w", path, err)
	}
	if p.ID == "" {
		stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		p.ID = strings.ToLower(stem)
	}
	if p.Label == "" {
		p.Label = p.ID
	}
	if p.Grade.ID == "" {
		p.Grade.ID = p.ID
	}
	if p.Grade.Label == "" {
		p.Grade.Label = p.Label
	}
	if err := p.Validate(); err != nil {
		return Profile{}, fmt.Errorf("%s: %w", path, err)
	}
	return p, nil
}
