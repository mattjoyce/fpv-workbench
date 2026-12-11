package config

import (
	"errors"
	"strconv"
	"time"

	"github.com/mattjoyce/fpv-workbench/internal/jobs"
)

var jobDefaults = map[string]string{"job_timeout": "10m", "worker_restarts": "3", "worker_restart_window": "1m"}

// Jobs reads the cache path and the worker policy without probing other dependencies.
func Jobs(path string) (string, jobs.Policy, error) {
	settings, err := load(path, nil)
	if err != nil {
		return "", jobs.Policy{}, err
	}
	return jobSettings(settings)
}
func jobSettings(settings []setting) (string, jobs.Policy, error) {
	var p jobs.Policy
	var dir string
	for _, s := range settings {
		switch s.Key {
		case "cache_dir":
			dir = s.Value
		case "job_timeout", "worker_restart_window":
			d, err := time.ParseDuration(s.Value)
			if err != nil || d <= 0 {
				return "", p, errors.New(s.Key + " must be a positive duration")
			}
			if s.Key == "job_timeout" {
				p.Timeout = d
			} else {
				p.Window = d
			}
		case "worker_restarts":
			n, err := strconv.Atoi(s.Value)
			if err != nil || n < 0 {
				return "", p, errors.New("worker_restarts must be a nonnegative count")
			}
			p.Restarts = n
		}
	}
	return dir, p, nil
}
