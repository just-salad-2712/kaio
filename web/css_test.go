package web

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// palettes returns the light and dark custom properties of kaio.css.
func palettes(t *testing.T) (light, dark map[string]string) {
	t.Helper()
	b, err := Static.ReadFile("static/kaio.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	i := strings.Index(css, "@media (prefers-color-scheme: dark)")
	if i < 0 {
		t.Fatal("no dark scheme")
	}
	re := regexp.MustCompile(`--([a-z-]+):\s*(#[0-9a-f]{6});`)
	read := func(s string) map[string]string {
		m := map[string]string{}
		for _, g := range re.FindAllStringSubmatch(s, -1) {
			m[g[1]] = g[2]
		}
		return m
	}
	light = read(css[:i])
	dark = read(css[i:])
	for k, v := range light {
		if _, ok := dark[k]; !ok {
			dark[k] = v
		}
	}
	return light, dark
}

func luminance(t *testing.T, hex string) float64 {
	t.Helper()
	var c [3]float64
	for i := range c {
		v, err := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		if err != nil {
			t.Fatal(err)
		}
		s := float64(v) / 255
		if s <= 0.04045 {
			c[i] = s / 12.92
		} else {
			c[i] = math.Pow((s+0.055)/1.055, 2.4)
		}
	}
	return 0.2126*c[0] + 0.7152*c[1] + 0.0722*c[2]
}

func contrast(t *testing.T, a, b string) float64 {
	la, lb := luminance(t, a), luminance(t, b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// Spec 500 AC14 (static part): every text color meets WCAG 2.1 AA on the
// background it is used on, in both color schemes.
func TestContrast(t *testing.T) {
	t.Parallel()
	pairs := [][2]string{
		{"fg", "bg"}, {"muted", "bg"}, {"link", "bg"}, {"fg", "panel"}, {"muted", "panel"}, {"link", "panel"},
		{"untrusted-fg", "untrusted-bg"}, {"link", "untrusted-bg"}, {"error-fg", "error-bg"}, {"ok", "bg"}, {"bad", "bg"},
		{"badge-fg", "sev-critical"}, {"badge-fg", "sev-high"}, {"badge-fg", "sev-medium"}, {"badge-fg", "sev-low"}, {"badge-fg", "sev-info"},
	}
	light, dark := palettes(t)
	for name, p := range map[string]map[string]string{"light": light, "dark": dark} {
		for _, pair := range pairs {
			fg, bg := p[pair[0]], p[pair[1]]
			if fg == "" || bg == "" {
				t.Fatalf("%s: missing %v", name, pair)
			}
			if c := contrast(t, fg, bg); c < 4.5 {
				t.Errorf("%s: %s on %s is %.2f:1, want ≥ 4.5", name, pair[0], pair[1], c)
			}
		}
		// Focus rings and input borders are non-text UI: 3:1.
		for _, ui := range [][2]string{{"focus", "bg"}, {"muted", "bg"}} {
			if c := contrast(t, p[ui[0]], p[ui[1]]); c < 3 {
				t.Errorf("%s: %s on %s is %.2f:1, want ≥ 3", name, ui[0], ui[1], c)
			}
		}
	}
}
