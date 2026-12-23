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

package annotations

import (
	"fmt"
	"regexp"
	"strings"

	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	providerir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/provider_intermediate"
)

// ingressForRule returns the source Ingress whose value for the given annotation should be applied to a route rule.
func ingressForRule(notify notifications.NotifyFunc, sources []providerir.BackendSource, annotation string) *networkingv1.Ingress {
	var selected *networkingv1.Ingress
	var selectedValue string
	var conflicting []client.Object
	seen := map[types.NamespacedName]struct{}{}

	for _, source := range sources {
		ingress := source.Ingress
		if ingress == nil {
			continue
		}

		nsName := types.NamespacedName{Namespace: ingress.Namespace, Name: ingress.Name}
		if _, ok := seen[nsName]; ok {
			continue
		}
		seen[nsName] = struct{}{}

		value := strings.TrimSpace(ingress.Annotations[annotation])
		if value == "" {
			continue
		}
		if selected == nil {
			selected = ingress
			selectedValue = value
			continue
		}
		if value != selectedValue {
			conflicting = append(conflicting, ingress)
		}
	}

	if len(conflicting) > 0 {
		notify(
			notifications.WarningNotification,
			fmt.Sprintf("multiple Ingresses set conflicting values for the %s annotation on the same host and path; using the value from %s/%s",
				annotation, selected.Namespace, selected.Name,
			),
			append([]client.Object{selected}, conflicting...)...,
		)
	}

	return selected
}

// splitAndTrimCommaList splits a comma-separated string and trims whitespace from each part
func splitAndTrimCommaList(input string) []string {
	if input == "" {
		return nil
	}

	var result []string
	parts := strings.Split(input, ",")
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			result = append(result, part)
		}
	}

	return result
}

// Regular expression that captures the number and unit for NGINX size (example: used for client body size)
var nginxSizeRegex = regexp.MustCompile(`^(?i)(\d+)([bkmg]?)$`)

// convertNginxSizeToK8sQuantity converts nginx size format to Kubernetes resource.Quantity format.
// NGINX uses binary units (e.g. k = 2^10) while in Kubernetes, k = 1000 and Ki = 2^10.
func convertNginxSizeToK8sQuantity(nginxSize string) (string, error) {
	nginxSize = strings.TrimSpace(nginxSize)

	matches := nginxSizeRegex.FindStringSubmatch(nginxSize)
	if matches == nil {
		return "", fmt.Errorf("invalid nginx size format: %q", nginxSize)
	}

	number := matches[1]
	unit := matches[2]

	// Convert nginx unit to K8s Quantity unit
	switch strings.ToLower(unit) {
	case "b", "":
		return number, nil
	case "k":
		return number + "Ki", nil
	case "m":
		return number + "Mi", nil
	case "g":
		return number + "Gi", nil
	default:
		return "", fmt.Errorf("unsupported nginx size unit: %q", unit)
	}
}
