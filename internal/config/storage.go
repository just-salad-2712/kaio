package config

import (
	"fmt"
	"sort"
	"strings"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/addons/storage"
)

// busyboxTag pins local-path's helper image to a release instead of
// upstream's "latest".
const busyboxTag = "1.37.0"

func storageTyped(p *v1alpha1.Platform) []controlled {
	s := p.Spec.Addons.Storage
	var out []controlled
	switch s.EffectiveProvider() {
	case v1alpha1.StorageAWSEBS:
		if s.AWSEBS != nil {
			out = append(out, controlled{"spec.addons.storage.awsEBS.serviceAccountRoleARN", storage.StorageValuesEBS + ".controller.serviceAccount.annotations",
				map[string]any{"eks.amazonaws.com/role-arn": s.AWSEBS.ServiceAccountRoleARN}})
		}
		// KAIO manages StorageClasses itself (spec 230 §4.1).
		out = append(out, controlled{"spec.addons.storage.classes", storage.StorageValuesEBS + ".storageClasses", []any{}})
	case v1alpha1.StorageLocalPath:
		out = append(out,
			controlled{"spec.addons.storage.classes", storage.StorageValuesLocalPath + ".storageClass.create", false},
			controlled{"spec.addons.storage.provider", storage.StorageValuesLocalPath + ".storageClass.provisionerName", storage.LocalPathProvisioner},
			controlled{"spec.addons.storage.provider", storage.StorageValuesLocalPath + ".helperImage.tag", busyboxTag},
		)
	}
	if s.Autoscale.IsEnabled() {
		ns := "monitoring"
		if m := p.Spec.Addons.Monitoring; m != nil && m.Namespace != "" {
			ns = m.Namespace
		}
		out = append(out,
			controlled{"wiring:monitoring", storage.StorageValuesAutoresizer + ".controller.args.prometheusURL", "http://prometheus-operated." + ns + ".svc:9090"},
			// The PVC mutating webhook (initial-resize groups) is not used and
			// would need its own certificates.
			controlled{"spec.addons.storage.autoscale", storage.StorageValuesAutoresizer + ".webhook.pvcMutatingWebhook.enabled", false},
		)
	}
	return out
}

// storageComponentDeployed maps the compat-matrix components of the storage
// bundle to the settings that deploy them.
func storageComponentDeployed(component string, p *v1alpha1.Platform) bool {
	s := p.Spec.Addons.Storage
	switch component {
	case "aws-ebs-csi-driver":
		return s.EffectiveProvider() == v1alpha1.StorageAWSEBS
	case "local-path-provisioner", "busybox":
		return s.EffectiveProvider() == v1alpha1.StorageLocalPath
	case "pvc-autoresizer":
		return s.Autoscale.IsEnabled()
	}
	return true
}

func storageProfile(p v1alpha1.Profile) map[string]any {
	if p == v1alpha1.ProfileProduction {
		return map[string]any{
			storage.StorageValuesEBS:         map[string]any{"controller": map[string]any{"replicaCount": 2}},
			storage.StorageValuesAutoresizer: map[string]any{"controller": map[string]any{"replicas": 2}},
		}
	}
	return map[string]any{
		storage.StorageValuesEBS:         map[string]any{"controller": map[string]any{"replicaCount": 1}},
		storage.StorageValuesAutoresizer: map[string]any{"controller": map[string]any{"replicas": 1, "podDisruptionBudget": map[string]any{"enabled": false}}},
	}
}

// ebsVolumeTypes are the EBS types the CSI driver accepts as `type`.
var ebsVolumeTypes = map[string]bool{"gp3": true, "gp2": true, "io1": true, "io2": true, "st1": true, "sc1": true, "standard": true}

// storageChecks validates spec.addons.storage (spec 230 §4.1, §4.2, §5).
func storageChecks(doc *document) Diagnostics {
	s := doc.platform.Spec.Addons.Storage
	if s == nil {
		return nil
	}
	var ds Diagnostics
	at := func(code Code, path, hint, format string, args ...any) {
		p := doc.positions[path]
		if p.Line == 0 {
			p = doc.positions["spec.addons.storage"]
		}
		ds = append(ds, Diagnostic{Code: code, Path: path, Line: p.Line, Column: p.Column, Message: fmt.Sprintf(format, args...), Hint: hint})
	}
	const base = "spec.addons.storage"
	provider := s.EffectiveProvider()

	if provider == v1alpha1.StorageAWSEBS && s.AWSEBS == nil {
		at(ESchemaRequired, base+".awsEBS", "set awsEBS.serviceAccountRoleARN (IRSA); static AWS keys are not accepted",
			"provider aws-ebs requires awsEBS.serviceAccountRoleARN")
	}
	if provider != v1alpha1.StorageAWSEBS && s.AWSEBS != nil {
		at(EStorageClass, base+".awsEBS", "remove awsEBS or set provider: aws-ebs", "awsEBS applies only to provider aws-ebs")
	}
	if provider == v1alpha1.StorageLocalPath && doc.platform.Spec.Profile == v1alpha1.ProfileProduction {
		at(WStorageLocalPathProd, base+".provider", "use a replicated CSI driver for production data",
			"local-path keeps data on a single node's disk; it is meant for development clusters")
	}

	for k := range s.Values {
		if k != storage.StorageValuesEBS && k != storage.StorageValuesLocalPath && k != storage.StorageValuesAutoresizer {
			at(EUnknownField, base+".values."+k, "put chart values under values.ebsCSI, values.localPath or values.autoresizer",
				"unknown storage values key %q", k)
		}
	}

	names := map[string]bool{}
	var defaults []string
	for i, c := range s.Classes {
		path := fmt.Sprintf("%s.classes[%d]", base, i)
		if names[c.Name] {
			at(EStorageClass, path+".name", "give each class a unique name", "duplicate StorageClass %q", c.Name)
		}
		names[c.Name] = true
		if c.Default != nil && *c.Default {
			defaults = append(defaults, c.Name)
		}
		switch {
		case provider == v1alpha1.StorageNone && c.Provisioner == "":
			at(ESchemaRequired, path+".provisioner", "name the CSI driver of the class, e.g. ebs.csi.aws.com",
				"provider none requires a provisioner for every class")
		case provider != v1alpha1.StorageNone && c.Provisioner != "":
			at(EStorageClass, path+".provisioner", "remove provisioner; provider "+provider+" sets it",
				"provisioner is set by provider %s", provider)
		}
		if c.VolumeBindingMode == "Immediate" {
			at(WStorageImmediateBinding, path+".volumeBindingMode", "use WaitForFirstConsumer so volumes are created in the zone of the pod",
				"Immediate binding can provision a volume in a zone where the pod cannot run")
		}
		if provider == v1alpha1.StorageAWSEBS {
			ebsClassChecks(c, path, at)
		}
	}
	if len(defaults) > 1 {
		at(EStorageClass, base+".classes", "mark exactly one class default: true",
			"%d classes are marked default: %s", len(defaults), strings.Join(defaults, ", "))
	}

	a := s.Autoscale
	if !a.IsEnabled() {
		return ds
	}
	if a.MaxSize == "" {
		at(ESchemaRequired, base+".autoscale.maxSize", "set autoscale.maxSize, e.g. 500Gi",
			"autoscale requires maxSize, the cap for every PVC limit")
	}
	if len(a.Classes) == 0 {
		at(ESchemaRequired, base+".autoscale.classes", "list the KAIO-managed StorageClasses where autoscale is allowed",
			"autoscale requires at least one class")
	}
	if m := doc.platform.Spec.Addons.Monitoring; m == nil || !m.IsEnabled() {
		at(EDependencyMissing, base+".autoscale", "enable spec.addons.monitoring or disable autoscale",
			"storage autoscale requires addon monitoring (kubelet volume metrics), which is not enabled")
	}
	for i, n := range a.Classes {
		path := fmt.Sprintf("%s.autoscale.classes[%d]", base, i)
		switch {
		case !names[n]:
			at(EStorageClass, path, "list only classes defined under storage.classes",
				"autoscale class %q is not a KAIO-managed StorageClass", n)
		case provider == v1alpha1.StorageLocalPath:
			at(EStorageExpansionUnsupported, path, "remove the class from autoscale.classes or use an expandable CSI driver",
				"local-path volumes cannot be expanded, so class %q cannot autoscale", n)
		case classExpansionOff(s, n):
			at(EStorageExpansionUnsupported, path, "set allowVolumeExpansion: true on the class",
				"class %q disables volume expansion", n)
		}
	}
	return ds
}

func classExpansionOff(s *v1alpha1.StorageAddon, name string) bool {
	for _, c := range s.Classes {
		if c.Name == name {
			return c.AllowVolumeExpansion != nil && !*c.AllowVolumeExpansion
		}
	}
	return false
}

// ebsClassChecks enforces encryption and known volume types (spec 230 §5).
func ebsClassChecks(c v1alpha1.StorageClassSpec, path string, at func(Code, string, string, string, ...any)) {
	keys := make([]string, 0, len(c.Parameters))
	for k := range c.Parameters {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := c.Parameters[k]
		switch strings.ToLower(k) {
		case "encrypted":
			if v != "true" {
				at(EStorageUnencrypted, path+".parameters."+k, "remove the parameter; KAIO always encrypts EBS volumes",
					"EBS classes must be encrypted")
			}
		case "type":
			if !ebsVolumeTypes[v] {
				at(EStorageClass, path+".parameters."+k, "use gp3, gp2, io1, io2, st1, sc1 or standard",
					"unknown EBS volume type")
			}
		case "kmskeyid":
			at(EStorageClass, path+".parameters."+k, "set awsEBS.kmsKeyID instead; KAIO adds it to every class",
				"kmsKeyId is set from awsEBS.kmsKeyID")
		}
	}
}
