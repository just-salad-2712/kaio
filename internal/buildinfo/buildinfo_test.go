package buildinfo

import (
	"runtime"
	"runtime/debug"
	"testing"
)

func TestResolve(t *testing.T) {
	t.Parallel()

	vcs := &debug.BuildInfo{
		Main: debug.Module{Version: "v0.0.0-20261204000000-abcdef123456"},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "abcdef1234567890"},
			{Key: "vcs.time", Value: "2026-12-04T00:00:00Z"},
		},
	}
	devel := &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}

	tests := []struct {
		name        string
		v, c, d     string
		bi          *debug.BuildInfo
		ok          bool
		wantVersion string
		wantCommit  string
		wantDate    string
	}{
		{
			name: "ldflags win over build info",
			v:    "v0.1.0", c: "1111111", d: "2026-01-01T00:00:00Z",
			bi: vcs, ok: true,
			wantVersion: "v0.1.0", wantCommit: "1111111", wantDate: "2026-01-01T00:00:00Z",
		},
		{
			name: "falls back to module and vcs info",
			bi:   vcs, ok: true,
			wantVersion: "v0.0.0-20261204000000-abcdef123456", wantCommit: "abcdef1234567890", wantDate: "2026-12-04T00:00:00Z",
		},
		{
			name: "devel build without vcs",
			bi:   devel, ok: true,
			wantVersion: "dev", wantCommit: "unknown", wantDate: "unknown",
		},
		{
			name:        "no build info",
			wantVersion: "dev", wantCommit: "unknown", wantDate: "unknown",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := resolve(tc.v, tc.c, tc.d, func() (*debug.BuildInfo, bool) { return tc.bi, tc.ok })
			if got.Version != tc.wantVersion || got.Commit != tc.wantCommit || got.Date != tc.wantDate {
				t.Fatalf("resolve() = %+v, want version=%q commit=%q date=%q", got, tc.wantVersion, tc.wantCommit, tc.wantDate)
			}
			if got.GoVersion != runtime.Version() {
				t.Errorf("GoVersion = %q, want %q", got.GoVersion, runtime.Version())
			}
			if want := runtime.GOOS + "/" + runtime.GOARCH; got.Platform != want {
				t.Errorf("Platform = %q, want %q", got.Platform, want)
			}
		})
	}
}
