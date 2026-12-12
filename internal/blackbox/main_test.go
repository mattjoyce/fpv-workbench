package blackbox

import (
	"os"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/testutil/fakedecoder"
)

// TestMain shares one decoder script among the tests that ask for the same one.
func TestMain(m *testing.M) { os.Exit(fakedecoder.Main(m)) }
