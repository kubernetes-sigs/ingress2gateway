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
	"strings"

	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	providerir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/provider_intermediate"
)

// RewritesFeature converts the nginx.org/rewrites annotation into a URLRewrite filter on each
// HTTPRoute rule whose backends are rewritten services of the Ingress that contributed them.
func RewritesFeature(notify notifications.NotifyFunc, _ []networkingv1.Ingress, _ map[types.NamespacedName]map[string]int32, ir *providerir.ProviderIR) field.ErrorList {
	rewritesByIngress := map[types.NamespacedName]map[string]string{}
	rewritesFor := func(ing *networkingv1.Ingress) map[string]string {
		key := types.NamespacedName{Namespace: ing.Namespace, Name: ing.Name}
		rewrites, ok := rewritesByIngress[key]
		if !ok {
			rewrites = parseRewriteRules(ing.Annotations[nginxRewritesAnnotation])
			rewritesByIngress[key] = rewrites
		}
		return rewrites
	}

	for key, route := range ir.HTTPRoutes {
		rules := route.HTTPRoute.Spec.Rules
		for ruleIdx := range rules {
			if ruleIdx >= len(route.RuleBackendSources) {
				continue
			}
			rewritePath, source, consistent := ruleRewrite(rules[ruleIdx], route.RuleBackendSources[ruleIdx], rewritesFor)
			if source == nil {
				continue
			}
			if !consistent {
				notify(notifications.WarningNotification, fmt.Sprintf(
					"%s: backends sharing path %q have different rewrites, skipping rewrite for this path",
					nginxRewritesAnnotation, rulePathValue(rules[ruleIdx])), source)
				continue
			}
			filter, err := rewritesFilter(rules[ruleIdx], rewritePath)
			if err != nil {
				notify(notifications.WarningNotification, fmt.Sprintf("%s: %v, skipping rewrite", nginxRewritesAnnotation, err), source)
				continue
			}
			rules[ruleIdx].Filters = append(rules[ruleIdx].Filters, filter)
		}
		ir.HTTPRoutes[key] = route
	}

	return nil
}

// ruleRewrite returns the rewrite path for a rule and the Ingress it came from. source is nil when no
// backend of the rule is rewritten; consistent is false when the rule's backends disagree on the rewrite.
func ruleRewrite(rule gatewayv1.HTTPRouteRule, sources []providerir.BackendSource, rewritesFor func(*networkingv1.Ingress) map[string]string) (rewritePath string, source *networkingv1.Ingress, consistent bool) {
	rewritten := 0
	consistent = true
	for backendIdx, ref := range rule.BackendRefs {
		if backendIdx >= len(sources) || sources[backendIdx].Ingress == nil {
			continue
		}
		ing := sources[backendIdx].Ingress
		path, ok := rewritesFor(ing)[string(ref.Name)]
		if !ok {
			continue
		}
		if source != nil && path != rewritePath {
			consistent = false
		}
		rewritePath, source = path, ing
		rewritten++
	}
	if source != nil && rewritten != len(rule.BackendRefs) {
		consistent = false
	}
	return rewritePath, source, consistent
}

// rewritesFilter builds the URLRewrite equivalent of NIC's proxy_pass URI, which replaces the part of
// the request URI matched by the location.
func rewritesFilter(rule gatewayv1.HTTPRouteRule, rewritePath string) (gatewayv1.HTTPRouteFilter, error) {
	if len(rule.Matches) != 1 || rule.Matches[0].Path == nil || rule.Matches[0].Path.Type == nil {
		return gatewayv1.HTTPRouteFilter{}, fmt.Errorf("rule must have exactly one path match")
	}

	modifier := &gatewayv1.HTTPPathModifier{}
	switch matchType := *rule.Matches[0].Path.Type; matchType {
	case gatewayv1.PathMatchPathPrefix:
		modifier.Type = gatewayv1.PrefixMatchHTTPPathModifier
		modifier.ReplacePrefixMatch = ptr.To(rewritePath)
	case gatewayv1.PathMatchExact:
		// An exact location matches the whole URI, so NGINX replaces the whole path.
		modifier.Type = gatewayv1.FullPathHTTPPathModifier
		modifier.ReplaceFullPath = ptr.To(rewritePath)
	case gatewayv1.PathMatchRegularExpression:
		// NGINX rejects proxy_pass with a URI inside a regex location.
		return gatewayv1.HTTPRouteFilter{}, fmt.Errorf("path %q uses %s matching, which NGINX cannot rewrite with proxy_pass", rulePathValue(rule), matchType)
	default:
		return gatewayv1.HTTPRouteFilter{}, fmt.Errorf("path %q uses unsupported match type %q", rulePathValue(rule), matchType)
	}

	return gatewayv1.HTTPRouteFilter{
		Type:       gatewayv1.HTTPRouteFilterURLRewrite,
		URLRewrite: &gatewayv1.HTTPURLRewriteFilter{Path: modifier},
	}, nil
}

// rulePathValue returns the path of the rule's single match, or "" if it has none.
func rulePathValue(rule gatewayv1.HTTPRouteRule) string {
	if len(rule.Matches) == 1 && rule.Matches[0].Path != nil && rule.Matches[0].Path.Value != nil {
		return *rule.Matches[0].Path.Value
	}
	return ""
}

// parseRewriteRules parses nginx.org/rewrites annotation format
// NIC format: "serviceName=service rewrite=path;serviceName2=service2 rewrite=path2"
func parseRewriteRules(rewriteValue string) map[string]string {
	rules := make(map[string]string)

	if rewriteValue == "" {
		return rules
	}

	// Split by semicolon for each rule
	parts := strings.Split(rewriteValue, ";")

	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}

		// Expect format: serviceName=service rewrite=rewrite
		serviceIdx := strings.Index(part, "=")
		rewriteIdx := strings.Index(part, " rewrite=")
		if serviceIdx == -1 || rewriteIdx == -1 || rewriteIdx <= serviceIdx {
			continue
		}

		serviceName := strings.TrimSpace(part[serviceIdx+1 : rewriteIdx])
		rewritePath := strings.TrimSpace(part[rewriteIdx+9:])

		if serviceName != "" && rewritePath != "" {
			rules[serviceName] = rewritePath
		}
	}

	return rules
}
