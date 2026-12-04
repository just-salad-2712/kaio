package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

// errExternalPath means a referenced path escapes the config directory.
var errExternalPath = errors.New("path is outside the config directory")

// confine resolves rel against base and, unless allowExternal, rejects
// paths that escape base lexically (checked before any filesystem access)
// or through symlinks. A missing target is reported as fs.ErrNotExist.
func confine(base, rel string, allowExternal bool) (string, error) {
	p := rel
	if !filepath.IsAbs(p) {
		p = filepath.Join(base, p)
	}
	p = filepath.Clean(p)
	if allowExternal {
		if _, err := os.Lstat(p); err != nil {
			return "", fmt.Errorf("stat: %w", err)
		}
		return p, nil
	}
	absBase, err := filepath.Abs(base)
	if err != nil {
		return "", fmt.Errorf("resolve config directory: %w", err)
	}
	absP, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("resolve path: %w", err)
	}
	if !within(absBase, absP) {
		return "", errExternalPath
	}
	realBase, err := filepath.EvalSymlinks(absBase)
	if err != nil {
		return "", fmt.Errorf("resolve config directory: %w", err)
	}
	realP, err := filepath.EvalSymlinks(absP)
	if err != nil {
		return "", fmt.Errorf("resolve path: %w", err)
	}
	if !within(realBase, realP) {
		return "", errExternalPath
	}
	return realP, nil
}

func within(base, p string) bool {
	rel, err := filepath.Rel(base, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// checkPaths validates valuesFiles and knowledge.dirs, scans values files
// for secrets, and returns diagnostics. It only touches the filesystem when
// opts.BaseDir is set.
func checkPaths(doc *document, opts Options) Diagnostics {
	if opts.BaseDir == "" {
		return nil
	}
	var ds Diagnostics
	at := func(code Code, path, hint, msg string) {
		p := doc.positions[path]
		ds = append(ds, Diagnostic{Code: code, Path: path, Line: p.Line, Column: p.Column, Message: msg, Hint: hint})
	}
	pathErr := func(path string, err error, mustExist bool) {
		switch {
		case errors.Is(err, errExternalPath):
			at(EPathExternal, path, "keep referenced files next to kaio.yaml or pass --allow-external-paths", "path is outside the config directory")
		case errors.Is(err, fs.ErrNotExist):
			if mustExist {
				at(EFileNotFound, path, "", "file not found")
			}
		default:
			at(EFileNotFound, path, "", "cannot access path")
		}
	}

	for _, a := range declaredAddons(&doc.platform.Spec.Addons) {
		for i, f := range a.common.ValuesFiles {
			path := fmt.Sprintf("spec.addons.%s.valuesFiles[%d]", a.name, i)
			real, err := confine(opts.BaseDir, f, opts.AllowExternalPaths)
			if err != nil {
				pathErr(path, err, true)
				continue
			}
			vf, vds := checkValuesFile(real, f)
			ds = append(ds, vds...)
			if vf != nil {
				doc.valuesFiles[a.name] = append(doc.valuesFiles[a.name], *vf)
			}
		}
	}
	if k := doc.platform.Spec.Knowledge; k != nil {
		for i, d := range k.Dirs {
			if _, err := confine(opts.BaseDir, d, opts.AllowExternalPaths); err != nil {
				pathErr(fmt.Sprintf("spec.knowledge.dirs[%d]", i), err, false)
			}
		}
	}
	return ds
}

// valuesFile is a parsed Helm values file referenced from kaio.yaml.
type valuesFile struct {
	display string // as written in kaio.yaml
	root    *yaml.Node
	values  map[string]any
}

// checkValuesFile parses a Helm values file and scans it for secrets.
// Diagnostics carry the values file name (as written in kaio.yaml).
func checkValuesFile(real, display string) (*valuesFile, Diagnostics) {
	withFile := func(ds Diagnostics) Diagnostics {
		for i := range ds {
			ds[i].File = display
		}
		return ds
	}
	data, err := readBounded(real)
	if err != nil {
		return nil, Diagnostics{{Code: EFileNotFound, File: display, Message: err.Error()}}
	}
	root, diags := parseSingleDocument(data)
	if root == nil {
		return nil, withFile(diags)
	}
	d := &decoder{positions: map[string]pos{}}
	if d.checkFreeTree(root, ""); len(d.diags) > 0 {
		return nil, withFile(d.diags)
	}
	if root.Kind != yaml.MappingNode {
		return nil, Diagnostics{{Code: ESchemaType, File: display, Line: root.Line, Column: root.Column, Message: "values file must contain a mapping"}}
	}
	if ds := scanSecrets(root, "", nil); len(ds) > 0 {
		return nil, withFile(ds)
	}
	vals := map[string]any{}
	if err := root.Decode(&vals); err != nil {
		return nil, Diagnostics{{Code: EYAML, File: display, Message: "cannot decode values file"}}
	}
	return &valuesFile{display: display, root: root, values: vals}, nil
}
