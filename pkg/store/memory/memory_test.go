package memory

import (
	"testing"

	"github.com/just-salad-2712/kaio/pkg/store"
	"github.com/just-salad-2712/kaio/pkg/store/conformance"
)

func TestConformance(t *testing.T) {
	t.Parallel()
	conformance.Run(t, func(*testing.T) store.Store { return New() })
}
