package session

import (
	_ "embed"
	"fmt"
	"maps"
	"slices"

	"github.com/mattjoyce/ashlar"
	"github.com/mattjoyce/ashlar/schema"
	"github.com/mattjoyce/ashlar/yamlconfig"
)

//go:embed session.schema.json
var schemaBytes []byte

// Judgement records the author's words for a single fact.
type Judgement struct{ Title, Summary, Outcome, Note string }

// Metadata is the ingest contract. PackOrder indexes BatteryNames starting at one.
type Metadata struct {
	Version        int
	RadioUTCOffset string   `yaml:"radio_utc_offset"`
	PackOrder      []int    `yaml:"pack_order"`
	BatteryNames   []string `yaml:"battery_names"`
	PilotPosition  string   `yaml:"pilot_position"`
	Notes          string
	Judgement      map[string]Judgement
}

func (m Metadata) clone() Metadata {
	m.PackOrder = slices.Clone(m.PackOrder)
	m.BatteryNames = slices.Clone(m.BatteryNames)
	m.Judgement = maps.Clone(m.Judgement)
	return m
}

func parseMetadata(raw []byte) (Metadata, error) {
	root, err := yamlconfig.Read("session.yaml", raw)
	if err != nil {
		return Metadata{}, err
	}
	const uri = "urn:fpv-workbench:session"
	bundle := schema.NewBundle()
	if err = bundle.AddResource(uri, schemaBytes); err != nil {
		return Metadata{}, err
	}
	validator, err := bundle.Compile(uri)
	if err != nil {
		return Metadata{}, err
	}
	if err = validator.Validate(root, ashlar.DefaultRedactor()); err != nil {
		return Metadata{}, err
	}
	var m Metadata
	if err = yamlconfig.DecodeValueStrict(root, &m); err != nil {
		return Metadata{}, err
	}
	for _, pack := range m.PackOrder {
		if pack > len(m.BatteryNames) {
			return Metadata{}, fmt.Errorf("pack_order battery %d has no battery_names entry", pack)
		}
	}
	return m, nil
}
