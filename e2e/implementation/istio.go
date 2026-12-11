/*
Copyright 2025 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package implementation

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/kubernetes-sigs/ingress2gateway/e2e/framework"
	"helm.sh/helm/v4/pkg/cli"
	"k8s.io/client-go/kubernetes"
)

const (
	// IstioName is the name used to identify the Istio implementation.
	IstioName      = "istio"
	istioVersion   = "1.29.0"
	istioChartRepo = "https://blob.istio.io/istio-release/charts" // Updating Istio HELM chart location as this was causing errors. See linked issue: https://github.com/istio/istio/issues/58315 . Location retrieved from: https://istio.io/latest/docs/setup/install/helm/
)

// DeployIstio deploys Istio as a Gateway API implementation via Helm and returns a cleanup
// function.
func DeployIstio(ctx context.Context,
	l framework.Logger,
	client *kubernetes.Clientset,
	kubeconfigPath string,
	namespace string,
	skipCleanup bool,
) (func(), error) {
	l.Logf("Deploying Istio %s", istioVersion)

	settings := cli.New()
	settings.KubeConfig = kubeconfigPath

	values := map[string]interface{}{
		"global": map[string]interface{}{
			"istioNamespace": namespace,
		},
	}

	if err := framework.InstallChart(
		ctx,
		l,
		settings,
		istioChartRepo,
		"istio-base",
		"base",
		istioVersion,
		namespace,
		true,
		false,
		values,
	); err != nil {
		return nil, fmt.Errorf("installing chart %s: %w", "istio-base", err)
	}

	values = map[string]interface{}{
		"global": map[string]interface{}{
			"istioNamespace": namespace,
		},
		// Istio currently blocks attaching tlsroute to a gateway unless we have this env var set.
		"pilot": map[string]interface{}{
			"env": map[string]interface{}{
				"PILOT_ENABLE_ALPHA_GATEWAY_API": "true",
			},
		},
	}

	if err := framework.InstallChart(
		ctx,
		l,
		settings,
		istioChartRepo,
		"istiod",
		"istiod",
		istioVersion,
		namespace,
		false,
		false,
		values,
	); err != nil {
		return nil, fmt.Errorf("installing chart %s: %w", "istiod", err)
	}

	//nolint:contextcheck // Intentional background context in cleanup function
	return func() {
		if skipCleanup {
			log.Printf("Skipping cleanup of Istio")
			return
		}

		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()

		log.Printf("Cleaning up Istio")
		if err := framework.UninstallChart(cleanupCtx, settings, "istiod", namespace); err != nil {
			log.Printf("Uninstalling chart %s: %v", "istiod", err)
		}
		if err := framework.UninstallChart(cleanupCtx, settings, "istio-base", namespace); err != nil {
			log.Printf("Uninstalling chart %s: %v", "istio-base", err)
		}

		if err := framework.DeleteNamespaceAndWait(cleanupCtx, client, namespace); err != nil {
			log.Printf("Deleting namespace: %v", err)
		}
	}, nil
}
