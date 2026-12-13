package anam

import (
	"os"
	"testing"
	"encoding/json"
)

func TestZZDump(t *testing.T) {
	c := liveClient(t)
	os.MkdirAll("/tmp/anamdump", 0o755)
	list, err := c.Definitions(t.Context())
	if err != nil { t.Fatal(err) }
	b, _ := json.MarshalIndent(list, "", " ")
	os.WriteFile("/tmp/anamdump/list.json", b, 0o644)
	types := []string{"activity.flight.betaflight", "activity.flight.edgetx", "media.recording", "analysis.placement", "media.video-quality"}
	for _, ty := range types {
		d, err := c.Definition(t.Context(), ty)
		if err != nil { t.Fatal(ty, err) }
		t.Log(ty, d.Version)
		os.WriteFile("/tmp/anamdump/"+ty+".def.json", d.Raw, 0o644)
	}
	f, err := NewReader(c).Facets(t.Context(), types...)
	if err != nil { t.Fatal(err) }
	b, _ = json.Marshal(f)
	os.WriteFile("/tmp/anamdump/facets.json", b, 0o644)
	t.Log("W", f.W, len(f.Entries))
}
