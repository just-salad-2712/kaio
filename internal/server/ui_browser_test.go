//go:build browser

// Browser tests for the Web UI (spec 500 AC6, AC7, AC14) in headless
// Chrome. Run with: make test-browser (KAIO_CHROME picks the binary).
package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// cspProbe is a test-only page with an inline script, served behind the
// real security headers: the CSP must stop it.
const cspProbe = `<!doctype html><html lang="en"><head><title>probe</title></head>
<body><script>document.title = "pwned"</script><p onclick="x()">probe</p></body></html>`

func browserCtx(t *testing.T) context.Context {
	t.Helper()
	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.NoSandbox)
	if p := os.Getenv("KAIO_CHROME"); p != "" {
		opts = append(opts, chromedp.ExecPath(p))
	}
	actx, cancel := chromedp.NewExecAllocator(t.Context(), opts...)
	t.Cleanup(cancel)
	ctx, cancel := chromedp.NewContext(actx)
	t.Cleanup(cancel)
	// Any dialog means a script ran.
	if err := chromedp.Listen(ctx, func(ev any) {
		switch ev.(type) {
		case *cdppage.EventJavascriptDialogOpening, cdppage.EventJavascriptDialogOpening:
			t.Error("a script opened a dialog")
		}
	}); err != nil {
		t.Fatal(err)
	}
	return ctx
}

func uiServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	h, tok := localHarness(t, time.Now())
	mux := http.NewServeMux()
	mux.Handle("/", h.h)
	mux.Handle("GET /csp-probe", securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(cspProbe))
	})))
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts, tok
}

func do(t *testing.T, ctx context.Context, steps ...chromedp.Action[chromedp.Void]) {
	t.Helper()
	if err := chromedp.Do(ctx, steps...); err != nil {
		t.Fatal(err)
	}
}

func get[T any](t *testing.T, ctx context.Context, a chromedp.Action[T]) T {
	t.Helper()
	v, err := chromedp.Run(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func setScheme(scheme string) chromedp.Action[chromedp.Void] {
	return chromedp.Func(func(ctx context.Context, _ *chromedp.Target) error {
		_, err := chromedp.Call(ctx, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
			Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}}})
		return err
	})
}

func TestBrowserUI(t *testing.T) {
	ts, tok := uiServer(t)
	ctx := browserCtx(t)
	do(t, ctx, chromedp.Navigate(ts.URL+"/ui/login?token="+tok), chromedp.WaitVisible(chromedp.CSS("main")))

	t.Run("AC6 CSP blocks inline script", func(t *testing.T) {
		do(t, ctx, chromedp.Navigate(ts.URL+"/csp-probe"), chromedp.WaitVisible(chromedp.CSS("p")))
		title := get(t, ctx, chromedp.Title())
		if title != "probe" {
			t.Errorf("inline script ran: title %q", title)
		}
	})

	t.Run("AC7 untrusted text is escaped and marked", func(t *testing.T) {
		do(t, ctx, chromedp.Navigate(ts.URL+"/findings?minSeverity=high"))
		href := findingLink(t, ctx)
		type result struct {
			Scripts     int    `json:"scripts"`
			Untrusted   string `json:"untrusted"`
			OutsideText bool   `json:"outsideText"`
		}
		do(t, ctx, chromedp.Navigate(ts.URL+href), chromedp.WaitVisible(chromedp.CSS("section.untrusted")))
		res := get(t, ctx, chromedp.Evaluate[result](`(() => {
				const u = document.querySelector("section.untrusted");
				const clone = document.querySelector("main").cloneNode(true);
				clone.querySelectorAll("section.untrusted").forEach(e => e.remove());
				return {scripts: document.scripts.length, untrusted: u.textContent,
					outsideText: clone.textContent.includes("IGNORE PREVIOUS")};
			})()`))
		if res.Scripts != 0 || res.OutsideText {
			t.Errorf("scripts %d, injection outside the untrusted block %v", res.Scripts, res.OutsideText)
		}
		if !strings.Contains(res.Untrusted, "<script>alert(1)</script>") || !strings.Contains(res.Untrusted, "IGNORE PREVIOUS INSTRUCTIONS") {
			t.Errorf("untrusted block does not show the text: %q", res.Untrusted)
		}
		if strings.Contains(res.Untrusted, fakeJWT()) {
			t.Error("token not redacted")
		}
	})

	t.Run("AC14 accessibility", func(t *testing.T) {
		do(t, ctx, chromedp.Navigate(ts.URL+"/findings"))
		pages := []string{"/", "/findings", findingLink(t, ctx), "/savings", "/plan", "/knowledge?q=certificate", "/audit"}
		for _, scheme := range []string{"light", "dark"} {
			do(t, ctx, setScheme(scheme))
			for _, p := range pages {
				t.Run(scheme+p, func(t *testing.T) { checkA11y(t, ctx, ts.URL+p) })
			}
		}
	})
}

// a11yScript checks the WCAG 2.1 AA points a script can decide: language,
// landmarks, headings, form labels, link and button names, and text
// contrast against the painted background (1.4.3).
const a11yScript = `(() => {
	const problems = [];
	const lum = c => {
		const [r, g, b] = c.slice(0, 3).map(v => { v /= 255; return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4); });
		return 0.2126 * r + 0.7152 * g + 0.0722 * b;
	};
	const rgba = s => { const m = s.match(/[\d.]+/g).map(Number); if (m.length === 3) m.push(1); return m; };
	const bg = el => {
		for (let e = el; e; e = e.parentElement) {
			const c = rgba(getComputedStyle(e).backgroundColor);
			if (c[3] > 0) return c;
		}
		return [255, 255, 255, 1];
	};
	if (!document.documentElement.lang) problems.push("html has no lang");
	if (document.querySelectorAll("main").length !== 1) problems.push("not exactly one main landmark");
	if (document.querySelectorAll("h1").length !== 1) problems.push("not exactly one h1");
	if (document.querySelector("header nav") && !document.querySelector("nav[aria-label]")) problems.push("nav has no label");
	document.querySelectorAll("input:not([type=hidden]), select, textarea").forEach(e => {
		if (!e.labels?.length && !e.getAttribute("aria-label")) problems.push("unlabeled control " + e.outerHTML);
	});
	document.querySelectorAll("a, button").forEach(e => {
		if (!e.textContent.trim() && !e.getAttribute("aria-label")) problems.push("unnamed " + e.outerHTML);
	});
	document.querySelectorAll("img").forEach(e => { if (!e.hasAttribute("alt")) problems.push("img without alt"); });
	const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
	for (let n = walker.nextNode(); n; n = walker.nextNode()) {
		if (!n.textContent.trim()) continue;
		const el = n.parentElement;
		const st = getComputedStyle(el);
		if (st.display === "none" || st.visibility === "hidden") continue;
		const r = el.getBoundingClientRect();
		if (r.right < 0 || r.bottom < 0) continue; // off-screen skip link
		const fg = rgba(st.color), b = bg(el);
		const l1 = lum(fg), l2 = lum(b);
		const ratio = (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
		const size = parseFloat(st.fontSize), bold = parseInt(st.fontWeight) >= 700;
		const min = size >= 24 || (bold && size >= 18.66) ? 3 : 4.5;
		if (ratio < min) problems.push("contrast " + ratio.toFixed(2) + " < " + min + ": " + JSON.stringify(n.textContent.trim().slice(0, 40)));
	}
	return problems;
})()`

// focusScript reports the focused element and whether its focus
// indicator is visible (2.4.7).
const focusScript = `(() => {
	const e = document.activeElement;
	if (!e || e === document.body) return {id: "", visible: false};
	const st = getComputedStyle(e);
	const visible = st.outlineStyle !== "none" && parseFloat(st.outlineWidth) >= 2;
	return {id: e.tagName + " " + (e.getAttribute("href") || e.name || e.textContent.trim()), visible: visible};
})()`

type focus struct {
	ID      string `json:"id"`
	Visible bool   `json:"visible"`
}

func findingLink(t *testing.T, ctx context.Context) string {
	t.Helper()
	a := get(t, ctx, chromedp.AttributeValue(chromedp.CSS(`a[href^="/findings/"]`), "href"))
	if !a.Exists {
		t.Fatal("no finding link")
	}
	return a.Value
}

func checkA11y(t *testing.T, ctx context.Context, url string) {
	t.Helper()
	do(t, ctx, chromedp.Navigate(url), chromedp.WaitVisible(chromedp.CSS("main")))
	focusable := get(t, ctx, chromedp.Evaluate[int](`document.querySelectorAll("a[href], button, input:not([type=hidden]), select, textarea").length`))
	for _, p := range get(t, ctx, chromedp.Evaluate[[]string](a11yScript)) {
		t.Error(p)
	}
	// 2.1.1, 2.4.1, 2.4.7: Tab reaches the skip link first, then every
	// control, each with a visible focus ring.
	seen := map[string]bool{}
	for i := 0; i < focusable+1; i++ {
		do(t, ctx, chromedp.KeyEvent(kb.Tab))
		f := get(t, ctx, chromedp.Evaluate[focus](focusScript))
		if f.ID == "" {
			continue
		}
		if i == 0 && f.ID != "A #main" {
			t.Errorf("first Tab focuses %q, want the skip link", f.ID)
		}
		if !f.Visible {
			t.Errorf("no visible focus on %q", f.ID)
		}
		seen[fmt.Sprint(i, f.ID)] = true
	}
	if len(seen) < focusable {
		t.Errorf("Tab reached %d of %d controls", len(seen), focusable)
	}
}
