package helm

import (
	"context"
	"strings"
	"testing"

	"github.com/just-salad-2712/kaio/internal/errs"
)

const (
	appRef  = "registry.example.com/demo/app:v1"
	sideRef = "registry.example.com/demo/sidecar:v1"
	dgst    = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
)

// spec 200 AC11: rendered images are rewritten to their pinned form,
// flag values included, and an image without a pin is refused.
func TestRenderOfflinePinsImages(t *testing.T) {
	t.Parallel()
	chart := packageChart(t, "demo")
	r := rel(map[string]any{"image": appRef, "sidecar": sideRef})

	plain, err := RenderOffline(context.Background(), r, chart, "1.37")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plain, appRef) || !strings.Contains(plain, "--sidecar-image="+sideRef) {
		t.Fatalf("unpinned render lacks the tag references:\n%s", plain)
	}

	mirror := "registry.example.com/mirror/demo/"
	r.Images = map[string]string{appRef: mirror + "app@" + dgst, sideRef: mirror + "sidecar@" + dgst}
	out, err := RenderOffline(context.Background(), r, chart, "1.37")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"image: " + mirror + "app@" + dgst, "--sidecar-image=" + mirror + "sidecar@" + dgst} {
		if !strings.Contains(out, want) {
			t.Errorf("render lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, ":v1") {
		t.Errorf("a tag reference survived:\n%s", out)
	}

	r.Images = map[string]string{sideRef: mirror + "sidecar@" + dgst}
	_, err = RenderOffline(context.Background(), r, chart, "1.37")
	if errs.CodeOf(err) != errs.EImageUnpinned || !strings.Contains(err.Error(), appRef) {
		t.Fatalf("err = %v, want E_IMAGE_UNPINNED naming %s", err, appRef)
	}
}
