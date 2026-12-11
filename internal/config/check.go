package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type item struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

type report struct {
	Settings []setting `json:"settings"`
	Checks   []item    `json:"checks"`
}

func result(name, success string, err error) item {
	if err != nil {
		return item{name, false, err.Error()}
	}
	return item{name, true, success}
}

// Check writes effective settings and the outcome of every startup check.
func Check(path string, flags map[string]string, asJSON bool, out io.Writer) error {
	settings, err := load(path, flags)
	r := report{Settings: settings, Checks: []item{result("config", path, err)}}
	values := make(map[string]string)
	for _, s := range settings {
		values[s.Key] = s.Value
	}
	for _, key := range []string{"data_root", "cache_dir", "token_file", "anam_url"} {
		if err != nil {
			r.Checks = append(r.Checks, item{key, false, "config unavailable"})
			continue
		}
		r.Checks = append(r.Checks, probe(key, values[key]))
	}
	for _, tool := range []string{"ffmpeg", "ffprobe", "blackbox_decode"} {
		found, err := exec.LookPath(tool)
		r.Checks = append(r.Checks, result(tool, found, err))
	}
	if err := r.write(out, asJSON); err != nil {
		return err
	}
	for _, c := range r.Checks {
		if !c.OK {
			return errors.New("config check failed")
		}
	}
	return nil
}

func probe(key, value string) item {
	switch key {
	case "data_root":
		dir, err := os.OpenRoot(value)
		if err == nil {
			err = dir.Close()
		}
		return result(key, "reachable", err)
	case "cache_dir":
		return result(key, "writable", checkCache(value))
	case "token_file":
		info, err := os.Stat(value)
		name := filepath.Base(value)
		if err != nil || !info.Mode().IsRegular() {
			return item{key, false, name + " missing or unavailable"}
		}
		return item{key, true, name + " present"}
	default:
		return result(key, "answering", health(value))
	}
}

func checkCache(path string) error {
	f, err := os.CreateTemp(path, ".workbench-check-*")
	if err != nil {
		return err
	}
	_, writeErr := f.Write([]byte{0})
	return errors.Join(writeErr, f.Close(), os.Remove(f.Name()))
}

func health(base string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(base, "/")+"/healthz", nil)
	if err != nil {
		return errors.New("invalid Anam URL")
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	if err := resp.Body.Close(); err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health check returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func (r report) write(out io.Writer, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(out).Encode(r)
	}
	for _, s := range r.Settings {
		if _, err := fmt.Fprintf(out, "%s = %s (%s)\n", s.Key, s.Value, s.Source); err != nil {
			return err
		}
	}
	for _, c := range r.Checks {
		status := "PASS"
		if !c.OK {
			status = "FAIL"
		}
		if _, err := fmt.Fprintf(out, "%s %s  %s\n", status, c.Name, c.Detail); err != nil {
			return err
		}
	}
	return nil
}
