// Command chart-rbac writes charts/kaio-server/templates/rbac.yaml,
// generated from internal/rbac, to stdout. Run via `make chart-rbac`.
package main

import (
	"fmt"
	"os"

	"github.com/just-salad-2712/kaio/internal/rbac"
)

func main() {
	b, err := rbac.ServerChartTemplate()
	if err != nil {
		fmt.Fprintln(os.Stderr, "chart-rbac:", err)
		os.Exit(1)
	}
	if _, err := os.Stdout.Write(b); err != nil {
		os.Exit(1)
	}
}
