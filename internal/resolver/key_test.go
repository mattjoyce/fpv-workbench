package resolver

import (
	"maps"
	"strings"
	"testing"
)

func TestEntryIdentity(t *testing.T) {
	t.Parallel()
	k := Key{strings.Repeat("a", 64), "parse", "v1", map[string]string{"a": "1", "b": "2"}}
	path, err := k.Path()
	if err != nil || !strings.HasPrefix(path, "v1/parse/") {
		t.Fatal(path, err)
	}
	other := k
	other.Source = strings.ToUpper(k.Source)
	other.Tools = map[string]string{"b": "2", "a": "1"}
	if p, err := other.Path(); err != nil || path != p {
		t.Fatal(p, err)
	}
	for _, change := range []func(*Key){func(k *Key) { k.Source = strings.Repeat("b", 64) }, func(k *Key) { k.Job = "decode" }, func(k *Key) { k.Version = "2" }, func(k *Key) { k.Tools["b"] = "3" }} {
		other = k
		other.Tools = maps.Clone(k.Tools)
		change(&other)
		if p, err := other.Path(); err != nil || p == path {
			t.Fatal(p, err)
		}
	}
}
