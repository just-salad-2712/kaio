package v1alpha1

// Group, version and kind of the kaio.yaml document.
const (
	APIVersion = "kaio.io/v1alpha1"
	Kind       = "Platform"
)

// Struct tags used by the KAIO config decoder and JSON Schema generator:
//
//	json:"name,omitempty"   field name (omitempty: optional)
//	kaio:"required"         field must be present
//	kaio:"enum=a|b|c"       allowed string values
//	kaio:"format=dns1123"   string format, checked when non-empty
//	                        (dns1123, dns1123subdomain, duration, quantity, k8sMinor, url, spdx);
//	                        on a list, enum and format apply to each element
//	kaio:"min=1,max=65535"  bounds for integers
//	kaio:"emptyIsUnset"     an empty mapping ({}) means the field is not set
//	kaio:"free"             arbitrary YAML (Helm values escape hatch)
//	kaio:"ref"              holds the name of a Secret, never its contents

// Platform is the root object of a kaio.yaml file.
type Platform struct {
	APIVersion string       `json:"apiVersion" kaio:"required,enum=kaio.io/v1alpha1"`
	Kind       string       `json:"kind" kaio:"required,enum=Platform"`
	Metadata   ObjectMeta   `json:"metadata" kaio:"required"`
	Spec       PlatformSpec `json:"spec" kaio:"required"`
}

// ObjectMeta identifies the platform.
type ObjectMeta struct {
	// Name of the platform, a DNS-1123 label.
	Name string `json:"name" kaio:"required,format=dns1123"`
	// Labels are free-form key/value pairs.
	Labels map[string]string `json:"labels,omitempty"`
}

// Profile selects a set of defaults.
type Profile string

// Profiles.
const (
	ProfileDev        Profile = "dev"
	ProfileProduction Profile = "production"
)

// PlatformSpec is the desired addon platform.
type PlatformSpec struct {
	Profile   Profile        `json:"profile,omitempty" kaio:"enum=dev|production"`
	Cluster   *ClusterSpec   `json:"cluster,omitempty"`
	Registry  *RegistrySpec  `json:"registry,omitempty"`
	Delivery  *DeliverySpec  `json:"delivery,omitempty"`
	Addons    Addons         `json:"addons,omitempty"`
	Knowledge *KnowledgeSpec `json:"knowledge,omitempty"`
	Audit     *AuditSpec     `json:"audit,omitempty"`
	Server    *ServerSpec    `json:"server,omitempty"`
	Metrics   *MetricsSpec   `json:"metrics,omitempty"`
	Policy    *PolicySpec    `json:"policy,omitempty"`
}

// ClusterSpec selects the target cluster.
type ClusterSpec struct {
	// Context is the kubeconfig context; default is the current context.
	Context string `json:"context,omitempty"`
	// KubernetesVersion ("1.36") enables offline compat checks in validate.
	KubernetesVersion string `json:"kubernetesVersion,omitempty" kaio:"format=k8sMinor"`
}

// RegistrySpec configures image and chart mirrors for air-gapped clusters.
type RegistrySpec struct {
	// ImageMirror replaces the registry host of every image; the repository
	// path is kept (quay.io/jetstack/x → <imageMirror>/jetstack/x).
	ImageMirror string `json:"imageMirror,omitempty" kaio:"format=imageMirror"`
	// ChartMirror is the OCI repository every chart is pulled from as
	// <chartMirror>/<chart>:<version>.
	ChartMirror   string     `json:"chartMirror,omitempty" kaio:"format=ociRepo"`
	PullSecretRef *ObjectRef `json:"pullSecretRef,omitempty"`
}

// ObjectRef references an in-cluster object by name. It never carries contents.
type ObjectRef struct {
	Name string `json:"name" kaio:"required,format=dns1123subdomain"`
}

// DeliveryMode selects how changes reach the cluster.
type DeliveryMode string

// Delivery modes (spec 210 / ADR-0009).
const (
	DeliveryDirect DeliveryMode = "direct"
	DeliveryGitOps DeliveryMode = "gitops"
)

// DeliverySpec configures delivery.
type DeliverySpec struct {
	Mode   DeliveryMode `json:"mode,omitempty" kaio:"enum=direct|gitops"`
	ArgoCD *ArgoCDSpec  `json:"argocd,omitempty"`
}

// ArgoCDSpec configures `kaio render --format argocd` (spec 210 §4.1).
type ArgoCDSpec struct {
	// Namespace where Application objects live (default argocd).
	Namespace string `json:"namespace,omitempty" kaio:"format=dns1123"`
	// Project is the Argo CD AppProject (default "default").
	Project string `json:"project,omitempty"`
	// Destination is the target cluster API URL (default in-cluster).
	Destination string `json:"destination,omitempty" kaio:"format=url"`
	// RepoURL is the Git repository holding the rendered output.
	RepoURL string `json:"repoURL" kaio:"required,format=url"`
	// Path inside RepoURL where the output is committed.
	Path string `json:"path" kaio:"required"`
}

// Addons holds the per-addon configuration. Keys are addon names.
type Addons struct {
	CertManager *CertManagerAddon `json:"cert-manager,omitempty"`
	Monitoring  *MonitoringAddon  `json:"monitoring,omitempty"`
	KEDA        *KEDAAddon        `json:"keda,omitempty"`
	Kyverno     *KyvernoAddon     `json:"kyverno,omitempty"`
	Storage     *StorageAddon     `json:"storage,omitempty"`
}

// AddonCommon holds fields every addon accepts (spec 100 §4.2).
type AddonCommon struct {
	Enabled     *bool          `json:"enabled,omitempty"`
	Version     string         `json:"version,omitempty"`
	Namespace   string         `json:"namespace,omitempty" kaio:"format=dns1123"`
	Values      map[string]any `json:"values,omitempty" kaio:"free"`
	ValuesFiles []string       `json:"valuesFiles,omitempty"`
}

// IsEnabled reports whether the addon is enabled (default false).
func (c *AddonCommon) IsEnabled() bool { return c != nil && c.Enabled != nil && *c.Enabled }

// CertManagerAddon configures cert-manager.
type CertManagerAddon struct {
	AddonCommon `json:",inline"`
	// DefaultIssuer names the issuer used for user-facing TLS created by
	// KAIO (e.g. kaio-server). Must be one of Issuers.
	DefaultIssuer string `json:"defaultIssuer,omitempty" kaio:"format=dns1123subdomain"`
	// Issuers are rendered as KAIO-managed ClusterIssuers (spec 220).
	Issuers []Issuer `json:"issuers,omitempty"`
}

// KEDAAddon configures KEDA.
type KEDAAddon struct {
	AddonCommon `json:",inline"`
}

// MonitoringAddon configures kube-prometheus-stack.
type MonitoringAddon struct {
	AddonCommon `json:",inline"`
	Retention   string       `json:"retention,omitempty" kaio:"format=duration"`
	Storage     *StorageSpec `json:"storage,omitempty"`
	Grafana     *GrafanaSpec `json:"grafana,omitempty"`
}

// GrafanaSpec toggles the Grafana component of kube-prometheus-stack.
// Grafana is AGPL-3.0; organizations that deny AGPL disable it (ADR-0014).
type GrafanaSpec struct {
	// Enabled deploys Grafana (default true).
	Enabled *bool `json:"enabled,omitempty"`
	// AdminSecretRef names an existing Secret (keys admin-user,
	// admin-password) in the monitoring namespace. Without it the chart
	// generates a password, which `kaio render` refuses to write to Git
	// (spec 210 §4.5).
	AdminSecretRef *ObjectRef `json:"adminSecretRef,omitempty"`
}

// StorageSpec configures persistent storage.
type StorageSpec struct {
	Size             string `json:"size,omitempty" kaio:"format=quantity"`
	StorageClassName string `json:"storageClassName,omitempty"`
}

// KyvernoAddon configures Kyverno and its Pod Security policies.
type KyvernoAddon struct {
	AddonCommon `json:",inline"`
	PodSecurity *PodSecuritySpec `json:"podSecurity,omitempty"`
}

// PodSecuritySpec selects the upstream Pod Security policy set.
type PodSecuritySpec struct {
	Level string `json:"level,omitempty" kaio:"enum=baseline|restricted|none"`
	Mode  string `json:"mode,omitempty" kaio:"enum=Audit|Enforce"`
}

// Storage providers (spec 230 §4.1).
const (
	StorageAWSEBS    = "aws-ebs"
	StorageLocalPath = "local-path"
	StorageNone      = "none"
)

// StorageAddon configures CSI drivers, StorageClasses and PVC autoscaling
// (spec 230).
type StorageAddon struct {
	AddonCommon `json:",inline"`
	// Provider selects the CSI driver KAIO installs (default none).
	Provider    string             `json:"provider,omitempty" kaio:"enum=aws-ebs|local-path|none"`
	AWSEBS      *AWSEBSSpec        `json:"awsEBS,omitempty"`
	Classes     []StorageClassSpec `json:"classes,omitempty"`
	Autoscale   *AutoscaleSpec     `json:"autoscale,omitempty"`
	Rightsizing *RightsizingSpec   `json:"rightsizing,omitempty"`
}

// AWSEBSSpec configures the aws-ebs-csi-driver (EKS, IRSA only).
type AWSEBSSpec struct {
	// ServiceAccountRoleARN is the IAM role for IRSA (an identifier, not a secret).
	ServiceAccountRoleARN string `json:"serviceAccountRoleARN" kaio:"required,format=awsRoleARN"`
	// KMSKeyID is an optional customer-managed key; empty uses the AWS-managed key.
	KMSKeyID string `json:"kmsKeyID,omitempty" kaio:"format=awsKMSKey"`
}

// StorageClassSpec is a KAIO-managed StorageClass.
type StorageClassSpec struct {
	Name    string `json:"name" kaio:"required,format=dns1123subdomain"`
	Default *bool  `json:"default,omitempty"`
	// Provisioner is required with provider none; other providers set it.
	Provisioner string            `json:"provisioner,omitempty" kaio:"format=csiName"`
	Parameters  map[string]string `json:"parameters,omitempty"`
	// ReclaimPolicy defaults to Retain in profile production, Delete in dev.
	ReclaimPolicy string `json:"reclaimPolicy,omitempty" kaio:"enum=Retain|Delete"`
	// AllowVolumeExpansion defaults to true when the provider supports it.
	AllowVolumeExpansion *bool  `json:"allowVolumeExpansion,omitempty"`
	VolumeBindingMode    string `json:"volumeBindingMode,omitempty" kaio:"enum=WaitForFirstConsumer|Immediate"`
}

// AutoscaleSpec configures PVC autoscaling with pvc-autoresizer.
type AutoscaleSpec struct {
	Enabled *bool `json:"enabled,omitempty"`
	// MaxSize caps resize.topolvm.io/storage_limit on PVCs of Classes.
	MaxSize string `json:"maxSize,omitempty" kaio:"format=quantity"`
	// Classes are KAIO-managed StorageClasses where autoscale is allowed.
	Classes []string `json:"classes,omitempty" kaio:"format=dns1123subdomain"`
}

// EffectiveProvider returns the provider, default none.
func (s *StorageAddon) EffectiveProvider() string {
	if s == nil || s.Provider == "" {
		return StorageNone
	}
	return s.Provider
}

// IsEnabled reports whether autoscale is on (default false).
func (a *AutoscaleSpec) IsEnabled() bool { return a != nil && a.Enabled != nil && *a.Enabled }

// RightsizingSpec configures read-only rightsizing recommendations (spec 230 §4.5).
type RightsizingSpec struct {
	Enabled    *bool        `json:"enabled,omitempty"`
	Window     string       `json:"window,omitempty" kaio:"format=duration"`
	LowUsage   string       `json:"lowUsage,omitempty" kaio:"format=percent"`
	Headroom   string       `json:"headroom,omitempty" kaio:"format=percent"`
	MinSavings string       `json:"minSavings,omitempty" kaio:"format=decimal"`
	Pricing    *PricingSpec `json:"pricing,omitempty"`
}

// PricingSpec holds user-supplied prices; KAIO never looks prices up.
type PricingSpec struct {
	Currency                   string            `json:"currency,omitempty" kaio:"format=currency"`
	PerGiBMonth                map[string]string `json:"perGiBMonth,omitempty" kaio:"format=decimal"`
	GP3IOPSPerMonth            string            `json:"gp3IOPSPerMonth,omitempty" kaio:"format=decimal"`
	GP3ThroughputMiBpsPerMonth string            `json:"gp3ThroughputMiBpsPerMonth,omitempty" kaio:"format=decimal"`
}

// KnowledgeSpec configures local knowledge sources.
type KnowledgeSpec struct {
	// Dirs are local runbook directories, relative to the config file.
	Dirs []string `json:"dirs,omitempty"`
}

// AuditSink selects where audit records go.
type AuditSink string

// Audit sinks.
const (
	AuditStdout AuditSink = "stdout"
	AuditFile   AuditSink = "file"
)

// AuditSpec configures the audit sink.
type AuditSpec struct {
	Sink AuditSink `json:"sink,omitempty" kaio:"enum=stdout|file"`
	Path string    `json:"path,omitempty"`
}

// ServerSpec configures the built-in kaio-server component (spec 500 §4.1).
type ServerSpec struct {
	Enabled  *bool `json:"enabled,omitempty"`
	Replicas *int  `json:"replicas,omitempty" kaio:"min=1"`
	// Image is the kaio-server image by digest (repository@sha256:...);
	// release binaries default to the image of their release (ADR-0018).
	Image        string         `json:"image,omitempty"`
	ScanInterval string         `json:"scanInterval,omitempty" kaio:"format=duration"`
	TLS          *ServerTLS     `json:"tls,omitempty"`
	Auth         *ServerAuth    `json:"auth,omitempty"`
	Ingress      *ServerIngress `json:"ingress,omitempty"`
}

// ServerTLS selects how the server certificate is obtained.
type ServerTLS struct {
	// CertManager issues the certificate via cert-manager (wiring).
	CertManager *bool `json:"certManager,omitempty"`
	// SecretName references an existing TLS Secret (reference only).
	SecretName string `json:"secretName,omitempty" kaio:"ref,format=dns1123subdomain"`
}

// ServerAuthMode selects how users authenticate to kaio-server.
type ServerAuthMode string

// Server auth modes.
const (
	AuthOIDC       ServerAuthMode = "oidc"
	AuthKubernetes ServerAuthMode = "kubernetes"
)

// ServerAuth configures authentication and authorization.
type ServerAuth struct {
	// Mode defaults to kubernetes (TokenReview).
	Mode ServerAuthMode `json:"mode,omitempty" kaio:"enum=oidc|kubernetes"`
	// AllowedGroups are the groups whose members may view (both modes);
	// required when the server is enabled: there is no implicit allow-all.
	AllowedGroups []string  `json:"allowedGroups,omitempty"`
	OIDC          *OIDCSpec `json:"oidc,omitempty"`
}

// OIDCSpec configures OIDC login (ADR-0019). Secrets are only referenced;
// the chart mounts them into the pods.
type OIDCSpec struct {
	IssuerURL string `json:"issuerURL" kaio:"required,format=url"`
	ClientID  string `json:"clientID" kaio:"required"`
	// ClientSecretRef names a Secret with entry client-secret; omit it for
	// a public client (PKCE only).
	ClientSecretRef *ObjectRef `json:"clientSecretRef,omitempty"`
	// SessionKeyRef names a Secret with entry key (at least 32 bytes) that
	// seals session cookies; required in oidc mode.
	SessionKeyRef *ObjectRef `json:"sessionKeyRef,omitempty"`
	// RedirectURL defaults to https://<ingress.host>/oauth2/callback.
	RedirectURL string `json:"redirectURL,omitempty" kaio:"format=url"`
	// GroupsClaim is the ID token claim with the user's groups (default groups).
	GroupsClaim string `json:"groupsClaim,omitempty"`
	// Scopes are requested besides openid (default email, profile).
	Scopes []string `json:"scopes,omitempty"`
}

// ServerIngress optionally exposes the server through an Ingress.
type ServerIngress struct {
	Enabled *bool  `json:"enabled,omitempty"`
	Host    string `json:"host,omitempty" kaio:"format=dns1123subdomain"`
}

// MetricsSource selects the Prometheus that doctor queries (spec 200 §4.9).
type MetricsSource string

// Metrics sources.
const (
	MetricsKAIO     MetricsSource = "kaio"
	MetricsExternal MetricsSource = "external"
)

// MetricsSpec selects the Prometheus-compatible endpoint used by doctor.
// With source kaio, KAIO's monitoring addon is used; with source external,
// exactly one of URL or ServiceRef must be set.
type MetricsSpec struct {
	Source MetricsSource `json:"source,omitempty" kaio:"enum=kaio|external"`
	// URL of an external Prometheus/Thanos/Mimir query endpoint (https).
	URL string `json:"url,omitempty" kaio:"format=url"`
	// ServiceRef points at an in-cluster Prometheus Service.
	ServiceRef *ServiceRef `json:"serviceRef,omitempty" kaio:"emptyIsUnset"`
	// BearerTokenSecretRef names a Secret holding a bearer token (reference only).
	BearerTokenSecretRef *SecretKeyRef `json:"bearerTokenSecretRef,omitempty" kaio:"emptyIsUnset"`
}

// ServiceRef references an in-cluster Service port.
type ServiceRef struct {
	Namespace string `json:"namespace" kaio:"required,format=dns1123"`
	Name      string `json:"name" kaio:"required,format=dns1123"`
	Port      int    `json:"port" kaio:"required,min=1,max=65535"`
}

// PolicySpec holds organization policies checked by validate.
type PolicySpec struct {
	Licenses *LicensePolicy `json:"licenses,omitempty"`
}

// LicensePolicy restricts the licenses of deployed components (ADR-0014).
type LicensePolicy struct {
	// Deny lists SPDX license identifiers, e.g. AGPL-3.0-only. Deprecated
	// identifiers such as AGPL-3.0 match both their -only and -or-later forms.
	Deny []string `json:"deny,omitempty" kaio:"format=spdx"`
}
