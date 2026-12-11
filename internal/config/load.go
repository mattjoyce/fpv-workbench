// Package config loads machine settings and checks local dependencies.
package config

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"strings"

	"github.com/mattjoyce/ashlar"
	"github.com/mattjoyce/ashlar/schema"
	"github.com/mattjoyce/ashlar/yamlconfig"
)

//go:embed config.schema.json
var schemaBytes []byte

// Keys lists the supported machine settings in report order.
func Keys() []string {
	return []string{"data_root", "anam_url", "token_file", "cache_dir", "listen_address", "job_timeout", "worker_restarts", "worker_restart_window"}
}

// secretRedactor hides anam_url in validation errors. The schema refuses a URL
// that carries a credential, and the error must not quote it back.
var secretRedactor = ashlar.CombineRedactors(ashlar.DefaultRedactor(), ashlar.RedactorFunc(func(ptr ashlar.Pointer, _ string) bool {
	return ptr == "/anam_url"
}))

type setting struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Source string `json:"source"`
}

func load(path string, flags map[string]string) ([]setting, error) {
	path, err := yamlconfig.ExpandPath(path)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path) //nolint:gosec // The caller selects the machine config.
	if err != nil {
		return nil, err
	}
	root, err := yamlconfig.Read(path, raw)
	if err != nil {
		return nil, err
	}
	fragments := []yamlconfig.Fragment{{Path: path, Root: root, Raw: raw}}
	opts := options(flags)
	resolved, err := yamlconfig.ResolveFragments(context.Background(), fragments, opts)
	if err != nil {
		return nil, err
	}
	const uri = "urn:fpv-workbench:config"
	bundle := schema.NewBundle()
	if err := bundle.AddResource(uri, schemaBytes); err != nil {
		return nil, err
	}
	validator, err := bundle.Compile(uri)
	if err != nil {
		return nil, err
	}
	if err := validator.Validate(resolved.Root(), secretRedactor); err != nil {
		return nil, err
	}
	safe := resolved.Sanitize(false)
	var settings []setting
	for _, key := range Keys() {
		ptr := ashlar.Pointer("/" + key)
		node := safe.At(ptr)
		value, ok := node.StringVal()
		if !ok {
			value, _ = node.NumberLexeme()
		}
		switch key {
		case "data_root", "cache_dir", "token_file":
			value, err = yamlconfig.ExpandPath(value)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", key, err)
			}
		}
		settings = append(settings, setting{key, value, resolved.Root().At(ptr).Provenance().Effective.String()})
	}
	_, _, err = jobSettings(settings)
	return settings, err
}

func options(flags map[string]string) yamlconfig.ResolveOptions {
	opts := yamlconfig.ResolveOptions{Env: yamlconfig.EnvBinding{Bindings: make(map[ashlar.Pointer]string)}}
	token := ashlar.StringValue("~/.config/secrets/anam_fpv/reader.token", ashlar.Provenance{})
	opts.Defaults = []yamlconfig.Override{yamlconfig.DefaultSetting("/token_file", "token_file", token)}
	for k, v := range jobDefaults {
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

// DataRoot reads the configured data location without probing other dependencies.
// An explicit environment override is sufficient even without a config file.
func DataRoot(path string) (string, error) {
	if root := os.Getenv("FPV_WORKBENCH_DATA_ROOT"); root != "" {
		return yamlconfig.ExpandPath(root)
	}
	settings, err := load(path, nil)
	if err != nil {
		return "", err
	}
	for _, s := range settings {
		if s.Key == "data_root" {
			return s.Value, nil
		}
	}
	return "", fmt.Errorf("data_root missing from config")
}
