package serve

import (
	"os/exec"
	"testing"
)

// The layout rules of the graph tiles are JavaScript, so node checks them.
func TestGraphTileLayout(t *testing.T) {
	t.Parallel()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node")
	}
	out, err := exec.CommandContext(t.Context(), node, "testdata/tiles.test.js").CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
