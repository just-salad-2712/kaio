// Command schemagen writes the kaio.yaml JSON Schema generated from
// api/v1alpha1 to stdout. Run via `make schema`.
package main

import (
	"fmt"
	"os"

	"github.com/just-salad-2712/kaio/internal/schemagen"
)

func main() {
	b, err := schemagen.Generate("api/v1alpha1")
	if err != nil {
		fmt.Fprintln(os.Stderr, "schemagen:", err)
		os.Exit(1)
	}
	if _, err := os.Stdout.Write(b); err != nil {
		os.Exit(1)
	}
}
