// Command verify-matrix downloads every chart in the embedded compatibility
// matrix and verifies its digest (spec 200 §4.6). It needs network access
// and is run by the scheduled matrix workflow and before matrix changes.
package main

import (
	"context"
	"fmt"
	"os"
	"sort"

	"github.com/just-salad-2712/kaio/internal/artifact"
	"github.com/just-salad-2712/kaio/internal/compat"
)

func main() {
	m := compat.Default()
	f := &artifact.Fetcher{}
	names := make([]string, 0, len(m.Addons))
	for n := range m.Addons {
		names = append(names, n)
	}
	sort.Strings(names)
	failed := 0
	for _, n := range names {
		for _, e := range m.Addons[n].Versions {
			for _, c := range e.Charts {
				if _, err := f.Fetch(context.Background(), c); err != nil {
					failed++
					fmt.Printf("FAIL %s@%s %s %s: %v\n", n, e.Version, c.Name, c.Version, err)
					continue
				}
				fmt.Printf("ok   %s@%s %s %s\n", n, e.Version, c.Name, c.Version)
			}
		}
	}
	if failed > 0 {
		os.Exit(1)
	}
}
