// Package config loads machine settings and checks local dependencies.
package config

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/mattjoyce/ashlar"
	"github.com/mattjoyce/ashlar/schema"
	"github.com/mattjoyce/ashlar/yamlconfig"
)

//go:embed config.schema.json
var schemaBytes []byte

// Keys lists the supported machine settings in report order.
func Keys() []string {
	return []string{"data_root", "anam_url", "token_file", "cache_dir", "listen_address", "anam_refresh", "job_timeout", "worker_restarts", "worker_restart_window", "blackbox_decode", "blackbox_decode_label", "ffmpeg", "ffprobe", "profiles_dir", "jobs_token_file", "clean_encoder", "sha256_dir", "queue_url", "queue_token_file"}
}

// defaults are the values used when no layer sets a key. A tool name without a
// directory is looked up on PATH.
var defaults = map[string]string{
	"listen_address": "tailnet:8810", "anam_refresh": "20s",
	"job_timeout": "10m", "worker_restarts": "3", "worker_restart_window": "1m",
	"blackbox_decode": "blackbox_decode", "ffmpeg": "ffmpeg", "ffprobe": "ffprobe",
}

// Setting is one effective value as text, with the layer it came from.
type Setting struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Source string `json:"source"`
}

// Config is the validated machine configuration. File paths are absolute.
type Config struct {
	DataRoot            string
	AnamURL             string
	TokenFile           string
	CacheDir            string
	ListenAddress       string
	AnamRefresh         time.Duration
	JobTimeout          time.Duration
	WorkerRestarts      int
	WorkerRestartWindow time.Duration
	// Tool paths are absolute, or a bare name that is looked up on PATH.
	BlackboxDecode string
	// BlackboxDecodeLabel is the label a blackbox fact names its decoder by, for
	// a binary that is not built from a checkout. Empty means the label is read
	// from the git checkout that holds the binary.
	BlackboxDecodeLabel string
	FFmpeg              string
	FFprobe             string
	// ProfilesDir is an optional directory of JSON cleaner profiles outside the data root.
	ProfilesDir string
	// JobsTokenFile is an optional bearer token file that enables the HTTP job API (/api/v2/jobs).
	JobsTokenFile string
	// CleanEncoder is the default video encoder for workbench clean ("x264" or "nvenc").
	CleanEncoder string
	// SHA256Dir is an optional directory of stat-validated SHA-256 sidecars outside the data root.
	SHA256Dir string
	// QueueURL is an optional base URL of an embedded or local Ductile queue API.
	QueueURL string
	// QueueTokenFile is an optional bearer token file for authenticating to QueueURL.
	QueueTokenFile string

	settings []Setting
}

// Settings lists every effective value with its source, in Keys order.
func (c Config) Settings() []Setting { return append([]Setting(nil), c.settings...) }

// Source names the layer that supplied key, or "" for an unknown key.
func (c Config) Source(key string) string {
	for _, s := range c.settings {
		if s.Key == key {
			return s.Source
		}
	}
	return ""
}

// secretRedactor hides anam_url in validation errors. The schema refuses a URL
// that carries a credential, and the error must not quote it back.
var secretRedactor = ashlar.CombineRedactors(ashlar.DefaultRedactor(), ashlar.RedactorFunc(func(ptr ashlar.Pointer, _ string) bool {
	return ptr == "/anam_url" || ptr == "/queue_url"
}))

// Dependencies are the settings that name what the workbench reads and runs,
// other than the cache: the data root, Anam and its token, and the tools. File
// paths are absolute.
type Dependencies struct {
	DataRoot       string
	AnamURL        string
	TokenFile      string
	BlackboxDecode string
	FFmpeg         string
	FFprobe        string
}

// Dependencies returns the settings that do not name the cache.
func (c Config) Dependencies() Dependencies {
	return Dependencies{c.DataRoot, c.AnamURL, c.TokenFile, c.BlackboxDecode, c.FFmpeg, c.FFprobe}
}

// ErrCacheUnproven means the cache could not be proved to lie outside the
// data root: the data root did not answer, or a call that compares them
// failed. Nothing may be written to the cache then.
var ErrCacheUnproven = errors.New("cache not proved to lie outside the data root")

// UnprovenCacheError is Load's error when every setting is valid but the cache
// could not be proved to lie outside the data root, because the data root did
// not answer or a filesystem call failed while they were compared. It matches
// ErrCacheUnproven, and ErrNotAnswering when that was the cause. It carries
// the settings that can still be probed and no cache path, so a caller cannot
// reach the cache, which might be inside the evidence, without the proof.
type UnprovenCacheError struct {
	// Dependencies are the valid settings other than the cache.
	Dependencies Dependencies
	// Settings lists every effective value with its source, for a report.
	Settings []Setting
	// Err says what did not answer or what failed.
	Err error
}

func (e *UnprovenCacheError) Error() string { return e.Err.Error() }

func (e *UnprovenCacheError) Unwrap() []error { return []error{ErrCacheUnproven, e.Err} }

// Load reads the machine config at path, layers environment settings and the
// flags (keyed by setting name) over it, validates the result and returns typed
// values. A relative file path written in the config file is relative to that
// file's directory. A relative path from an environment variable or a flag is
// relative to the working directory. On any error the Config is zero. When the
// cache cannot be proved to lie outside the data root, the error is an
// *UnprovenCacheError.
func Load(path string, flags map[string]string) (Config, error) {
	path, err := yamlconfig.ExpandPath(path)
	if err != nil {
		return Config{}, err
	}
	raw, err := bounded("config file", func() ([]byte, error) { return os.ReadFile(path) }) //nolint:gosec // The caller selects the machine config.
	if err != nil {
		return Config{}, err
	}
	root, err := yamlconfig.Read(path, raw)
	if err != nil {
		return Config{}, err
	}
	fragments := []yamlconfig.Fragment{{Path: path, Root: root, Raw: raw}}
	resolved, err := yamlconfig.ResolveFragments(context.Background(), fragments, options(flags))
	if err != nil {
		return Config{}, err
	}
	const uri = "urn:fpv-workbench:config"
	bundle := schema.NewBundle()
	if err := bundle.AddResource(uri, schemaBytes); err != nil {
		return Config{}, err
	}
	validator, err := bundle.Compile(uri)
	if err != nil {
		return Config{}, err
	}
	if err := validator.Validate(resolved.Root(), secretRedactor); err != nil {
		return Config{}, err
	}
	c, err := typed(resolved, path)
	if err != nil {
		return Config{}, err
	}
	if err := checkDirsLexical(c); err != nil {
		return Config{}, err
	}
	// Every command loads the config, so every command refuses a cache (or
	// profiles/sha256 dir) that only resolves into the data root: through a symlink, or by letter case.
	if _, err := bounded("data root", func() (struct{}, error) {
		return struct{}{}, checkDirsResolved(c)
	}); err != nil {
		var unknown containmentUnknown
		if errors.Is(err, ErrNotAnswering) || errors.As(err, &unknown) {
			// The settings are valid and only the comparison failed. All but the
			// cache come back in the error, so doctor can still probe Anam and the
			// tools. Every other caller stops on the error.
			return Config{}, &UnprovenCacheError{Dependencies: c.Dependencies(), Settings: c.Settings(), Err: err}
		}
		return Config{}, err
	}
	return c, nil
}

// statPath and openRoot are the calls that can hang on a dead mount. They are
// variables so that a test can make them hang.
var (
	statPath = os.Stat
	openRoot = os.OpenRoot
)

// containmentUnknown is a filesystem failure while cacheInData compared the
// cache with the data root. The answer is then unknown, which is not a pass.
type containmentUnknown struct{ error }

func (e containmentUnknown) Unwrap() error { return e.error }

// absent says a path is not there: it does not exist, or a part of it that
// should be a directory is not one.
func absent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// cacheInData refuses a cache directory that is the data root or lies below it,
// found by file identity and not by spelling. It walks up from the nearest
// existing ancestor of the cache directory, after symlinks are resolved, and
// compares each directory with the data root using os.SameFile. That sees a
// symlink into the data root, and a path that differs from it only in letter
// case on a case-insensitive disk. It creates nothing. A data root that is not
// there holds nothing, so there is nothing to be inside. Any other failure of
// a call it makes, such as EIO, leaves the answer unknown, and it fails closed
// with a containmentUnknown.
func cacheInData(cacheDir, dataRoot string) error { return dirInData("cache_dir", cacheDir, dataRoot) }

func dirInData(label, targetDir, dataRoot string) error {
	root, err := statPath(dataRoot)
	switch {
	case absent(err):
		return nil
	case err != nil:
		return containmentUnknown{fmt.Errorf("data root: %w", err)}
	}
	dir := filepath.Clean(targetDir)
	for {
		_, err := statPath(dir)
		if err == nil {
			break
		}
		if !absent(err) {
			return containmentUnknown{fmt.Errorf("%s: %w", label, err)}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return containmentUnknown{fmt.Errorf("%s: %w", label, err)}
	}
	dir = real
	for {
		info, err := statPath(dir)
		if err != nil {
			return containmentUnknown{fmt.Errorf("%s: %w", label, err)}
		}
		if os.SameFile(info, root) {
			return fmt.Errorf("%s %s is inside data_root %s (it resolves to %s); it must stay out of the evidence", label, targetDir, dataRoot, dir)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}

// typed reads every setting from the resolved tree, resolves file paths against
// the config file's directory and records where each value came from.
func typed(resolved yamlconfig.Resolved, path string) (Config, error) {
	safe := resolved.Sanitize(false)
	var c Config
	for _, key := range Keys() {
		ptr := ashlar.Pointer("/" + key)
		node := safe.At(ptr)
		value, ok := node.StringVal()
		if !ok {
			value, _ = node.NumberLexeme()
		}
		origin := resolved.Root().At(ptr).Provenance().Effective
		var err error
		switch {
		case key == "data_root" || key == "cache_dir" || key == "token_file",
			(key == "profiles_dir" || key == "jobs_token_file" || key == "sha256_dir" || key == "queue_token_file") && value != "",
			(key == "blackbox_decode" || key == "ffmpeg" || key == "ffprobe") && isPath(value):
			value, err = resolveFilePath(value, origin.Kind == ashlar.OriginFile, filepath.Dir(path))
			if err != nil {
				return Config{}, fmt.Errorf("%s: %w", key, err)
			}
		}
		c.settings = append(c.settings, Setting{key, value, origin.String()})
		if err := c.set(key, value); err != nil {
			return Config{}, err
		}
	}
	return c, nil
}

func (c *Config) set(key, value string) error {
	switch key {
	case "data_root":
		c.DataRoot = value
	case "anam_url":
		c.AnamURL = value
	case "token_file":
		c.TokenFile = value
	case "cache_dir":
		c.CacheDir = value
	case "listen_address":
		if err := validListen(value); err != nil {
			return fmt.Errorf("listen_address: %w", err)
		}
		c.ListenAddress = value
	case "blackbox_decode":
		c.BlackboxDecode = value
	case "blackbox_decode_label":
		if err := validDecoderLabel(value); err != nil {
			return fmt.Errorf("blackbox_decode_label: %w", err)
		}
		c.BlackboxDecodeLabel = value
	case "ffmpeg":
		c.FFmpeg = value
	case "ffprobe":
		c.FFprobe = value
	case "profiles_dir":
		c.ProfilesDir = value
	case "jobs_token_file":
		c.JobsTokenFile = value
	case "clean_encoder":
		c.CleanEncoder = value
	case "sha256_dir":
		c.SHA256Dir = value
	case "queue_url":
		c.QueueURL = strings.TrimRight(value, "/")
	case "queue_token_file":
		c.QueueTokenFile = value
	case "job_timeout", "worker_restart_window", "anam_refresh":
		return c.setDuration(key, value)
	case "worker_restarts":
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 {
			return errors.New("worker_restarts must be a nonnegative count")
		}
		c.WorkerRestarts = n
	}
	return nil
}

func (c *Config) setDuration(key, value string) error {
	d, err := time.ParseDuration(value)
	if err != nil || d <= 0 {
		return errors.New(key + " must be a positive duration")
	}
	switch key {
	case "job_timeout":
		c.JobTimeout = d
	case "anam_refresh":
		c.AnamRefresh = d
	default:
		c.WorkerRestartWindow = d
	}
	return nil
}

func checkDirsLexical(c Config) error {
	if within(c.DataRoot, c.CacheDir) {
		return fmt.Errorf("cache_dir %s is inside data_root %s; the cache is derived and must stay out of the evidence", c.CacheDir, c.DataRoot)
	}
	if c.ProfilesDir != "" && within(c.DataRoot, c.ProfilesDir) {
		return fmt.Errorf("profiles_dir %s is inside data_root %s; cleaner profiles must stay out of the evidence", c.ProfilesDir, c.DataRoot)
	}
	if c.SHA256Dir != "" && within(c.DataRoot, c.SHA256Dir) {
		return fmt.Errorf("sha256_dir %s is inside data_root %s; SHA-256 sidecars must stay out of the evidence", c.SHA256Dir, c.DataRoot)
	}
	return nil
}

func checkDirsResolved(c Config) error {
	if err := dirInData("cache_dir", c.CacheDir, c.DataRoot); err != nil {
		return err
	}
	if c.ProfilesDir != "" {
		if err := dirInData("profiles_dir", c.ProfilesDir, c.DataRoot); err != nil {
			return err
		}
	}
	if c.SHA256Dir != "" {
		if err := dirInData("sha256_dir", c.SHA256Dir, c.DataRoot); err != nil {
			return err
		}
	}
	return nil
}

// validDecoderLabel judges the label a blackbox fact names its decoder by: printable
// text of at most 64 bytes, since it goes into every blackbox fact. Empty is no label.
func validDecoderLabel(label string) error {
	if len(label) > 64 {
		return fmt.Errorf("at most 64 bytes, and this is %d", len(label))
	}
	for _, r := range label {
		if !unicode.IsPrint(r) {
			return errors.New("printable text only")
		}
	}
	return nil
}

// resolveFilePath makes a configured path absolute. A leading ~ is the home
// directory. Ashlar's RelativePaths would turn ~/x into <configdir>/~/x, so the
// tilde is handled here.
func resolveFilePath(value string, fromFile bool, configDir string) (string, error) {
	if strings.HasPrefix(value, "~") || filepath.IsAbs(value) || !fromFile {
		return yamlconfig.ExpandPath(value)
	}
	return filepath.Join(configDir, value), nil
}

// isPath reports whether a tool setting names a location rather than a program
// to find on PATH.
func isPath(value string) bool {
	return strings.HasPrefix(value, "~") || strings.ContainsAny(value, `/\`) || filepath.IsAbs(value)
}

// within reports whether path is dir or lies below it. Both must be absolute.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

func options(flags map[string]string) yamlconfig.ResolveOptions {
	opts := yamlconfig.ResolveOptions{Env: yamlconfig.EnvBinding{Bindings: make(map[ashlar.Pointer]string)}}
	token := ashlar.StringValue("~/.config/secrets/anam_fpv/reader.token", ashlar.Provenance{})
	opts.Defaults = []yamlconfig.Override{yamlconfig.DefaultSetting("/token_file", "token_file", token)}
	for k, v := range defaults {
		opts.Defaults = append(opts.Defaults, yamlconfig.DefaultSetting(ashlar.Pointer("/"+k), k, ashlar.StringValue(v, ashlar.Provenance{})))
	}
	for _, key := range Keys() {
		ptr := ashlar.Pointer("/" + key)
		opts.Env.Bindings[ptr] = "FPV_WORKBENCH_" + strings.ToUpper(key)
		if raw, ok := flags[key]; ok {
			val := ashlar.StringValue(raw, ashlar.Provenance{})
			opts.Explicit = append(opts.Explicit, yamlconfig.ExplicitSetting(ptr, "--"+strings.ReplaceAll(key, "_", "-"), val))
		}
	}
	return opts
}

// validListen checks the address has a host, or "tailnet", and a port, so
// config check refuses what serve could not listen on.
func validListen(value string) error {
	host, port, err := net.SplitHostPort(value)
	if err != nil {
		return errors.New(`must be host:port, such as "tailnet:8810"`)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return errors.New("port must be a number from 1 to 65535")
	}
	if host == "" {
		return errors.New(`needs a host, or "tailnet" for the machine's tailnet address`)
	}
	return nil
}
