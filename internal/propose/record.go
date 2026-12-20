package propose

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"

	"github.com/mattjoyce/fpv-workbench/internal/anam"
)

// Record is what propose asks of Anam: the live definition of a type and the
// live facets of some types, at one watermark. propose is the one command that
// needs it (review 3.3 A3): with no answer it writes nothing.
type Record interface {
	Definition(ctx context.Context, typ string) (anam.Definition, error)
	Facets(ctx context.Context, types ...string) (anam.Facets, error)
}

// definition is a live manifest as propose reads it.
type definition struct {
	Type     string
	Version  int
	Schema   *jsonschema.Schema
	Template string // meta.identity_template, empty when the type has none
	Zone     string // meta.time_semantics.fact_time.zone
	// Kinds are the values the schema's kind property admits, when it lists them.
	// A recording's kind says what recorded it, and which of them is a sound file
	// is the live definition's to say (rung 7.1).
	Kinds []string
}

// compile reads a live manifest into a validator. The check is a preflight that
// stops an obvious mistake before a file exists; Anam's gate stays the authority
// (review 3.3 A5), since two validators can differ, "format" being the usual
// case, which is asserted here.
func compile(d anam.Definition) (*definition, error) {
	var m struct {
		Meta struct {
			Template      string `json:"identity_template"`
			TimeSemantics struct {
				FactTime struct {
					Zone string `json:"zone"`
				} `json:"fact_time"`
			} `json:"time_semantics"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(d.Raw, &m); err != nil {
		return nil, fmt.Errorf("%s: the manifest is not JSON: %w", d.Type, err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(d.Schema))
	if err != nil {
		return nil, fmt.Errorf("%s: the schema is not JSON: %w", d.Type, err)
	}
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	if err := c.AddResource("urn:anam:"+d.Type, doc); err != nil {
		return nil, fmt.Errorf("%s: %w", d.Type, err)
	}
	sch, err := c.Compile("urn:anam:" + d.Type)
	if err != nil {
		return nil, fmt.Errorf("%s: the schema does not compile: %w", d.Type, err)
	}
	var props struct {
		Properties struct {
			Kind struct {
				Enum []string `json:"enum"`
			} `json:"kind"`
		} `json:"properties"`
	}
	_ = json.Unmarshal(d.Schema, &props) // a schema with no such property lists none
	return &definition{Type: d.Type, Version: d.Version, Schema: sch, Template: m.Meta.Template, Zone: m.Meta.TimeSemantics.FactTime.Zone, Kinds: props.Properties.Kind.Enum}, nil
}

// check validates one payload and, for a type with an identity template, that
// the payload's id is what the template builds from it. A mismatch is an error
// that names the type, the id and what is wrong, never the payload.
func (d *definition) check(id string, payload []byte) error {
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("%s %s: not JSON: %w", d.Type, id, err)
	}
	if err := d.Schema.Validate(inst); err != nil {
		var ve *jsonschema.ValidationError
		if errors.As(err, &ve) {
			return fmt.Errorf("%s %s: does not satisfy the live definition v%d: %s", d.Type, id, d.Version, firstCauses(ve))
		}
		return fmt.Errorf("%s %s: %w", d.Type, id, err)
	}
	if d.Template != "" {
		want, err := fromTemplate(d.Template, inst)
		if err != nil {
			return fmt.Errorf("%s %s: %w", d.Type, id, err)
		}
		if got, _ := inst.(map[string]any)["id"].(string); want != got || got != id {
			return fmt.Errorf("%s %s: the id is not what the live identity template builds, %s", d.Type, id, want)
		}
	}
	return nil
}

// firstCauses lists the leaf violations, at most four, each as a pointer and a
// reason.
func firstCauses(ve *jsonschema.ValidationError) string {
	var out []string
	var walk func(*jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) == 0 {
			loc := "/" + strings.Join(e.InstanceLocation, "/")
			out = append(out, fmt.Sprintf("at %s: %s", loc, e.ErrorKind.LocalizedString(messagePrinter)))
			return
		}
		for _, c := range e.Causes {
			walk(c)
		}
	}
	walk(ve)
	if len(out) > 4 {
		out = append(out[:4], fmt.Sprintf("and %d more", len(out)-4))
	}
	return strings.Join(out, "; ")
}

var messagePrinter = message.NewPrinter(language.English)

var templatePart = regexp.MustCompile(`\{(/[^}]*)\}`)

// fromTemplate builds an identity from a template such as
// "placement:{/target/source}|{/method}", each part a JSON pointer into the payload.
func fromTemplate(template string, payload any) (string, error) {
	var bad error
	out := templatePart.ReplaceAllStringFunc(template, func(part string) string {
		ptr := part[1 : len(part)-1]
		v := payload
		for _, seg := range strings.Split(ptr[1:], "/") {
			m, ok := v.(map[string]any)
			if !ok {
				bad = fmt.Errorf("the identity template names %s, which the payload does not have", ptr)
				return ""
			}
			v = m[strings.ReplaceAll(strings.ReplaceAll(seg, "~1", "/"), "~0", "~")]
		}
		s, ok := v.(string)
		if !ok {
			bad = fmt.Errorf("the identity template names %s, which is not a string in the payload", ptr)
		}
		return s
	})
	return out, bad
}

// Change is one field of a fact that a resend would change.
type Change struct {
	Path string `json:"path"`
	// Kind is "value" (a number or boolean that differs), "spelling" (the same
	// number spelled another way, which Anam counts as a change), "text", "added",
	// "removed" or "shape". A time spelled another way for the same instant is
	// "spelling", and one that is another instant is "time" with its delta.
	Kind string `json:"kind"`
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	// DeltaMs is how far a time moved, to less from, for kind "time".
	DeltaMs *int64 `json:"delta_ms,omitempty"`
}

// diffPayloads lists what differs between the payload Anam holds and the one
// proposed, field by field, in path order. Arrays are compared whole.
func diffPayloads(old, proposed []byte) ([]Change, error) {
	a, err := decodeNumbers(old)
	if err != nil {
		return nil, err
	}
	b, err := decodeNumbers(proposed)
	if err != nil {
		return nil, err
	}
	var out []Change
	diffValue("", a, b, &out)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func decodeNumbers(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

func short(v any) string {
	b, _ := json.Marshal(v)
	if s := string(b); len(s) <= 120 {
		return s
	}
	return string(b[:117]) + "..."
}

func diffValue(path string, a, b any, out *[]Change) {
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	if aok && bok {
		keys := map[string]bool{}
		for k := range am {
			keys[k] = true
		}
		for k := range bm {
			keys[k] = true
		}
		for k := range keys {
			p := path + "/" + k
			av, inA := am[k]
			bv, inB := bm[k]
			switch {
			case !inA:
				*out = append(*out, Change{Path: p, Kind: "added", To: short(bv)})
			case !inB:
				*out = append(*out, Change{Path: p, Kind: "removed", From: short(av)})
			default:
				diffValue(p, av, bv, out)
			}
		}
		return
	}
	an, anok := a.(json.Number)
	bn, bnok := b.(json.Number)
	switch {
	case anok && bnok:
		switch {
		case an == bn:
		case numEqual(an, bn):
			*out = append(*out, Change{Path: path, Kind: "spelling", From: an.String(), To: bn.String()})
		default:
			*out = append(*out, Change{Path: path, Kind: "value", From: an.String(), To: bn.String()})
		}
	default:
		if as, ok := a.(string); ok {
			if bs, ok := b.(string); ok {
				if as != bs {
					*out = append(*out, textChange(path, as, bs))
				}
				return
			}
		}
		if !jsonEqual(a, b) {
			*out = append(*out, Change{Path: path, Kind: kindOf(a, b), From: short(a), To: short(b)})
		}
	}
}

func kindOf(a, b any) string {
	if fmt.Sprintf("%T", a) != fmt.Sprintf("%T", b) {
		return "shape"
	}
	return "value"
}

func jsonEqual(a, b any) bool {
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return bytes.Equal(ab, bb)
}

func numEqual(a, b json.Number) bool {
	x, _, err1 := big.ParseFloat(a.String(), 10, 200, big.ToNearestEven)
	y, _, err2 := big.ParseFloat(b.String(), 10, 200, big.ToNearestEven)
	if err1 != nil || err2 != nil {
		fa, e1 := strconv.ParseFloat(a.String(), 64)
		fb, e2 := strconv.ParseFloat(b.String(), 64)
		return e1 == nil && e2 == nil && fa == fb
	}
	return x.Cmp(y) == 0
}

// textChange classes a string that differs. Two times are compared as instants,
// since the spelling of a time is part of the fact on Anam but not of what it says.
func textChange(path, from, to string) Change {
	a, err1 := time.Parse(time.RFC3339Nano, from)
	b, err2 := time.Parse(time.RFC3339Nano, to)
	if err1 != nil || err2 != nil {
		return Change{Path: path, Kind: "text", From: from, To: to}
	}
	if a.Equal(b) {
		return Change{Path: path, Kind: "spelling", From: from, To: to}
	}
	d := b.Sub(a).Milliseconds()
	return Change{Path: path, Kind: "time", From: from, To: to, DeltaMs: &d}
}
