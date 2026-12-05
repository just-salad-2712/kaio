package config

import (
	"testing"
)

// Spec 230 validation (AC2–AC4 and the §4.1 class rules).
func TestStorageValidation(t *testing.T) {
	t.Parallel()
	const mon = "    monitoring: {enabled: true}\n"
	const role = "awsEBS: {serviceAccountRoleARN: 'arn:aws:iam::111122223333:role/ebs-csi'}"
	tests := []struct {
		name  string
		spec  string
		wants []want
	}{
		{"local-path dev ok", "  addons:\n    storage: {enabled: true, provider: local-path, classes: [{name: local, default: true}]}\n", nil},
		{"aws-ebs with autoscale ok", "  addons:\n" + mon + "    storage: {enabled: true, provider: aws-ebs, " + role + ", classes: [{name: gp3, default: true, parameters: {type: gp3}}], autoscale: {enabled: true, maxSize: 500Gi, classes: [gp3]}}\n", nil},
		{"rightsizing prices may be numbers", "  addons:\n    storage:\n      enabled: true\n      rightsizing: {enabled: true, window: 14d, lowUsage: 30%, headroom: 50%, minSavings: 5, pricing: {currency: USD, perGiBMonth: {gp3: 0.08, gp2: 0.10}, gp3IOPSPerMonth: 0.005}}\n", nil},
		{"AC2: local-path cannot autoscale", "  addons:\n" + mon + "    storage: {enabled: true, provider: local-path, classes: [{name: local}], autoscale: {enabled: true, maxSize: 50Gi, classes: [local]}}\n",
			[]want{{code: EStorageExpansionUnsupported, path: "spec.addons.storage.autoscale.classes[0]"}}},
		{"expansion disabled cannot autoscale", "  addons:\n" + mon + "    storage: {enabled: true, provider: none, classes: [{name: x, provisioner: hostpath.csi.k8s.io, allowVolumeExpansion: false}], autoscale: {enabled: true, maxSize: 50Gi, classes: [x]}}\n",
			[]want{{code: EStorageExpansionUnsupported}}},
		{"AC3: autoscale needs monitoring and maxSize", "  addons:\n    storage: {enabled: true, provider: none, classes: [{name: x, provisioner: hostpath.csi.k8s.io}], autoscale: {enabled: true, classes: [x]}}\n",
			[]want{{code: ESchemaRequired, path: "spec.addons.storage.autoscale.maxSize"}, {code: EDependencyMissing, path: "spec.addons.storage.autoscale"}}},
		{"autoscale needs known classes", "  addons:\n" + mon + "    storage: {enabled: true, autoscale: {enabled: true, maxSize: 1Ti, classes: [foreign]}}\n",
			[]want{{code: EStorageClass, path: "spec.addons.storage.autoscale.classes[0]"}}},
		{"AC4: unencrypted EBS class", "  addons:\n    storage: {enabled: true, provider: aws-ebs, " + role + ", classes: [{name: gp3, parameters: {type: gp3, encrypted: 'false'}}]}\n",
			[]want{{code: EStorageUnencrypted, path: "spec.addons.storage.classes[0].parameters.encrypted"}}},
		{"AC4: static AWS keys", "  addons:\n    storage:\n      enabled: true\n      values: {ebsCSI: {awsAccessSecret: FAKE-SECRET-DO-NOT-USE}}\n",
			[]want{{code: ESecretInConfig}}},
		{"aws-ebs requires IRSA role", "  addons:\n    storage: {enabled: true, provider: aws-ebs}\n",
			[]want{{code: ESchemaRequired, path: "spec.addons.storage.awsEBS"}}},
		{"bad role ARN", "  addons:\n    storage: {enabled: true, provider: aws-ebs, awsEBS: {serviceAccountRoleARN: ebs-csi}}\n",
			[]want{{code: ESchemaType, path: "spec.addons.storage.awsEBS.serviceAccountRoleARN"}}},
		{"class rules", "  addons:\n    storage: {enabled: true, provider: aws-ebs, " + role + ", classes: [{name: a, default: true, provisioner: x.example.com, parameters: {type: gp9, kmsKeyId: k}}, {name: a, default: true, volumeBindingMode: Immediate}]}\n",
			[]want{
				{code: EStorageClass, path: "spec.addons.storage.classes"},
				{code: EStorageClass, path: "spec.addons.storage.classes[0].provisioner"},
				{code: EStorageClass, path: "spec.addons.storage.classes[0].parameters.type"},
				{code: EStorageClass, path: "spec.addons.storage.classes[0].parameters.kmsKeyId"},
				{code: EStorageClass, path: "spec.addons.storage.classes[1].name"},
				{code: WStorageImmediateBinding, path: "spec.addons.storage.classes[1].volumeBindingMode"},
			}},
		{"provider none needs provisioner", "  addons:\n    storage: {enabled: true, classes: [{name: x}]}\n",
			[]want{{code: ESchemaRequired, path: "spec.addons.storage.classes[0].provisioner"}}},
		{"local-path in production warns", "  profile: production\n  addons:\n    storage: {enabled: true, provider: local-path}\n",
			[]want{{code: WStorageLocalPathProd}}},
		{"values only under reserved keys", "  addons:\n    storage: {enabled: true, values: {replicaCount: 2}}\n",
			[]want{{code: EUnknownField, path: "spec.addons.storage.values.replicaCount"}}},
		{"awsEBS only with aws-ebs", "  addons:\n    storage: {enabled: true, provider: local-path, " + role + "}\n",
			[]want{{code: EStorageClass, path: "spec.addons.storage.awsEBS"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			check(t, Validate([]byte(header+"spec:\n"+tc.spec), Options{}).Diagnostics, tc.wants)
		})
	}
}
