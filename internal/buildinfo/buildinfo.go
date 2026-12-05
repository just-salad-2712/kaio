// Package buildinfo exposes version metadata stamped into the binary at
// link time (see the Makefile's LDFLAGS) with fallbacks from the Go runtime.
package buildinfo

import (
	"runtime"
	"runtime/debug"
)

// Set via -ldflags "-X github.com/just-salad-2712/kaio/internal/buildinfo.version=...".
var (
	version = ""
	commit  = ""
	date    = ""
	// serverImage is the kaio-server image of this release by digest,
	// stamped into release CLI builds (ADR-0018).
	serverImage = ""
)

// ServerImage returns the kaio-server image stamped at release
// (repository@sha256:...), or "" in development builds.
func ServerImage() string { return serverImage }

// Info describes the running binary.
type Info struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	Date      string `json:"date"`
	GoVersion string `json:"goVersion"`
	Platform  string `json:"platform"`
}

// Get returns the build information of the running binary. Values not
// stamped at link time fall back to the module/VCS data embedded by the Go
// toolchain, and finally to "unknown" / "dev".
func Get() Info {
	return resolve(version, commit, date, readBuildInfo)
}

func readBuildInfo() (*debug.BuildInfo, bool) { return debug.ReadBuildInfo() }

func resolve(v, c, d string, read func() (*debug.BuildInfo, bool)) Info {
	if bi, ok := read(); ok && bi != nil {
		if v == "" && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			v = bi.Main.Version
		}
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				if c == "" {
					c = s.Value
				}
			case "vcs.time":
				if d == "" {
					d = s.Value
				}
			}
		}
	}
	return Info{
		Version:   orDefault(v, "dev"),
		Commit:    orDefault(c, "unknown"),
		Date:      orDefault(d, "unknown"),
		GoVersion: runtime.Version(),
		Platform:  runtime.GOOS + "/" + runtime.GOARCH,
	}
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
