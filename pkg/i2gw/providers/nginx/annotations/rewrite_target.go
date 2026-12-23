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
	"unicode"

	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"

	emitterir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/emitter_intermediate"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	providerir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/provider_intermediate"
)

// captureGroupRefRegex matches NGINX capture group references such as $1 or $2.
var captureGroupRefRegex = regexp.MustCompile(`\$\d`)

// invalidRewriteTargetChars are rejected by NIC when validating rewrite targets.
const invalidRewriteTargetChars = ";{}[]|<>,^`~"

// RewriteTargetFeature converts the nginx.org/rewrite-target annotation into provider-neutral path rewrite intent on the ProviderIR.
func RewriteTargetFeature(notify notifications.NotifyFunc, ingresses []networkingv1.Ingress, _ map[types.NamespacedName]map[string]int32, pIR *providerir.ProviderIR) field.ErrorList {
	// Ingresses already reported, so each warning/error is emitted once per Ingress.
	reported := map[types.NamespacedName]struct{}{}
	reportOnce := func(ing *networkingv1.Ingress, t notifications.MessageType, msg string) {
		key := types.NamespacedName{Namespace: ing.Namespace, Name: ing.Name}
		if _, ok := reported[key]; ok {
			return
		}
		reported[key] = struct{}{}
		notify(t, msg, ing)
	}

	// NIC applies rewrite-target to gRPC locations too, but GRPCRoute has no URL rewrite filter.
	for i := range ingresses {
		ing := &ingresses[i]
		if strings.TrimSpace(ing.Annotations[nginxRewriteTargetAnnotation]) != "" && hasGRPCBackends(ing) {
			notify(notifications.WarningNotification, fmt.Sprintf(
				"%s is not applied to services listed in %s: GRPCRoute does not support URL rewrites",
				nginxRewriteTargetAnnotation, nginxGRPCServicesAnnotation), ing)
		}
	}

	for key, route := range pIR.HTTPRoutes {
		for ruleIdx := range route.HTTPRoute.Spec.Rules {
			if ruleIdx >= len(route.RuleBackendSources) {
				continue
			}
			ing := ingressForRule(notify, route.RuleBackendSources[ruleIdx], nginxRewriteTargetAnnotation)
			if ing == nil {
				continue
			}

			target := strings.TrimSpace(ing.Annotations[nginxRewriteTargetAnnotation])
			if target == "" {
				continue
			}

			// NIC ignores rewrite-target when rewrites is also set.
			if _, ok := ing.Annotations[nginxRewritesAnnotation]; ok {
				reportOnce(ing, notifications.WarningNotification, fmt.Sprintf(
					"Annotations %s and %s are mutually exclusive, ignoring %s",
					nginxRewritesAnnotation, nginxRewriteTargetAnnotation, nginxRewriteTargetAnnotation))
				continue
			}

			if err := validateRewriteTarget(target); err != nil {
				reportOnce(ing, notifications.ErrorNotification, fmt.Sprintf(
					"Invalid %s annotation %q: %v, skipping rewrite",
					nginxRewriteTargetAnnotation, target, err))
				continue
			}

			isRegex := isRegexPathAnnotation(ing)
			hasCaptureRefs := captureGroupRefRegex.MatchString(target)

			if !isRegex && hasCaptureRefs {
				reportOnce(ing, notifications.WarningNotification, fmt.Sprintf(
					"%s %q references capture groups but %s is not a regex mode, skipping rewrite",
					nginxRewriteTargetAnnotation, target, nginxPathRegexAnnotation))
				continue
			}

			failureMsg := "Could not apply rewrite-target annotation"
			if hasCaptureRefs {
				failureMsg = "Path rewrites with capture group references are not supported by Gateway API"
			}

			annotationPath := field.NewPath(
				ing.Namespace,
				ing.Name,
				"metadata",
				"annotations",
				fmt.Sprintf("%q", nginxRewriteTargetAnnotation),
			)

			if route.ProviderSpecificIR.PathRewriteByRuleIdx == nil {
				route.ProviderSpecificIR.PathRewriteByRuleIdx = make(map[int]*emitterir.PathRewrite)
			}
			route.ProviderSpecificIR.PathRewriteByRuleIdx[ruleIdx] = &emitterir.PathRewrite{
				ReplaceFullPath:             target,
				RegexCaptureGroupReferences: hasCaptureRefs,
				Metadata: emitterir.NewExtensionFeatureMetadata(
					fmt.Sprintf("%s/%s", ing.Namespace, ing.Name),
					[]*field.Path{annotationPath},
					failureMsg,
				),
			}
		}
		pIR.HTTPRoutes[key] = route
	}
	return nil
}

// isRegexPathAnnotation reports whether nginx.org/path-regex enables regex path matching.
func isRegexPathAnnotation(ing *networkingv1.Ingress) bool {
	switch ing.Annotations[nginxPathRegexAnnotation] {
	case "true", "case_sensitive", "case_insensitive":
		return true
	}
	return false
}

// hasGRPCBackends reports whether any path of the Ingress targets a service listed in nginx.org/grpc-services.
func hasGRPCBackends(ing *networkingv1.Ingress) bool {
	grpcServices := map[string]struct{}{}
	for _, svc := range splitAndTrimCommaList(ing.Annotations[nginxGRPCServicesAnnotation]) {
		grpcServices[svc] = struct{}{}
	}
	if len(grpcServices) == 0 {
		return false
	}
	for _, rule := range ing.Spec.Rules {
		if rule.HTTP == nil {
			continue
		}
		for _, path := range rule.HTTP.Paths {
			if path.Backend.Service == nil {
				continue
			}
			if _, ok := grpcServices[path.Backend.Service.Name]; ok {
				return true
			}
		}
	}
	return false
}

// validateRewriteTarget mirrors the NIC validation of nginx.org/rewrite-target.
func validateRewriteTarget(target string) error {
	if !strings.HasPrefix(target, "/") {
		return fmt.Errorf("must start with '/'")
	}
	if strings.Contains(target, "://") {
		return fmt.Errorf("must not be an absolute URL")
	}
	if strings.Contains(target, "//") {
		return fmt.Errorf("must not contain '//'")
	}
	if strings.Contains(target, "../") || strings.Contains(target, `..\`) || strings.HasSuffix(target, "..") {
		return fmt.Errorf("must not contain path traversal")
	}
	for _, r := range target {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return fmt.Errorf("must not contain whitespace or control characters")
		}
		if strings.ContainsRune(invalidRewriteTargetChars, r) {
			return fmt.Errorf("must not contain %q", r)
		}
	}
	return nil
}
