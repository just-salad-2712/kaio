package artifact

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"sync"

	"sigs.k8s.io/yaml"

	kaiocharts "github.com/just-salad-2712/kaio/charts"
	"github.com/just-salad-2712/kaio/internal/compat"
	charts "github.com/just-salad-2712/kaio/third_party/charts"
)

// EmbeddedScheme marks a chart vendored into the binary (ADR-0015):
// embedded://<directory under third_party/charts>.
const EmbeddedScheme = "embedded://"

// Pack returns the deterministic .tgz of the chart in directory dir of
// fsys (ADR-0015): entries sorted by path under <chart name>/, zero
// modification times, mode 0644, no owner names. Its sha256 is the
// compat-matrix digest of an embedded chart.
func Pack(fsys fs.FS, dir, chartName string) ([]byte, error) {
	var files []string
	err := fs.WalkDir(fsys, dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			files = append(files, p)
		} else if !d.IsDir() {
			return fmt.Errorf("%s: only regular files may be vendored", p)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("pack %s: %w", dir, err)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("pack %s: no files", dir)
	}
	sort.Strings(files)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf) // zero header: no name, no time
	tw := tar.NewWriter(gz)
	for _, f := range files {
		b, err := fs.ReadFile(fsys, f)
		if err != nil {
			return nil, fmt.Errorf("pack %s: %w", f, err)
		}
		name := path.Join(chartName, strings.TrimPrefix(strings.TrimPrefix(f, dir), "/"))
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(b)), Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
			return nil, fmt.Errorf("pack %s: %w", f, err)
		}
		if _, err := tw.Write(b); err != nil {
			return nil, fmt.Errorf("pack %s: %w", f, err)
		}
	}
	if err := tw.Close(); err != nil {
		return nil, fmt.Errorf("pack %s: %w", dir, err)
	}
	if err := gz.Close(); err != nil {
		return nil, fmt.Errorf("pack %s: %w", dir, err)
	}
	return buf.Bytes(), nil
}

// embedded packs a vendored chart. The directory must hold the chart at
// the matrix version, so a mismatch between vendored source and matrix
// entry fails like any digest mismatch.
func embedded(c compat.Chart) ([]byte, error) {
	if c.Name == kaiocharts.ServerChart {
		sc, b, err := serverChart()
		if err != nil {
			return nil, err
		}
		if c.Repo != sc.Repo || c.Version != sc.Version {
			return nil, fmt.Errorf("chart %s %s: this binary embeds %s %s", c.Name, c.Version, sc.Name, sc.Version)
		}
		return b, nil
	}
	dir := strings.TrimPrefix(c.Repo, EmbeddedScheme)
	if dir == "" || strings.ContainsAny(dir, "/\\") || dir != c.Name+"-"+c.Version {
		return nil, fmt.Errorf("chart %s %s: embedded repository must be %s%s-%s", c.Name, c.Version, EmbeddedScheme, c.Name, c.Version)
	}
	if _, err := fs.Stat(charts.FS, dir); err != nil {
		return nil, fmt.Errorf("chart %s %s: not vendored in this binary", c.Name, c.Version)
	}
	return Pack(charts.FS, dir, c.Name)
}

var serverChartOnce = sync.OnceValues(func() (compat.Chart, error) {
	b, err := Pack(kaiocharts.FS, kaiocharts.ServerChart, kaiocharts.ServerChart)
	if err != nil {
		return compat.Chart{}, err
	}
	raw, err := fs.ReadFile(kaiocharts.FS, kaiocharts.ServerChart+"/Chart.yaml")
	if err != nil {
		return compat.Chart{}, fmt.Errorf("kaio-server chart: %w", err)
	}
	var meta struct {
		Version string `json:"version"`
	}
	if err := yaml.Unmarshal(raw, &meta); err != nil {
		return compat.Chart{}, fmt.Errorf("kaio-server chart: Chart.yaml: %w", err)
	}
	if meta.Version == "" {
		return compat.Chart{}, errors.New("kaio-server chart: no version in Chart.yaml")
	}
	return compat.Chart{
		Name: kaiocharts.ServerChart, Repo: EmbeddedScheme + kaiocharts.ServerChart + "-" + meta.Version,
		Version: meta.Version, Digest: sha256Digest(b),
	}, nil
})

func serverChart() (compat.Chart, []byte, error) {
	c, err := serverChartOnce()
	if err != nil {
		return c, nil, err
	}
	b, err := Pack(kaiocharts.FS, kaiocharts.ServerChart, kaiocharts.ServerChart)
	return c, b, err
}

// ServerChart is the first-party kaio-server chart embedded in this
// binary (ADR-0018), with the digest of its deterministic package.
func ServerChart() (compat.Chart, error) { return serverChartOnce() }

func sha256Digest(b []byte) string {
	s := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(s[:])
}
