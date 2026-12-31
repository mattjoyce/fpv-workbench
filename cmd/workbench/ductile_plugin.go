package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/clean"
	"github.com/mattjoyce/fpv-workbench/internal/config"
	"github.com/mattjoyce/fpv-workbench/internal/extract"
	"github.com/mattjoyce/fpv-workbench/internal/jobs"
	"github.com/mattjoyce/fpv-workbench/internal/resolver"
	"github.com/mattjoyce/fpv-workbench/internal/sha256sidecar"
	"github.com/mattjoyce/fpv-workbench/internal/video"
)

// ductileRequest mirrors Ductile protocol v2's stdin JSON envelope.
type ductileRequest struct {
	Protocol   int            `json:"protocol"`
	JobID      string         `json:"job_id"`
	Command    string         `json:"command"`
	Config     map[string]any `json:"config"`
	Payload    map[string]any `json:"payload"`
	DeadlineAt time.Time      `json:"deadline_at"`
}

type ductileLog struct {
	Level   string `json:"level"`
	Message string `json:"message"`
}

// ductileResponse mirrors Ductile protocol v2's stdout JSON envelope.
type ductileResponse struct {
	Status string       `json:"status"` // ok | error
	Error  string       `json:"error,omitempty"`
	Result string       `json:"result,omitempty"`
	Logs   []ductileLog `json:"logs,omitempty"`
}

// ductilePluginCommand runs workbench as a native Ductile protocol-v2 plugin
// reading one JSON request from stdin and writing one JSON response to stdout.
func ductilePluginCommand(ctx context.Context, stdin io.Reader, stdout io.Writer) error {
	raw, err := io.ReadAll(io.LimitReader(stdin, 4<<20))
	if err != nil {
		return writeDuctileResponse(stdout, ductileResponse{Status: "error", Error: "read stdin: " + err.Error()})
	}
	var req ductileRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return writeDuctileResponse(stdout, ductileResponse{Status: "error", Error: "decode protocol request: " + err.Error()})
	}
	if !req.DeadlineAt.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, req.DeadlineAt)
		defer cancel()
	}
	cfgPath := configPath()
	if p, ok := req.Config["config_path"].(string); ok && strings.TrimSpace(p) != "" {
		cfgPath = strings.TrimSpace(p)
	}
	resp := executeDuctileCommand(ctx, cfgPath, req)
	return writeDuctileResponse(stdout, resp)
}

func writeDuctileResponse(w io.Writer, resp ductileResponse) error {
	return json.NewEncoder(w).Encode(resp)
}

func executeDuctileCommand(ctx context.Context, cfgPath string, req ductileRequest) ductileResponse {
	switch req.Command {
	case "health":
		return runDuctileHealth(ctx, cfgPath)
	case "clean":
		return runDuctileClean(ctx, cfgPath, req.Payload)
	case "hash":
		return runDuctileHash(ctx, cfgPath, req.Payload)
	default:
		return ductileResponse{
			Status: "error",
			Error:  fmt.Sprintf("unsupported command %q", req.Command),
		}
	}
}

func runDuctileHealth(ctx context.Context, cfgPath string) ductileResponse {
	cfg, err := config.Load(cfgPath, nil)
	if err != nil {
		return ductileResponse{Status: "error", Error: "config: " + err.Error()}
	}
	store, err := jobs.Open(cfg.CacheDir)
	if err != nil {
		return ductileResponse{Status: "error", Error: "cache: " + err.Error()}
	}
	_ = store.Close()
	_, ver, err := video.Version(ctx, cfg.FFmpeg)
	if err != nil {
		return ductileResponse{Status: "error", Error: "ffmpeg: " + err.Error()}
	}
	msg := fmt.Sprintf("workbench ready (cache=%s, encoder=%s, ffmpeg=%s)", cfg.CacheDir, cfg.CleanEncoder, ver)
	return ductileResponse{
		Status: "ok",
		Result: msg,
		Logs:   []ductileLog{{Level: "info", Message: msg}},
	}
}

func runDuctileClean(ctx context.Context, cfgPath string, payload map[string]any) ductileResponse {
	sess := stringField(payload, "session")
	if sess == "" {
		return ductileResponse{Status: "error", Error: "payload.session is required"}
	}
	profile := stringField(payload, "profile")
	if profile == "" {
		profile = "none"
	}
	clipID := stringField(payload, "clip")
	encoder := stringField(payload, "encoder")

	cli := clean.DefaultConfig()
	setFlags := map[string]bool{}
	if encoder != "" {
		cli.Encoder = encoder
		setFlags["encoder"] = true
	}
	var outBuf, errBuf bytes.Buffer
	err := cleanSession(ctx, cfgPath, sess, profile, clipID, cli, setFlags, nil, &outBuf, &errBuf)
	logs := linesToDuctileLogs("info", outBuf.String())
	logs = append(logs, linesToDuctileLogs("info", errBuf.String())...)
	if err != nil {
		return ductileResponse{
			Status: "error",
			Error:  err.Error(),
			Result: summarizeCleanOutput(sess, profile, clipID, outBuf.String()),
			Logs:   logs,
		}
	}
	return ductileResponse{
		Status: "ok",
		Result: summarizeCleanOutput(sess, profile, clipID, outBuf.String()),
		Logs:   logs,
	}
}

func summarizeCleanOutput(session, profile, clipID, stdout string) string {
	var made, cached, failed int
	for _, line := range strings.Split(strings.TrimSpace(stdout), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch fields[1] {
		case "made":
			made++
		case "cached":
			cached++
		case "failed":
			failed++
		}
	}
	target := session
	if clipID != "" {
		target += " " + clipID
	}
	return fmt.Sprintf("clean %s [%s]: %d made, %d cached, %d failed", target, profile, made, cached, failed)
}

func runDuctileHash(ctx context.Context, cfgPath string, payload map[string]any) ductileResponse {
	sess := extract.SessionName(stringField(payload, "session"))
	if sess == "" || strings.Contains(sess, "/") || !resolver.ValidEvidencePath(sess) {
		return ductileResponse{Status: "error", Error: "valid payload.session is required"}
	}
	verify, _ := payload["verify"].(bool)
	cfg, err := config.Load(cfgPath, nil)
	if err != nil {
		return ductileResponse{Status: "error", Error: err.Error()}
	}
	rep, err := sha256sidecar.HashSession(ctx, cfg, sess, verify)
	if err != nil {
		return ductileResponse{Status: "error", Error: err.Error()}
	}
	summary := fmt.Sprintf("hash %s (verify=%t): %d total, %d cached, %d hashed, %d verified, %d mismatch, %d errors",
		sess, verify, rep.Summary.Total, rep.Summary.Cached, rep.Summary.Hashed, rep.Summary.Verified, rep.Summary.Mismatch, rep.Summary.Errors)
	logs := []ductileLog{{Level: "info", Message: summary}}
	if rep.Summary.Mismatch > 0 || rep.Summary.Errors > 0 {
		return ductileResponse{
			Status: "error",
			Error:  fmt.Sprintf("%d mismatch, %d errors", rep.Summary.Mismatch, rep.Summary.Errors),
			Result: summary,
			Logs:   logs,
		}
	}
	return ductileResponse{Status: "ok", Result: summary, Logs: logs}
}

func stringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, _ := m[key].(string)
	return strings.TrimSpace(v)
}

func linesToDuctileLogs(level, text string) []ductileLog {
	var logs []ductileLog
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		logs = append(logs, ductileLog{Level: level, Message: line})
	}
	return logs
}

// runDuctilePluginStdin bridges main's runContext to os.Stdin for the plugin subcommand.
func runDuctilePluginStdin(ctx context.Context, args []string, stdout io.Writer) error {
	if len(args) != 0 {
		return errors.New("usage: workbench ductile-plugin (reads protocol v2 JSON from stdin)")
	}
	return ductilePluginCommand(ctx, os.Stdin, stdout)
}
