package serve

import (
	"os/exec"
	"testing"
)

// The flight time rules are JavaScript, so node checks them.
func TestFlightTime(t *testing.T) {
	t.Parallel()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node")
	}
	out, err := exec.CommandContext(t.Context(), node, "testdata/flighttime.test.js").CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
