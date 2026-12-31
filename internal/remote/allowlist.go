package remote

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"strings"
)

const (
	// JobSchema is the schema identifier for one job object.
	JobSchema = "workbench.job/1"
	// JobsListSchema is the schema identifier for GET /api/v2/jobs.
	JobsListSchema = "workbench.jobs/1"
)

// State is a remote job's lifecycle state.
type State string

// Remote job lifecycle states.
const (
	StateRunning   State = "running"
	StateSucceeded State = "succeeded"
	StateFailed    State = "failed"
	StateCanceled  State = "canceled"
)

// ErrInvalidRequest reports a disallowed command, flag, or argument.
var ErrInvalidRequest = errors.New("invalid job request")

// Request is the JSON payload accepted by POST /api/v2/jobs.
type Request struct {
	Command string   `json:"command"`
	Session string   `json:"session,omitempty"`
	Args    []string `json:"args,omitempty"`
}

// Job is the JSON representation of one remote job.
type Job struct {
	Schema     string          `json:"schema"`
	ID         string          `json:"id"`
	Command    string          `json:"command"`
	Session    string          `json:"session,omitempty"`
	Args       []string        `json:"args,omitempty"`
	State      State           `json:"state"`
	StartedAt  string          `json:"started_at"`
	FinishedAt string          `json:"finished_at,omitempty"`
	ExitCode   *int            `json:"exit_code,omitempty"`
	Log        string          `json:"log,omitempty"`
	Stdout     string          `json:"stdout,omitempty"`
	Report     json.RawMessage `json:"report,omitempty"`
	Error      string          `json:"error,omitempty"`
}

// Summary is the compact job entry returned by GET /api/v2/jobs.
type Summary struct {
	ID         string   `json:"id"`
	Command    string   `json:"command"`
	Session    string   `json:"session,omitempty"`
	Args       []string `json:"args,omitempty"`
	State      State    `json:"state"`
	StartedAt  string   `json:"started_at"`
	FinishedAt string   `json:"finished_at,omitempty"`
	ExitCode   *int     `json:"exit_code,omitempty"`
	Error      string   `json:"error,omitempty"`
}

// List is the JSON response of GET /api/v2/jobs.
type List struct {
	Schema string    `json:"schema"`
	Jobs   []Summary `json:"jobs"`
}

var (
	sessionPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	profilePattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	clipPattern      = regexp.MustCompile(`^(rec:)?[0-9a-f]{12}$`)
	explainIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:._-]{0,127}$`)
)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalidRequest}, args...)...)
}

func validSession(s string) error {
	if s == "" {
		return invalid("session name is required")
	}
	if !sessionPattern.MatchString(s) || strings.Contains(s, "..") {
		return invalid("invalid session name %q", s)
	}
	return nil
}

func validProfileID(s string) error {
	if !profilePattern.MatchString(s) || strings.Contains(s, "..") || strings.HasSuffix(s, ".") || s == "original" {
		return invalid("invalid cleaner profile id %q (file @paths are not allowed remotely)", s)
	}
	return nil
}

func validClipID(s string) error {
	if !clipPattern.MatchString(s) {
		return invalid("invalid clip id %q (expected rec:<12 hex digits>)", s)
	}
	return nil
}

func validExplainID(s string) error {
	if !explainIDPattern.MatchString(s) || strings.Contains(s, "..") {
		return invalid("invalid explain id %q", s)
	}
	return nil
}

// ParseCLI parses workbench CLI arguments (after --remote flags) into a
// validated, canonical Request.
func ParseCLI(args []string) (Request, error) {
	if len(args) == 0 {
		return Request{}, invalid("missing command")
	}
	cmd := args[0]
	if cmd == "--version" {
		cmd = "version"
	}
	req, _, err := BuildArgv(Request{Command: cmd, Args: args[1:]}, "")
	if err != nil {
		return Request{}, err
	}
	return req, nil
}

// Validate checks req against the remote command allow-list and returns its
// canonical form.
func Validate(req Request) (Request, error) {
	canon, _, err := BuildArgv(req, "")
	return canon, err
}

// BuildArgv validates req against the strict command and flag allow-list and
// returns its canonical Request and the exact argv slice to pass to the
// workbench executable. When configPath is non-empty, --config <configPath> is
// inserted for commands that read machine configuration.
func BuildArgv(req Request, configPath string) (Request, []string, error) {
	if len(req.Args) > 16 {
		return Request{}, nil, invalid("too many arguments")
	}
	switch req.Command {
	case "version":
		if req.Session != "" || len(req.Args) != 0 {
			return Request{}, nil, invalid("version takes no arguments")
		}
		return Request{Command: "version"}, []string{"version"}, nil

	case "doctor":
		return buildDoctor(req, configPath)

	case "status":
		return buildStatus(req, configPath)

	case "extract":
		return buildExtract(req, configPath)

	case "align", "events", "quality":
		return buildSessionOnly(req, configPath)

	case "propose":
		return buildPropose(req, configPath)

	case "remux":
		return buildRemux(req, configPath)

	case "hash":
		return buildHash(req, configPath)

	case "clean":
		return buildClean(req, configPath)

	case "explain":
		return buildExplain(req, configPath)

	case "cache":
		return buildCache(req, configPath)

	default:
		return Request{}, nil, invalid("command %q is not allowed remotely", req.Command)
	}
}

func appendConfig(argv []string, configPath string) []string {
	if configPath == "" {
		return argv
	}
	return append(argv, "--config", configPath)
}

// parseInterspersed parses flags and at most one positional argument, allowing
// flags before or after the positional argument (matching workbench CLI).
func parseInterspersed(fs *flag.FlagSet, args []string) (string, error) {
	var pos string
	rest := args
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			return "", invalid("%v", err)
		}
		if fs.NArg() == 0 {
			break
		}
		if pos != "" {
			return "", invalid("unexpected argument %q", fs.Arg(0))
		}
		pos, rest = fs.Arg(0), fs.Args()[1:]
	}
	return pos, nil
}

func resolveSession(reqSession, pos string) (string, error) {
	if reqSession != "" && pos != "" {
		return "", invalid("session specified twice")
	}
	s := reqSession
	if s == "" {
		s = pos
	}
	if err := validSession(s); err != nil {
		return "", err
	}
	return s, nil
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func buildDoctor(req Request, configPath string) (Request, []string, error) {
	if req.Session != "" {
		return Request{}, nil, invalid("doctor does not accept a session")
	}
	fs := newFlagSet("doctor")
	jsonOut := fs.Bool("json", false, "")
	if err := fs.Parse(req.Args); err != nil {
		return Request{}, nil, invalid("%v", err)
	}
	if fs.NArg() != 0 {
		return Request{}, nil, invalid("doctor takes no positional arguments")
	}
	var canonArgs []string
	argv := appendConfig([]string{"doctor"}, configPath)
	if *jsonOut {
		canonArgs = append(canonArgs, "--json")
		argv = append(argv, "--json")
	}
	return Request{Command: "doctor", Args: canonArgs}, argv, nil
}

func buildStatus(req Request, configPath string) (Request, []string, error) {
	fs := newFlagSet("status")
	jsonOut := fs.Bool("json", false, "")
	pos, err := parseInterspersed(fs, req.Args)
	if err != nil {
		return Request{}, nil, err
	}
	sess, err := resolveSession(req.Session, pos)
	if err != nil {
		return Request{}, nil, err
	}
	var canonArgs []string
	argv := appendConfig([]string{"status", sess}, configPath)
	if *jsonOut {
		canonArgs = append(canonArgs, "--json")
		argv = append(argv, "--json")
	}
	return Request{Command: "status", Session: sess, Args: canonArgs}, argv, nil
}

func buildExtract(req Request, configPath string) (Request, []string, error) {
	fs := newFlagSet("extract")
	noVideo := fs.Bool("no-video", false, "")
	noAudio := fs.Bool("no-audio", false, "")
	retry := fs.Bool("retry", false, "")
	pos, err := parseInterspersed(fs, req.Args)
	if err != nil {
		return Request{}, nil, err
	}
	sess, err := resolveSession(req.Session, pos)
	if err != nil {
		return Request{}, nil, err
	}
	var canonArgs []string
	argv := appendConfig([]string{"extract", sess}, configPath)
	if *noVideo {
		canonArgs = append(canonArgs, "--no-video")
		argv = append(argv, "--no-video")
	}
	if *noAudio {
		canonArgs = append(canonArgs, "--no-audio")
		argv = append(argv, "--no-audio")
	}
	if *retry {
		canonArgs = append(canonArgs, "--retry")
		argv = append(argv, "--retry")
	}
	return Request{Command: "extract", Session: sess, Args: canonArgs}, argv, nil
}

func buildSessionOnly(req Request, configPath string) (Request, []string, error) {
	fs := newFlagSet(req.Command)
	pos, err := parseInterspersed(fs, req.Args)
	if err != nil {
		return Request{}, nil, err
	}
	sess, err := resolveSession(req.Session, pos)
	if err != nil {
		return Request{}, nil, err
	}
	argv := appendConfig([]string{req.Command, sess}, configPath)
	return Request{Command: req.Command, Session: sess}, argv, nil
}

func buildPropose(req Request, configPath string) (Request, []string, error) {
	fs := newFlagSet("propose")
	dryRun := fs.Bool("dry-run", false, "")
	pos, err := parseInterspersed(fs, req.Args)
	if err != nil {
		return Request{}, nil, err
	}
	sess, err := resolveSession(req.Session, pos)
	if err != nil {
		return Request{}, nil, err
	}
	var canonArgs []string
	argv := appendConfig([]string{"propose", sess}, configPath)
	if *dryRun {
		canonArgs = append(canonArgs, "--dry-run")
		argv = append(argv, "--dry-run")
	}
	return Request{Command: "propose", Session: sess, Args: canonArgs}, argv, nil
}

func buildRemux(req Request, configPath string) (Request, []string, error) {
	fs := newFlagSet("remux")
	clip := fs.String("clip", "", "")
	pos, err := parseInterspersed(fs, req.Args)
	if err != nil {
		return Request{}, nil, err
	}
	sess, err := resolveSession(req.Session, pos)
	if err != nil {
		return Request{}, nil, err
	}
	var canonArgs []string
	argv := appendConfig([]string{"remux", sess}, configPath)
	if *clip != "" {
		if err := validClipID(*clip); err != nil {
			return Request{}, nil, err
		}
		canonArgs = append(canonArgs, "--clip", *clip)
		argv = append(argv, "--clip", *clip)
	}
	return Request{Command: "remux", Session: sess, Args: canonArgs}, argv, nil
}

func buildClean(req Request, configPath string) (Request, []string, error) {
	fs := newFlagSet("clean")
	listProfiles := fs.Bool("list-profiles", false, "")
	profile := fs.String("profile", "", "")
	clip := fs.String("clip", "", "")
	encoder := fs.String("encoder", "", "")
	pos, err := parseInterspersed(fs, req.Args)
	if err != nil {
		return Request{}, nil, err
	}
	if *listProfiles {
		if req.Session != "" || pos != "" || *profile != "" || *clip != "" || *encoder != "" {
			return Request{}, nil, invalid("clean --list-profiles takes no session or other flags")
		}
		argv := appendConfig([]string{"clean", "--list-profiles"}, configPath)
		return Request{Command: "clean", Args: []string{"--list-profiles"}}, argv, nil
	}
	sess, err := resolveSession(req.Session, pos)
	if err != nil {
		return Request{}, nil, err
	}
	var canonArgs []string
	argv := appendConfig([]string{"clean", sess}, configPath)
	if *profile != "" {
		if err := validProfileID(*profile); err != nil {
			return Request{}, nil, err
		}
		canonArgs = append(canonArgs, "--profile", *profile)
		argv = append(argv, "--profile", *profile)
	}
	if *clip != "" {
		if err := validClipID(*clip); err != nil {
			return Request{}, nil, err
		}
		canonArgs = append(canonArgs, "--clip", *clip)
		argv = append(argv, "--clip", *clip)
	}
	if *encoder != "" {
		if *encoder != "x264" && *encoder != "nvenc" {
			return Request{}, nil, invalid("invalid encoder %q (expected x264 or nvenc)", *encoder)
		}
		canonArgs = append(canonArgs, "--encoder", *encoder)
		argv = append(argv, "--encoder", *encoder)
	}
	return Request{Command: "clean", Session: sess, Args: canonArgs}, argv, nil
}

func buildExplain(req Request, configPath string) (Request, []string, error) {
	fs := newFlagSet("explain")
	sessFlag := fs.String("session", "", "")
	pos, err := parseInterspersed(fs, req.Args)
	if err != nil {
		return Request{}, nil, err
	}
	if pos == "" {
		return Request{}, nil, invalid("explain requires an id")
	}
	if err := validExplainID(pos); err != nil {
		return Request{}, nil, err
	}
	if req.Session != "" && *sessFlag != "" {
		return Request{}, nil, invalid("explain session specified twice")
	}
	sess := req.Session
	if sess == "" {
		sess = *sessFlag
	}
	canonArgs := []string{pos}
	argv := appendConfig([]string{"explain", pos}, configPath)
	if sess != "" {
		if err := validSession(sess); err != nil {
			return Request{}, nil, err
		}
		argv = append(argv, "--session", sess)
	}
	return Request{Command: "explain", Session: sess, Args: canonArgs}, argv, nil
}

func buildCache(req Request, configPath string) (Request, []string, error) {
	if req.Session != "" {
		return Request{}, nil, invalid("cache does not accept a session")
	}
	if len(req.Args) == 0 {
		return Request{}, nil, invalid("expected cache show or cache prune")
	}
	sub := req.Args[0]
	fs := newFlagSet("cache " + sub)
	switch sub {
	case "show":
		jsonOut := fs.Bool("json", false, "")
		if err := fs.Parse(req.Args[1:]); err != nil {
			return Request{}, nil, invalid("%v", err)
		}
		if fs.NArg() != 0 {
			return Request{}, nil, invalid("cache show takes no positional arguments")
		}
		canonArgs := []string{"show"}
		argv := appendConfig([]string{"cache", "show"}, configPath)
		if *jsonOut {
			canonArgs = append(canonArgs, "--json")
			argv = append(argv, "--json")
		}
		return Request{Command: "cache", Args: canonArgs}, argv, nil

	case "prune":
		all := fs.Bool("all", false, "")
		olderThan := fs.Duration("older-than", 0, "")
		if err := fs.Parse(req.Args[1:]); err != nil {
			return Request{}, nil, invalid("%v", err)
		}
		if fs.NArg() != 0 {
			return Request{}, nil, invalid("cache prune takes no positional arguments")
		}
		if *olderThan < 0 || (*all == (*olderThan > 0)) {
			return Request{}, nil, invalid("cache prune requires either --all or a positive --older-than duration")
		}
		canonArgs := []string{"prune"}
		argv := appendConfig([]string{"cache", "prune"}, configPath)
		if *all {
			canonArgs = append(canonArgs, "--all")
			argv = append(argv, "--all")
		} else {
			d := olderThan.String()
			canonArgs = append(canonArgs, "--older-than", d)
			argv = append(argv, "--older-than", d)
		}
		return Request{Command: "cache", Args: canonArgs}, argv, nil

	default:
		return Request{}, nil, invalid("expected cache show or cache prune")
	}
}

func buildHash(req Request, configPath string) (Request, []string, error) {
	fs := newFlagSet("hash")
	verify := fs.Bool("verify", false, "")
	pos, err := parseInterspersed(fs, req.Args)
	if err != nil {
		return Request{}, nil, err
	}
	sess, err := resolveSession(req.Session, pos)
	if err != nil {
		return Request{}, nil, err
	}
	var canonArgs []string
	argv := appendConfig([]string{"hash", sess}, configPath)
	if *verify {
		canonArgs = append(canonArgs, "--verify")
		argv = append(argv, "--verify")
	}
	return Request{Command: "hash", Session: sess, Args: canonArgs}, argv, nil
}
