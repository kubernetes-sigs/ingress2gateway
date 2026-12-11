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

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	providerir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/provider_intermediate"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/nginx/crds"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

func TestCORSPolicyFeature(t *testing.T) {
	t.Parallel()

	corsPolicy := func(name string, origin string) *crds.Policy {
		return &crds.Policy{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name},
			Spec:       crds.PolicySpec{CORS: &crds.CORS{AllowOrigin: []string{origin}}},
		}
	}
	store := map[types.NamespacedName]*crds.Policy{
		{Namespace: "default", Name: "cors-a"}: corsPolicy("cors-a", "https://a.example.com"),
		{Namespace: "other", Name: "cors-b"}:   corsPolicy("cors-b", "https://b.example.com"),
	}
	ingress := func(name, policiesAnn string) *networkingv1.Ingress {
		ing := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name}}
		if policiesAnn != "" {
			ing.Annotations = map[string]string{nginxPoliciesAnnotation: policiesAnn}
		}
		return ing
	}

	tests := []struct {
		name        string
		ingresses   []*networkingv1.Ingress  // one HTTPRoute rule per Ingress, same route
		wantOrigins [][]gatewayv1.CORSOrigin // per rule; nil means no CORS filter
		existing    bool
	}{
		{
			name:        "no annotation",
			ingresses:   []*networkingv1.Ingress{ingress("a", "")},
			wantOrigins: [][]gatewayv1.CORSOrigin{nil},
		},
		{
			name:        "bare name resolves in the Ingress namespace",
			ingresses:   []*networkingv1.Ingress{ingress("a", "cors-a")},
			wantOrigins: [][]gatewayv1.CORSOrigin{{"https://a.example.com"}},
		},
		{
			name:        "ns/name resolves across namespaces",
			ingresses:   []*networkingv1.Ingress{ingress("a", "other/cors-b")},
			wantOrigins: [][]gatewayv1.CORSOrigin{{"https://b.example.com"}},
		},
		{
			name:        "unknown policy adds no filter",
			ingresses:   []*networkingv1.Ingress{ingress("a", "missing")},
			wantOrigins: [][]gatewayv1.CORSOrigin{nil},
		},
		{
			name:      "two Ingresses on one route keep their own policies",
			ingresses: []*networkingv1.Ingress{ingress("a", "cors-a"), ingress("b", "other/cors-b")},
			wantOrigins: [][]gatewayv1.CORSOrigin{
				{"https://a.example.com"}, {"https://b.example.com"},
			},
		},
		{
			name:        "only the annotated Ingress gets a filter",
			ingresses:   []*networkingv1.Ingress{ingress("a", "cors-a"), ingress("b", "")},
			wantOrigins: [][]gatewayv1.CORSOrigin{{"https://a.example.com"}, nil},
		},
		{
			name:        "existing CORS Filter on the rule is kept",
			ingresses:   []*networkingv1.Ingress{ingress("a", "cors-a")},
			existing:    true,
			wantOrigins: [][]gatewayv1.CORSOrigin{{"https://pre-existing.example.com"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			key := types.NamespacedName{Namespace: "default", Name: "route"}
			route := providerir.HTTPRouteContext{}
			for _, ing := range tt.ingresses {
				rule := gatewayv1.HTTPRouteRule{}
				if tt.existing {
					rule.Filters = []gatewayv1.HTTPRouteFilter{{
						Type: gatewayv1.HTTPRouteFilterCORS,
						CORS: &gatewayv1.HTTPCORSFilter{
							AllowOrigins: []gatewayv1.CORSOrigin{"https://pre-existing.example.com"},
						},
					}}
				}
				route.HTTPRoute.Spec.Rules = append(route.HTTPRoute.Spec.Rules, rule)
				route.RuleBackendSources = append(route.RuleBackendSources,
					[]providerir.BackendSource{{Ingress: ing}})
			}
			ir := &providerir.ProviderIR{HTTPRoutes: map[types.NamespacedName]providerir.HTTPRouteContext{key: route}}

			errs := CORSPolicyFeature(store)(notifications.NoopNotify, nil, nil, ir)
			require.Empty(t, errs)

			rules := ir.HTTPRoutes[key].HTTPRoute.Spec.Rules
			require.Len(t, rules, len(tt.wantOrigins))
			for i, want := range tt.wantOrigins {
				if want == nil {
					assert.Empty(t, rules[i].Filters, "rule %d", i)
					continue
				}
				require.Len(t, rules[i].Filters, 1, "rule %d", i)
				assert.Equal(t, gatewayv1.HTTPRouteFilterCORS, rules[i].Filters[0].Type)
				assert.Equal(t, want, rules[i].Filters[0].CORS.AllowOrigins, "rule %d", i)
			}
		})
	}
}
