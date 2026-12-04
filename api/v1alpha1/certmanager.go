package v1alpha1

// Issuer is a KAIO-managed cert-manager ClusterIssuer (spec 220 §4.1).
// Exactly one of SelfSigned, CA, ACME or Vault must be set.
type Issuer struct {
	// Name of the ClusterIssuer.
	Name       string            `json:"name" kaio:"required,format=dns1123subdomain"`
	SelfSigned *SelfSignedIssuer `json:"selfSigned,omitempty"`
	CA         *CAIssuer         `json:"ca,omitempty"`
	ACME       *ACMEIssuer       `json:"acme,omitempty"`
	Vault      *VaultIssuer      `json:"vault,omitempty"`
}

// SelfSignedIssuer issues self-signed certificates. It has no fields.
type SelfSignedIssuer struct{}

// CAIssuer signs with a CA key pair stored in a Secret (tls.crt/tls.key)
// in the cert-manager namespace.
type CAIssuer struct {
	SecretRef ObjectRef `json:"secretRef" kaio:"required"`
}

// ACMEIssuer obtains certificates from an ACME server.
type ACMEIssuer struct {
	// Server is production, staging (Let's Encrypt) or an https:// directory URL.
	Server string `json:"server" kaio:"required"`
	// Email is the ACME account contact.
	Email string `json:"email" kaio:"required"`
	// PrivateKeySecretRef names the Secret cert-manager creates for the account key.
	PrivateKeySecretRef ObjectRef `json:"privateKeySecretRef" kaio:"required"`
	// Solvers are tried in order; each sets exactly one of http01 or dns01.
	Solvers []ACMESolver `json:"solvers" kaio:"required"`
}

// ACMESolver configures one challenge solver.
type ACMESolver struct {
	HTTP01   *HTTP01Solver   `json:"http01,omitempty"`
	DNS01    *DNS01Solver    `json:"dns01,omitempty"`
	Selector *SolverSelector `json:"selector,omitempty"`
}

// HTTP01Solver solves HTTP-01 challenges through an Ingress.
type HTTP01Solver struct {
	IngressClassName string `json:"ingressClassName,omitempty"`
}

// SolverSelector limits a solver to some DNS zones or names.
type SolverSelector struct {
	DNSZones []string `json:"dnsZones,omitempty"`
	DNSNames []string `json:"dnsNames,omitempty"`
}

// DNS01Solver solves DNS-01 challenges. Exactly one provider must be set.
// Workload identity is preferred; static keys are only offered where no
// identity option exists.
type DNS01Solver struct {
	Route53    *Route53Solver    `json:"route53,omitempty"`
	Cloudflare *CloudflareSolver `json:"cloudflare,omitempty"`
	AzureDNS   *AzureDNSSolver   `json:"azureDNS,omitempty"`
	CloudDNS   *CloudDNSSolver   `json:"cloudDNS,omitempty"`
	RFC2136    *RFC2136Solver    `json:"rfc2136,omitempty"`
}

// Route53Solver uses AWS Route 53 with ambient credentials (IRSA).
type Route53Solver struct {
	Region       string `json:"region,omitempty"`
	Role         string `json:"role,omitempty"`
	HostedZoneID string `json:"hostedZoneID,omitempty"`
}

// CloudflareSolver uses a Cloudflare API token stored in a Secret.
type CloudflareSolver struct {
	APITokenSecretRef SecretKeyRef `json:"apiTokenSecretRef" kaio:"required"`
}

// AzureDNSSolver uses Azure DNS with workload identity.
type AzureDNSSolver struct {
	SubscriptionID    string `json:"subscriptionID" kaio:"required"`
	ResourceGroupName string `json:"resourceGroupName" kaio:"required"`
	HostedZoneName    string `json:"hostedZoneName,omitempty"`
	// ManagedIdentityClientID selects a user-assigned identity (optional).
	ManagedIdentityClientID string `json:"managedIdentityClientID,omitempty"`
}

// CloudDNSSolver uses Google Cloud DNS with workload identity.
type CloudDNSSolver struct {
	Project string `json:"project" kaio:"required"`
}

// RFC2136Solver uses dynamic DNS updates signed with a TSIG key.
type RFC2136Solver struct {
	Nameserver          string       `json:"nameserver" kaio:"required"`
	TSIGKeyName         string       `json:"tsigKeyName" kaio:"required"`
	TSIGAlgorithm       string       `json:"tsigAlgorithm,omitempty" kaio:"enum=HMACMD5|HMACSHA1|HMACSHA256|HMACSHA512"`
	TSIGSecretSecretRef SecretKeyRef `json:"tsigSecretSecretRef" kaio:"required"`
}

// VaultIssuer signs with a HashiCorp Vault PKI role.
type VaultIssuer struct {
	// Server is the https:// address of Vault.
	Server string `json:"server" kaio:"required"`
	// Path is the PKI sign path, e.g. pki_int/sign/kaio.
	Path string `json:"path" kaio:"required"`
	// Namespace is the Vault Enterprise namespace (optional).
	Namespace string `json:"namespace,omitempty"`
	// CABundleSecretRef names a Secret holding the CA that signed Vault's TLS certificate.
	CABundleSecretRef *ObjectRef `json:"caBundleSecretRef,omitempty"`
	Auth              VaultAuth  `json:"auth" kaio:"required"`
}

// VaultAuth selects how cert-manager authenticates to Vault. Exactly one
// method must be set; token auth is not offered.
type VaultAuth struct {
	Kubernetes *VaultKubernetesAuth `json:"kubernetes,omitempty"`
	AppRole    *VaultAppRoleAuth    `json:"appRole,omitempty"`
}

// VaultKubernetesAuth authenticates with a Kubernetes ServiceAccount token.
type VaultKubernetesAuth struct {
	Role      string `json:"role" kaio:"required"`
	MountPath string `json:"mountPath,omitempty"`
}

// VaultAppRoleAuth authenticates with an AppRole whose secret ID is in a Secret.
type VaultAppRoleAuth struct {
	Path      string       `json:"path" kaio:"required"`
	RoleID    string       `json:"roleId" kaio:"required"`
	SecretRef SecretKeyRef `json:"secretRef" kaio:"required"`
}

// SecretKeyRef references one key of a Secret by name. It never carries contents.
type SecretKeyRef struct {
	Name string `json:"name" kaio:"required,format=dns1123subdomain"`
	Key  string `json:"key,omitempty"`
}
