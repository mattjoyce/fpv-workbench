package anam

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// DefinitionSummary is one type in the published list.
type DefinitionSummary struct {
	Type     string `json:"type"`
	Origin   string `json:"origin"`
	Current  int    `json:"current"`
	Versions []int  `json:"versions"`
}

// Definitions lists every type Anam admits, with its current version.
func (c *Client) Definitions(ctx context.Context) ([]DefinitionSummary, error) {
	const op = "GET /v1/definitions"
	r, err := c.fetch(ctx, op, "/v1/definitions", nil, true)
	if err != nil {
		return nil, err
	}
	var list struct {
		Definitions []DefinitionSummary `json:"definitions"`
	}
	if r.status != http.StatusOK {
		return nil, unexpected(op, "status %d", r.status)
	}
	if err := decode(op, r, &list); err != nil {
		return nil, err
	}
	return list.Definitions, nil
}

// Definition is a type's published manifest. Raw is the body as Anam sent it, so
// a caller that validates payloads reads the schema and rules it needs from there
// and is not affected by fields added later.
type Definition struct {
	Type    string
	Version int
	Schema  json.RawMessage
	Raw     json.RawMessage
}

// Definition reads the current manifest of one type. An unknown type is an
// unexpected response with status 404.
func (c *Client) Definition(ctx context.Context, typ string) (Definition, error) {
	op := "GET /v1/definitions/{type}"
	if typ == "" || strings.ContainsAny(typ, "/?#\\ ") {
		return Definition{}, unexpected(op, "not a facet type name")
	}
	r, err := c.fetch(ctx, op, "/v1/definitions/"+url.PathEscape(typ), nil, true)
	if err != nil {
		return Definition{}, err
	}
	if r.status != http.StatusOK {
		return Definition{}, unexpected(op, "status %d", r.status)
	}
	var m struct {
		Type    string          `json:"type"`
		Version int             `json:"definition_version"`
		Schema  json.RawMessage `json:"schema"`
	}
	if err := decode(op, r, &m); err != nil {
		return Definition{}, err
	}
	if m.Type != "" && m.Type != typ {
		return Definition{}, unexpected(op, "the manifest names another type")
	}
	return Definition{Type: typ, Version: m.Version, Schema: m.Schema, Raw: json.RawMessage(r.body)}, nil
}
