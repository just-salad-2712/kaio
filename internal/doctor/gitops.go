package doctor

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
)

const (
	argoCDConfigMap = "argocd-cm"
	// argoHealthKey is the Application health customization kaio render
	// asks for (spec 210 §4.3); older Argo CD versions nest it under
	// resource.customizations.
	argoHealthKey = "resource.customizations.health.argoproj.io_Application"
)

func gitopsRules() []Rule {
	return []Rule{{
		ID: "gitops.argocd-app-health-disabled", Severity: Medium,
		Summary:     "Argo CD has no health check for Application objects, so the sync-waves of kaio render do not wait for earlier addons to be healthy.",
		Remediation: "Add the resource.customizations.health.argoproj.io_Application snippet printed by `kaio render --format argocd` to the argocd-cm ConfigMap.",
		Run:         argoAppHealthDisabled,
	}}
}

func argoAppHealthDisabled(ctx context.Context, e *Env) ([]Finding, error) {
	if e.Config == nil {
		return nil, nil
	}
	d := e.Config.Spec.Delivery
	if d == nil || d.Mode != v1alpha1.DeliveryGitOps || d.ArgoCD == nil {
		return nil, nil
	}
	cm := &corev1.ConfigMap{}
	err := e.Client.Get(ctx, client.ObjectKey{Namespace: d.ArgoCD.Namespace, Name: argoCDConfigMap}, cm)
	if apierrors.IsNotFound(err) || apierrors.IsForbidden(err) {
		// Argo CD runs elsewhere, or the kaio-reader-argocd Role is not
		// bound: doctor reports only what it can see.
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get ConfigMap %s/%s: %w", d.ArgoCD.Namespace, argoCDConfigMap, err)
	}
	if _, ok := cm.Data[argoHealthKey]; ok {
		return nil, nil
	}
	if legacy := cm.Data["resource.customizations"]; strings.Contains(legacy, "argoproj.io/Application") && strings.Contains(legacy, "health.lua") {
		return nil, nil
	}
	return []Finding{{
		Resource: &Resource{APIVersion: "v1", Kind: "ConfigMap", Namespace: d.ArgoCD.Namespace, Name: argoCDConfigMap},
		Message:  "Argo CD's Application health check is not enabled; sync-waves do not wait for addons to be healthy",
		Evidence: []Evidence{trusted("data", "no %s key", argoHealthKey)},
	}}, nil
}
