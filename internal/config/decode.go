package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
)

// MaxFileSize bounds config and values files to keep parsing cheap.
const MaxFileSize = 1 << 20

// document is a decoded kaio.yaml plus source positions of every path.
type document struct {
	platform  *v1alpha1.Platform
	root      *yaml.Node
	positions map[string]pos
	// refPaths are typed fields tagged kaio:"ref" (Secret names, not values).
	refPaths map[string]bool
	// valuesFiles holds parsed valuesFiles per addon, in order.
	valuesFiles map[string][]valuesFile
}

// decode parses data strictly into a Platform. It reports every problem it
// finds instead of stopping at the first one. Values are never echoed.
func decode(data []byte) (*document, Diagnostics) {
	if len(data) > MaxFileSize {
		return nil, Diagnostics{{Code: EYAML, Message: fmt.Sprintf("file is larger than %d bytes", MaxFileSize)}}
	}
	root, diags := parseSingleDocument(data)
	if root == nil {
		return nil, diags
	}
	d := &decoder{positions: map[string]pos{}, refPaths: map[string]bool{}}
	p := &v1alpha1.Platform{}
	d.decode(reflect.ValueOf(p).Elem(), root, "", fieldTags{})
	return &document{
		platform: p, root: root, positions: d.positions, refPaths: d.refPaths,
		valuesFiles: map[string][]valuesFile{},
	}, append(diags, d.diags...)
}

// parseSingleDocument parses exactly one YAML document and returns its root
// mapping node.
func parseSingleDocument(data []byte) (*yaml.Node, Diagnostics) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var docs []*yaml.Node
	for {
		var n yaml.Node
		err := dec.Decode(&n)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, Diagnostics{yamlError(err)}
		}
		docs = append(docs, &n)
	}
	switch {
	case len(docs) == 0:
		return nil, Diagnostics{{Code: EYAML, Message: "file is empty", Hint: "run `kaio init` to create a starter file"}}
	case len(docs) > 1:
		n := docs[1]
		return nil, Diagnostics{{Code: EYAML, Line: n.Line, Column: n.Column, Message: "multiple YAML documents are not supported", Hint: "keep one Platform per file"}}
	}
	doc := docs[0]
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		return nil, Diagnostics{{Code: EYAML, Message: "file is empty"}}
	}
	return doc.Content[0], nil
}

var yamlLineRe = regexp.MustCompile(`line (\d+)`)

// yamlError converts a parser error without echoing source content.
func yamlError(err error) Diagnostic {
	msg := err.Error()
	line := 0
	if m := yamlLineRe.FindStringSubmatch(msg); m != nil {
		line, _ = strconv.Atoi(m[1])
	}
	// yaml.v3 messages may quote source text; keep only the generic part.
	if i := strings.Index(msg, ": "); i >= 0 && strings.HasPrefix(msg, "yaml: line") {
		msg = msg[i+2:]
	}
	msg = strings.TrimPrefix(msg, "yaml: ")
	if q := strings.IndexAny(msg, "`'\""); q >= 0 {
		msg = strings.TrimSpace(msg[:q])
	}
	return Diagnostic{Code: EYAML, Line: line, Column: 1, Message: "invalid YAML: " + msg}
}

type decoder struct {
	diags     Diagnostics
	positions map[string]pos
	refPaths  map[string]bool
}

func (d *decoder) errorf(code Code, n *yaml.Node, path, hint, format string, args ...any) {
	d.diags = append(d.diags, Diagnostic{
		Code: code, Path: path, Line: n.Line, Column: n.Column,
		Message: fmt.Sprintf(format, args...), Hint: hint,
	})
}

func joinPath(base, key string) string {
	if base == "" {
		return key
	}
	return base + "." + key
}

func (d *decoder) decode(v reflect.Value, n *yaml.Node, path string, tags fieldTags) {
	d.positions[path] = pos{n.Line, n.Column}
	if n.Kind == yaml.AliasNode || n.Anchor != "" {
		d.errorf(EYAML, n, path, "write the value out in full", "YAML anchors and aliases are not supported")
		return
	}
	if isNull(n) {
		return
	}
	if tags.free {
		d.decodeFree(v, n, path)
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		if tags.emptyIsUnset && n.Kind == yaml.MappingNode && len(n.Content) == 0 {
			return
		}
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		d.decode(v.Elem(), n, path, tags)
	case reflect.Struct:
		d.decodeStruct(v, n, path)
	case reflect.String:
		// Decimal fields (prices) may be written as YAML numbers.
		numeric := tags.format == "decimal" && n.Kind == yaml.ScalarNode && (n.Tag == "!!int" || n.Tag == "!!float")
		if !numeric && !d.expect(n, path, yaml.ScalarNode, "!!str", "a string", "quote the value, e.g. \"1.36\"") {
			return
		}
		v.SetString(n.Value)
		d.checkString(n, path, tags)
		if tags.ref && d.refPaths != nil {
			d.refPaths[path] = true
		}
	case reflect.Bool:
		if !d.expect(n, path, yaml.ScalarNode, "!!bool", "a boolean (true or false)", "") {
			return
		}
		b, _ := strconv.ParseBool(n.Value)
		v.SetBool(b)
	case reflect.Int:
		if !d.expect(n, path, yaml.ScalarNode, "!!int", "an integer", "") {
			return
		}
		i, err := strconv.Atoi(n.Value)
		if err != nil {
			d.errorf(ESchemaType, n, path, "", "must be an integer")
			return
		}
		if tags.hasMin && i < tags.min {
			d.errorf(ESchemaType, n, path, "", "must be at least %d", tags.min)
			return
		}
		if tags.hasMax && i > tags.max {
			d.errorf(ESchemaType, n, path, "", "must be at most %d", tags.max)
			return
		}
		v.SetInt(int64(i))
	case reflect.Slice:
		if !d.expect(n, path, yaml.SequenceNode, "", "a list", "") {
			return
		}
		s := reflect.MakeSlice(v.Type(), len(n.Content), len(n.Content))
		for i, c := range n.Content {
			d.decode(s.Index(i), c, fmt.Sprintf("%s[%d]", path, i), fieldTags{enum: tags.enum, format: tags.format})
		}
		v.Set(s)
	case reflect.Map:
		if !d.expect(n, path, yaml.MappingNode, "", "a mapping", "") {
			return
		}
		m := reflect.MakeMapWithSize(v.Type(), len(n.Content)/2)
		d.eachPair(n, path, func(k, val *yaml.Node, p string) {
			e := reflect.New(v.Type().Elem()).Elem()
			d.decode(e, val, p, fieldTags{enum: tags.enum, format: tags.format})
			m.SetMapIndex(reflect.ValueOf(k.Value), e)
		})
		v.Set(m)
	default:
		d.errorf(ESchemaType, n, path, "", "unsupported field type %s", v.Kind())
	}
}

func isNull(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && n.Tag == "!!null"
}

func (d *decoder) expect(n *yaml.Node, path string, kind yaml.Kind, tag, what, hint string) bool {
	if n.Kind != kind || (tag != "" && n.Tag != tag) {
		if kind != yaml.ScalarNode || n.Kind != yaml.ScalarNode {
			hint = ""
		}
		d.errorf(ESchemaType, n, path, hint, "must be %s, got %s", what, describe(n))
		return false
	}
	return true
}

func describe(n *yaml.Node) string {
	switch n.Kind {
	case yaml.MappingNode:
		return "a mapping"
	case yaml.SequenceNode:
		return "a list"
	case yaml.ScalarNode:
		switch n.Tag {
		case "!!int", "!!float":
			return "a number"
		case "!!bool":
			return "a boolean"
		case "!!str":
			return "a string"
		}
	}
	return "an unsupported value"
}

// eachPair iterates a mapping, rejecting duplicate and non-string keys.
func (d *decoder) eachPair(n *yaml.Node, path string, fn func(k, v *yaml.Node, p string)) {
	seen := map[string]bool{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if k.Kind != yaml.ScalarNode || k.Tag == "!!merge" {
			d.errorf(EYAML, k, path, "", "mapping keys must be plain strings")
			continue
		}
		p := joinPath(path, k.Value)
		if seen[k.Value] {
			d.errorf(EYAML, k, p, "remove one of the entries", "duplicate key")
			continue
		}
		seen[k.Value] = true
		d.positions[p] = pos{k.Line, k.Column}
		fn(k, v, p)
	}
}

func (d *decoder) decodeStruct(v reflect.Value, n *yaml.Node, path string) {
	if !d.expect(n, path, yaml.MappingNode, "", "a mapping", "") {
		return
	}
	info := structInfoFor(v.Type())
	present := map[string]bool{}
	d.eachPair(n, path, func(k, val *yaml.Node, p string) {
		f, ok := info.byName[k.Value]
		if !ok {
			if info.addons {
				d.errorf(EUnknownAddon, k, p, "known addons: "+strings.Join(info.names, ", "), "unknown addon %q", k.Value)
			} else {
				d.errorf(EUnknownField, k, p, closest(k.Value, info.names), "unknown field %q", k.Value)
			}
			return
		}
		present[f.name] = true
		d.decode(v.FieldByIndex(f.index), val, p, f.tags)
	})
	for _, f := range info.fields {
		if f.tags.required && !present[f.name] {
			d.errorf(ESchemaRequired, n, joinPath(path, f.name), "", "missing required field %q", f.name)
		}
	}
}

// decodeFree decodes an arbitrary YAML subtree (Helm values).
func (d *decoder) decodeFree(v reflect.Value, n *yaml.Node, path string) {
	if !d.expect(n, path, yaml.MappingNode, "", "a mapping", "") {
		return
	}
	if d.checkFreeTree(n, path) {
		return
	}
	m := map[string]any{}
	if err := n.Decode(&m); err != nil {
		d.errorf(EYAML, n, path, "", "cannot decode values")
		return
	}
	v.Set(reflect.ValueOf(m))
}

// checkFreeTree records positions inside a free-form subtree and reports
// aliases, merge keys and duplicate keys. It returns true on error.
func (d *decoder) checkFreeTree(n *yaml.Node, path string) bool {
	d.positions[path] = pos{n.Line, n.Column}
	if n.Kind == yaml.AliasNode || n.Anchor != "" {
		d.errorf(EYAML, n, path, "write the value out in full", "YAML anchors and aliases are not supported")
		return true
	}
	bad := false
	switch n.Kind {
	case yaml.MappingNode:
		before := len(d.diags)
		d.eachPair(n, path, func(_, v *yaml.Node, p string) {
			if d.checkFreeTree(v, p) {
				bad = true
			}
		})
		bad = bad || len(d.diags) > before
	case yaml.SequenceNode:
		for i, c := range n.Content {
			if d.checkFreeTree(c, fmt.Sprintf("%s[%d]", path, i)) {
				bad = true
			}
		}
	}
	return bad
}

// ---- string constraints ----

var formats = map[string]struct {
	re   *regexp.Regexp
	max  int
	desc string
}{
	"dns1123":          {regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`), 63, "a DNS-1123 label (lowercase alphanumerics and '-', max 63 chars)"},
	"dns1123subdomain": {regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`), 253, "a DNS-1123 subdomain"},
	"duration":         {regexp.MustCompile(`^[0-9]+(ms|s|m|h|d|w|y)$`), 32, "a duration such as 15d or 48h"},
	"quantity":         {regexp.MustCompile(`^[0-9]+(\.[0-9]+)?(Ki|Mi|Gi|Ti|Pi|Ei|k|M|G|T|P|E)?$`), 32, "a quantity such as 50Gi"},
	"k8sMinor":         {regexp.MustCompile(`^1\.[0-9]{1,3}$`), 8, `a Kubernetes minor version such as "1.36"`},
	"url":              {regexp.MustCompile(`^https://[^\s/@]+(/\S*)?$`), 2048, "an https:// URL without credentials"},
	"imageMirror":      {regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]+)?(/[a-z0-9]([a-z0-9._-]*[a-z0-9])?)*$`), 255, "a registry host with an optional path, without scheme, such as registry.example.com/kaio"},
	"ociRepo":          {regexp.MustCompile(`^oci://[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]+)?(/[a-z0-9]([a-z0-9._-]*[a-z0-9])?)*$`), 255, "an oci:// registry path such as oci://registry.example.com/charts"},
	"awsRoleARN":       {regexp.MustCompile(`^arn:aws(-[a-z]+)*:iam::[0-9]{12}:role/[A-Za-z0-9+=,.@_/-]{1,512}$`), 600, "an IAM role ARN such as arn:aws:iam::111122223333:role/ebs-csi"},
	"awsKMSKey":        {regexp.MustCompile(`^(arn:aws(-[a-z]+)*:kms:[a-z0-9-]+:[0-9]{12}:(key|alias)/[A-Za-z0-9/_-]+|alias/[A-Za-z0-9/_-]+|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|mrk-[0-9a-f]{32})$`), 2048, "a KMS key ID, key ARN, alias or alias ARN"},
	"csiName":          {regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(/[a-z0-9]([a-z0-9._-]*[a-z0-9])?)?$`), 253, "a provisioner name such as ebs.csi.aws.com or rancher.io/local-path"},
	"percent":          {regexp.MustCompile(`^([0-9]|[1-9][0-9]|100)%$`), 4, "a percentage such as 20%"},
	"decimal":          {regexp.MustCompile(`^[0-9]{1,9}(\.[0-9]{1,6})?$`), 16, "a non-negative decimal number such as 0.08"},
	"currency":         {regexp.MustCompile(`^[A-Z]{3}$`), 3, "an ISO 4217 currency code such as USD"},
	"spdx":             {regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+-]*$`), 64, "an SPDX license identifier such as AGPL-3.0-only"},
}

// FormatPattern returns the regular expression (RE2 and ECMA-262
// compatible), maximum length and description of a `kaio:"format=..."` tag.
func FormatPattern(name string) (pattern string, maxLen int, desc string, ok bool) {
	f, ok := formats[name]
	if !ok {
		return "", 0, "", false
	}
	return f.re.String(), f.max, f.desc, true
}

// FieldTags describes the `kaio` struct tag of a field.
type FieldTags struct {
	Required bool
	Free     bool
	Ref      bool
	Enum     []string
	Format   string
	HasMin   bool
	Min      int
	HasMax   bool
	Max      int
	// EmptyIsUnset: an empty mapping means "not set".
	EmptyIsUnset bool
}

// ParseFieldTags parses a `kaio` struct tag.
func ParseFieldTags(tag string) FieldTags {
	t := parseTags(tag)
	return FieldTags{
		Required: t.required, Free: t.free, Ref: t.ref, Enum: t.enum, Format: t.format,
		HasMin: t.hasMin, Min: t.min, HasMax: t.hasMax, Max: t.max, EmptyIsUnset: t.emptyIsUnset,
	}
}

func (d *decoder) checkString(n *yaml.Node, path string, t fieldTags) {
	s := n.Value
	if t.required && s == "" {
		d.errorf(ESchemaRequired, n, path, "", "must not be empty")
		return
	}
	if len(t.enum) > 0 && !containsString(t.enum, s) {
		d.errorf(ESchemaEnum, n, path, "allowed: "+strings.Join(t.enum, ", "), "unsupported value")
		return
	}
	if t.format != "" && s != "" {
		f := formats[t.format]
		if len(s) > f.max || !f.re.MatchString(s) {
			d.errorf(ESchemaType, n, path, "", "must be %s", f.desc)
		}
	}
}

func containsString(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// closest suggests a known field name for a typo.
func closest(name string, names []string) string {
	best, bestD := "", 3
	for _, n := range names {
		if dd := levenshtein(strings.ToLower(name), strings.ToLower(n)); dd < bestD {
			best, bestD = n, dd
		}
	}
	if best == "" {
		return "known fields: " + strings.Join(names, ", ")
	}
	return fmt.Sprintf("did you mean %q?", best)
}

func levenshtein(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}

// ---- struct metadata from tags ----

type fieldTags struct {
	required bool
	free     bool
	ref      bool
	enum     []string
	format   string
	hasMin   bool
	min      int
	hasMax   bool
	max      int
	// emptyIsUnset: an empty mapping leaves a pointer field nil.
	emptyIsUnset bool
}

type fieldInfo struct {
	name  string
	index []int
	tags  fieldTags
}

type structInfo struct {
	fields []fieldInfo
	byName map[string]fieldInfo
	names  []string
	addons bool
}

var structCache sync.Map // reflect.Type -> *structInfo

func structInfoFor(t reflect.Type) *structInfo {
	if si, ok := structCache.Load(t); ok {
		return si.(*structInfo) //nolint:forcetypeassert // cache only stores *structInfo
	}
	si := &structInfo{byName: map[string]fieldInfo{}, addons: t == reflect.TypeFor[v1alpha1.Addons]()}
	collectFields(t, nil, si)
	for _, f := range si.fields {
		si.byName[f.name] = f
		si.names = append(si.names, f.name)
	}
	sort.Strings(si.names)
	structCache.Store(t, si)
	return si
}

func collectFields(t reflect.Type, index []int, si *structInfo) {
	for i := range t.NumField() {
		sf := t.Field(i)
		if !sf.IsExported() {
			continue
		}
		idx := append(append([]int{}, index...), i)
		name, opts, _ := strings.Cut(sf.Tag.Get("json"), ",")
		if sf.Anonymous && strings.Contains(opts, "inline") {
			collectFields(sf.Type, idx, si)
			continue
		}
		if name == "" || name == "-" {
			continue
		}
		si.fields = append(si.fields, fieldInfo{name: name, index: idx, tags: parseTags(sf.Tag.Get("kaio"))})
	}
}

func parseTags(s string) fieldTags {
	var t fieldTags
	for _, part := range strings.Split(s, ",") {
		k, v, _ := strings.Cut(part, "=")
		switch k {
		case "required":
			t.required = true
		case "free":
			t.free = true
		case "ref":
			t.ref = true
		case "enum":
			t.enum = strings.Split(v, "|")
		case "format":
			t.format = v
		case "min":
			t.min, _ = strconv.Atoi(v)
			t.hasMin = true
		case "max":
			t.max, _ = strconv.Atoi(v)
			t.hasMax = true
		case "emptyIsUnset":
			t.emptyIsUnset = true
		}
	}
	return t
}
