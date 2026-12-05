// Command verify-matrix downloads every chart in the embedded compatibility
// matrix and verifies its digest, and checks that every pinned image tag
// still resolves to the pinned digest (spec 200 §4.6). It needs network
// access and is run by the scheduled matrix workflow and before matrix
// changes. A moved image tag is reported, not fixed: KAIO keeps deploying
// the pinned digest, and a maintainer decides whether to re-pin.
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/just-salad-2712/kaio/internal/artifact"
	"github.com/just-salad-2712/kaio/internal/compat"
	"github.com/just-salad-2712/kaio/internal/images"
)

func main() {
	ctx := context.Background()
	m := compat.Default()
	f := &artifact.Fetcher{}
	hc := &http.Client{Timeout: time.Minute}
	names := make([]string, 0, len(m.Addons))
	for n := range m.Addons {
		names = append(names, n)
	}
	sort.Strings(names)
	failed := 0
	report := func(err error, format string, args ...any) {
		what := fmt.Sprintf(format, args...)
		if err != nil {
			failed++
			fmt.Printf("FAIL %s: %v\n", what, err)
			return
		}
		fmt.Printf("ok   %s\n", what)
	}
	for _, n := range names {
		for _, e := range m.Addons[n].Versions {
			for _, c := range e.Charts {
				_, err := f.Fetch(ctx, c)
				report(err, "%s@%s chart %s %s", n, e.Version, c.Name, c.Version)
			}
			for _, im := range e.Images {
				if strings.Contains(im.Ref, "@") {
					report(nil, "%s@%s image %s (pinned by the chart)", n, e.Version, im.Ref)
					continue
				}
				got, err := images.ResolveRetry(ctx, hc, im.Ref)
				if err == nil && got != im.Digest {
					err = fmt.Errorf("tag now resolves to %s, the matrix pins %s", got, im.Digest)
				}
				report(err, "%s@%s image %s", n, e.Version, im.Ref)
			}
		}
	}
	if failed > 0 {
		os.Exit(1)
	}
}
