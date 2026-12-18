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
	"testing"

	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/google/go-cmp/cmp"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/common"
)

func rewritesTestPath(path string, pathType networkingv1.PathType, service string) networkingv1.HTTPIngressPath {
	return networkingv1.HTTPIngressPath{
		Path:     path,
		PathType: ptr.To(pathType),
		Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{
			Name: service,
			Port: networkingv1.ServiceBackendPort{Number: 80},
		}},
	}
}

func rewritesTestIngress(name string, annotations map[string]string, paths ...networkingv1.HTTPIngressPath) networkingv1.Ingress {
	return networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", Annotations: annotations},
		Spec: networkingv1.IngressSpec{
			IngressClassName: ptr.To("nginx"),
			Rules: []networkingv1.IngressRule{{
				Host: "cafe.example.com",
				IngressRuleValue: networkingv1.IngressRuleValue{
					HTTP: &networkingv1.HTTPIngressRuleValue{Paths: paths},
				},
			}},
		},
	}
}

func prefixModifier(path string) *gatewayv1.HTTPPathModifier {
	return &gatewayv1.HTTPPathModifier{Type: gatewayv1.PrefixMatchHTTPPathModifier, ReplacePrefixMatch: ptr.To(path)}
}

func fullPathModifier(path string) *gatewayv1.HTTPPathModifier {
	return &gatewayv1.HTTPPathModifier{Type: gatewayv1.FullPathHTTPPathModifier, ReplaceFullPath: ptr.To(path)}
}

func TestRewritesFeature(t *testing.T) {
	prefix, exact := networkingv1.PathTypePrefix, networkingv1.PathTypeExact
	teaRewrite := map[string]string{nginxRewritesAnnotation: "serviceName=tea-svc rewrite=/tea-new"}

	tests := []struct {
		name         string
		ingresses    []networkingv1.Ingress
		pathRegex    bool
		want         map[string]*gatewayv1.HTTPPathModifier // want maps each rule's path to its expected modifier; nil means no URLRewrite filter.
		wantWarnings int
	}{
		{
			name: "only paths to the rewritten service are rewritten",
			ingresses: []networkingv1.Ingress{rewritesTestIngress("cafe", teaRewrite,
				rewritesTestPath("/tea", prefix, "tea-svc"),
				rewritesTestPath("/coffee", prefix, "coffee-svc"))},
			want: map[string]*gatewayv1.HTTPPathModifier{"/tea": prefixModifier("/tea-new"), "/coffee": nil},
		},
		{
			name: "each path to the rewritten service gets exactly one filter",
			ingresses: []networkingv1.Ingress{rewritesTestIngress("cafe", teaRewrite,
				rewritesTestPath("/tea", prefix, "tea-svc"),
				rewritesTestPath("/green-tea", prefix, "tea-svc"))},
			want: map[string]*gatewayv1.HTTPPathModifier{"/tea": prefixModifier("/tea-new"), "/green-tea": prefixModifier("/tea-new")},
		},
		{
			name: "exact path replaces the full path",
			ingresses: []networkingv1.Ingress{rewritesTestIngress("cafe", teaRewrite,
				rewritesTestPath("/tea", exact, "tea-svc"))},
			want: map[string]*gatewayv1.HTTPPathModifier{"/tea": fullPathModifier("/tea-new")},
		},
		{
			name: "each service gets its own rewrite",
			ingresses: []networkingv1.Ingress{rewritesTestIngress("cafe",
				map[string]string{nginxRewritesAnnotation: "serviceName=tea-svc rewrite=/tea-new;serviceName=coffee-svc rewrite=/coffee-new"},
				rewritesTestPath("/tea", prefix, "tea-svc"),
				rewritesTestPath("/coffee", prefix, "coffee-svc"))},
			want: map[string]*gatewayv1.HTTPPathModifier{"/tea": prefixModifier("/tea-new"), "/coffee": prefixModifier("/coffee-new")},
		},
		{
			name: "rewrites do not leak into other Ingresses on the same host",
			ingresses: []networkingv1.Ingress{
				rewritesTestIngress("cafe", teaRewrite, rewritesTestPath("/tea", prefix, "tea-svc")),
				rewritesTestIngress("juice", nil, rewritesTestPath("/juice", prefix, "tea-svc")),
			},
			want: map[string]*gatewayv1.HTTPPathModifier{"/tea": prefixModifier("/tea-new"), "/juice": nil},
		},
		{
			name: "regex path is skipped with a warning",
			ingresses: []networkingv1.Ingress{rewritesTestIngress("cafe",
				map[string]string{
					nginxRewritesAnnotation:  "serviceName=tea-svc rewrite=/tea-new",
					nginxPathRegexAnnotation: "case_sensitive",
				},
				rewritesTestPath("/tea", prefix, "tea-svc"))},
			pathRegex:    true,
			want:         map[string]*gatewayv1.HTTPPathModifier{"/tea": nil},
			wantWarnings: 1,
		},
		{
			name: "backends sharing a path with different rewrites are skipped with a warning",
			ingresses: []networkingv1.Ingress{
				rewritesTestIngress("cafe", teaRewrite, rewritesTestPath("/tea", prefix, "tea-svc")),
				rewritesTestIngress("other", nil, rewritesTestPath("/tea", prefix, "other-svc")),
			},
			want:         map[string]*gatewayv1.HTTPPathModifier{"/tea": nil},
			wantWarnings: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ir, errs := common.ToIR(tc.ingresses, nil, map[types.NamespacedName]map[string]int32{}, i2gw.ProviderImplementationSpecificOptions{})
			if len(errs) > 0 {
				t.Fatalf("ToIR returned errors: %v", errs)
			}
			if tc.pathRegex {
				PathRegexFeature(notifications.NoopNotify, tc.ingresses, nil, &ir)
			}

			warnings := 0
			notify := func(mt notifications.MessageType, _ string, _ ...client.Object) {
				if mt == notifications.WarningNotification {
					warnings++
				}
			}
			if errs := RewritesFeature(notify, tc.ingresses, nil, &ir); len(errs) > 0 {
				t.Fatalf("unexpected errors: %v", errs)
			}

			got := map[string]*gatewayv1.HTTPPathModifier{}
			for _, route := range ir.HTTPRoutes {
				for _, rule := range route.HTTPRoute.Spec.Rules {
					var rewrites []gatewayv1.HTTPRouteFilter
					for _, f := range rule.Filters {
						if f.Type == gatewayv1.HTTPRouteFilterURLRewrite {
							rewrites = append(rewrites, f)
						}
					}
					if len(rewrites) > 1 {
						t.Errorf("path %q has %d URLRewrite filters, want at most 1", rulePathValue(rule), len(rewrites))
					}
					got[rulePathValue(rule)] = nil
					if len(rewrites) == 1 {
						got[rulePathValue(rule)] = rewrites[0].URLRewrite.Path
					}
				}
			}

			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("rewrites mismatch (-want +got):\n%s", diff)
			}
			if warnings != tc.wantWarnings {
				t.Errorf("got %d warnings, want %d", warnings, tc.wantWarnings)
			}
		})
	}
}

func TestParseRewriteRules(t *testing.T) {
	tests := []struct {
		name          string
		input         string
		expectedRules map[string]string
	}{
		{
			name:  "single rule",
			input: "serviceName=coffee rewrite=/coffee",
			expectedRules: map[string]string{
				"coffee": "/coffee",
			},
		},
		{
			name:  "multiple rules",
			input: "serviceName=coffee rewrite=/coffee;serviceName=tea rewrite=/tea",
			expectedRules: map[string]string{
				"coffee": "/coffee",
				"tea":    "/tea",
			},
		},
		{
			name:  "rules with spaces",
			input: "serviceName=coffee rewrite=/coffee ; serviceName=tea rewrite=/tea ",
			expectedRules: map[string]string{
				"coffee": "/coffee",
				"tea":    "/tea",
			},
		},
		{
			name:          "empty input",
			input:         "",
			expectedRules: map[string]string{},
		},
		{
			name:          "invalid format",
			input:         "invalid-rule-without-equals",
			expectedRules: map[string]string{},
		},
		{
			name:  "complex path",
			input: "serviceName=api-service rewrite=/api/v2/users",
			expectedRules: map[string]string{
				"api-service": "/api/v2/users",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := parseRewriteRules(tt.input)

			if len(result) != len(tt.expectedRules) {
				t.Errorf("Expected %d rules, got %d", len(tt.expectedRules), len(result))
			}

			for expectedService, expectedPath := range tt.expectedRules {
				if actualPath, exists := result[expectedService]; !exists {
					t.Errorf("Expected service %s not found in result", expectedService)
				} else if actualPath != expectedPath {
					t.Errorf("Expected path %s for service %s, got %s", expectedPath, expectedService, actualPath)
				}
			}
		})
	}
}
