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
	"testing"

	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	providerir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/provider_intermediate"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/common"
)

func snippetsTestIngress(name string, annotations map[string]string, services ...string) networkingv1.Ingress {
	var paths []networkingv1.HTTPIngressPath
	for _, svc := range services {
		paths = append(paths, networkingv1.HTTPIngressPath{
			Path:     "/" + svc,
			PathType: ptr.To(networkingv1.PathTypePrefix),
			Backend: networkingv1.IngressBackend{
				Service: &networkingv1.IngressServiceBackend{
					Name: svc,
					Port: networkingv1.ServiceBackendPort{Number: 80},
				},
			},
		})
	}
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

// rootPathIngress returns an Ingress with a single "/" Prefix path.
func rootPathIngress(name string, annotations map[string]string) networkingv1.Ingress {
	ing := snippetsTestIngress(name, annotations, "root-svc")
	ing.Spec.Rules[0].HTTP.Paths[0].Path = "/"
	return ing
}

func buildSnippetsIR(t *testing.T, ingresses []networkingv1.Ingress, notify notifications.NotifyFunc) providerir.ProviderIR {
	t.Helper()
	ir, errs := common.ToIR(ingresses, nil, nil, i2gw.ProviderImplementationSpecificOptions{})
	if len(errs) > 0 {
		t.Fatalf("unexpected ToIR errors: %v", errs)
	}
	for _, feature := range []func(notifications.NotifyFunc, []networkingv1.Ingress, map[types.NamespacedName]map[string]int32, *providerir.ProviderIR) field.ErrorList{
		GRPCServicesFeature,
		LocationSnippetsFeature,
	} {
		if errs := feature(notify, ingresses, nil, &ir); len(errs) > 0 {
			t.Fatalf("unexpected feature errors: %v", errs)
		}
	}
	return ir
}

func TestLocationSnippetsFeature(t *testing.T) {
	t.Parallel()

	const snippet = "add_header my-test-header test-value;\nadd_header other value;"

	tests := []struct {
		name          string
		ingresses     []networkingv1.Ingress
		wantHTTP      map[string]string
		wantGRPC      map[int]string
		wantWarnCount int
	}{
		{
			name: "snippets applied to every rule of the annotated ingress",
			ingresses: []networkingv1.Ingress{
				snippetsTestIngress("cafe", map[string]string{nginxLocationSnippetsAnnotation: "\n" + snippet + "\n"}, "tea", "coffee"),
			},
			wantHTTP:      map[string]string{"/tea": snippet, "/coffee": snippet},
			wantWarnCount: 1,
		},
		{
			name: "missing or blank annotation is ignored",
			ingresses: []networkingv1.Ingress{
				snippetsTestIngress("cafe", nil, "tea"),
				snippetsTestIngress("blank", map[string]string{nginxLocationSnippetsAnnotation: "  \n "}, "coffee"),
			},
			wantHTTP: map[string]string{"/tea": "", "/coffee": ""},
		},
		{
			name: "only rules sourced from the annotated ingress get snippets",
			ingresses: []networkingv1.Ingress{
				snippetsTestIngress("with", map[string]string{nginxLocationSnippetsAnnotation: snippet}, "tea"),
				snippetsTestIngress("without", nil, "coffee"),
			},
			wantHTTP:      map[string]string{"/tea": snippet, "/coffee": ""},
			wantWarnCount: 1,
		},
		{
			name: "grpc rules get snippets and http rule indices stay aligned",
			ingresses: []networkingv1.Ingress{
				snippetsTestIngress("mixed", map[string]string{
					nginxLocationSnippetsAnnotation: snippet,
					nginxGRPCServicesAnnotation:     "grpc-svc",
				}, "grpc-svc", "tea"),
			},
			wantHTTP:      map[string]string{"/tea": snippet},
			wantGRPC:      map[int]string{0: snippet},
			wantWarnCount: 1,
		},
		{
			name: "root path route gets snippets",
			ingresses: []networkingv1.Ingress{
				rootPathIngress("root", map[string]string{nginxLocationSnippetsAnnotation: snippet}),
			},
			wantHTTP:      map[string]string{"/": snippet},
			wantWarnCount: 1,
		},
		{
			name: "grpc only ingress gets snippets on grpc rules",
			ingresses: []networkingv1.Ingress{
				snippetsTestIngress("grpc-only", map[string]string{
					nginxLocationSnippetsAnnotation: snippet,
					nginxGRPCServicesAnnotation:     "grpc-svc",
				}, "grpc-svc"),
			},
			wantGRPC:      map[int]string{0: snippet},
			wantWarnCount: 1,
		},
		{
			name: "same paths in two ingresses with different snippets share one rule and keep the first",
			ingresses: []networkingv1.Ingress{
				snippetsTestIngress("first", map[string]string{nginxLocationSnippetsAnnotation: "return 200;"}, "tea"),
				snippetsTestIngress("second", map[string]string{nginxLocationSnippetsAnnotation: "return 404;"}, "tea"),
			},
			// Both Ingresses share one rule, so the first Ingress's snippet is used and the conflict is reported
			// alongside the unvalidated-snippet warning.
			wantHTTP:      map[string]string{"/tea": "return 200;"},
			wantWarnCount: 2,
		},
		{
			name: "same paths in two ingresses where only the second sets snippets",
			ingresses: []networkingv1.Ingress{
				snippetsTestIngress("first", nil, "tea"),
				snippetsTestIngress("second", map[string]string{nginxLocationSnippetsAnnotation: "return 404;"}, "tea"),
			},
			wantHTTP:      map[string]string{"/tea": "return 404;"},
			wantWarnCount: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			warnCount := 0
			notify := func(mType notifications.MessageType, _ string, _ ...client.Object) {
				if mType == notifications.WarningNotification {
					warnCount++
				}
			}

			ir := buildSnippetsIR(t, tc.ingresses, notify)

			gotHTTP := map[string]string{}
			for _, route := range ir.HTTPRoutes {
				for ruleIdx, rule := range route.HTTPRoute.Spec.Rules {
					path := *rule.Matches[0].Path.Value
					gotHTTP[path] = ""
					if s := route.ProviderSpecificIR.LocationSnippetsByRuleIdx[ruleIdx]; s != nil {
						gotHTTP[path] = s.Value
					}
				}
			}
			if len(gotHTTP) != len(tc.wantHTTP) {
				t.Fatalf("got HTTP rules %v, want %v", gotHTTP, tc.wantHTTP)
			}
			for path, want := range tc.wantHTTP {
				if got, ok := gotHTTP[path]; !ok || got != want {
					t.Errorf("HTTP rule %q: got snippet %q, want %q", path, got, want)
				}
			}

			gotGRPC := map[int]string{}
			for _, route := range ir.GRPCRoutes {
				for ruleIdx, s := range route.ProviderSpecificIR.LocationSnippetsByRuleIdx {
					gotGRPC[ruleIdx] = s.Value
				}
			}
			if len(gotGRPC) != len(tc.wantGRPC) {
				t.Fatalf("got GRPC snippets %v, want %v", gotGRPC, tc.wantGRPC)
			}
			for idx, want := range tc.wantGRPC {
				if gotGRPC[idx] != want {
					t.Errorf("GRPC rule %d: got snippet %q, want %q", idx, gotGRPC[idx], want)
				}
			}

			if warnCount != tc.wantWarnCount {
				t.Errorf("got %d warning notifications, want %d", warnCount, tc.wantWarnCount)
			}
		})
	}
}

func TestServerSnippetsFeature(t *testing.T) {
	t.Parallel()

	const snippet = "location / {\n    return 302 /coffee;\n}"

	withHost := func(ing networkingv1.Ingress, host string) networkingv1.Ingress {
		ing.Spec.Rules[0].Host = host
		return ing
	}
	multiHost := func() networkingv1.Ingress {
		ing := snippetsTestIngress("cafe", map[string]string{nginxServerSnippetsAnnotation: "\n" + snippet + "\n"}, "tea", "coffee")
		api := withHost(snippetsTestIngress("api", nil, "milk", "juice"), "api.example.com")
		ing.Spec.Rules = append(ing.Spec.Rules, api.Spec.Rules...)
		return ing
	}

	tests := []struct {
		name          string
		ingresses     []networkingv1.Ingress
		wantHTTP      map[string]string
		wantGRPC      map[string]string
		wantWarnCount int
	}{
		{
			name:      "snippets applied to every rule of every host of the annotated ingress",
			ingresses: []networkingv1.Ingress{multiHost()},
			wantHTTP: map[string]string{
				"cafe.example.com /tea":    snippet,
				"cafe.example.com /coffee": snippet,
				"api.example.com /milk":    snippet,
				"api.example.com /juice":   snippet,
			},
			wantWarnCount: 1,
		},
		{
			name: "missing or blank annotation is ignored",
			ingresses: []networkingv1.Ingress{
				snippetsTestIngress("cafe", nil, "tea"),
				withHost(snippetsTestIngress("blank", map[string]string{nginxServerSnippetsAnnotation: " \n "}, "coffee"), "blank.example.com"),
			},
			wantHTTP: map[string]string{"cafe.example.com /tea": "", "blank.example.com /coffee": ""},
		},
		{
			name: "only rules sourced from the annotated ingress get snippets",
			ingresses: []networkingv1.Ingress{
				snippetsTestIngress("with", map[string]string{nginxServerSnippetsAnnotation: snippet}, "tea"),
				snippetsTestIngress("without", nil, "coffee"),
			},
			wantHTTP:      map[string]string{"cafe.example.com /tea": snippet, "cafe.example.com /coffee": ""},
			wantWarnCount: 1,
		},
		{
			name: "grpc rules get snippets",
			ingresses: []networkingv1.Ingress{
				snippetsTestIngress("mixed", map[string]string{
					nginxServerSnippetsAnnotation: snippet,
					nginxGRPCServicesAnnotation:   "grpc-svc",
				}, "grpc-svc", "tea"),
			},
			wantHTTP:      map[string]string{"cafe.example.com /tea": snippet},
			wantGRPC:      map[string]string{"cafe.example.com 0": snippet},
			wantWarnCount: 1,
		},
		{
			name: "same paths in two ingresses with different snippets share one rule and keep the first",
			ingresses: []networkingv1.Ingress{
				snippetsTestIngress("first", map[string]string{nginxServerSnippetsAnnotation: "return 200;"}, "tea"),
				snippetsTestIngress("second", map[string]string{nginxServerSnippetsAnnotation: "return 404;"}, "tea"),
			},
			// The conflict is reported alongside the unvalidated-snippet warning.
			wantHTTP:      map[string]string{"cafe.example.com /tea": "return 200;"},
			wantWarnCount: 2,
		},
		{
			name: "same paths in two ingresses where only the second sets snippets",
			ingresses: []networkingv1.Ingress{
				snippetsTestIngress("first", nil, "tea"),
				snippetsTestIngress("second", map[string]string{nginxServerSnippetsAnnotation: snippet}, "tea"),
			},
			wantHTTP:      map[string]string{"cafe.example.com /tea": snippet},
			wantWarnCount: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			warnCount := 0
			notify := func(mType notifications.MessageType, _ string, _ ...client.Object) {
				if mType == notifications.WarningNotification {
					warnCount++
				}
			}

			ir, errs := common.ToIR(tc.ingresses, nil, nil, i2gw.ProviderImplementationSpecificOptions{})
			if len(errs) > 0 {
				t.Fatalf("unexpected ToIR errors: %v", errs)
			}
			if errs := GRPCServicesFeature(notify, tc.ingresses, nil, &ir); len(errs) > 0 {
				t.Fatalf("unexpected GRPCServicesFeature errors: %v", errs)
			}
			if errs := ServerSnippetsFeature(notify, tc.ingresses, nil, &ir); len(errs) > 0 {
				t.Fatalf("unexpected ServerSnippetsFeature errors: %v", errs)
			}

			gotHTTP := map[string]string{}
			for _, route := range ir.HTTPRoutes {
				host := string(route.HTTPRoute.Spec.Hostnames[0])
				for ruleIdx, rule := range route.HTTPRoute.Spec.Rules {
					key := host + " " + *rule.Matches[0].Path.Value
					gotHTTP[key] = ""
					if s := route.ProviderSpecificIR.ServerSnippetsByRuleIdx[ruleIdx]; s != nil {
						gotHTTP[key] = s.Value
					}
				}
			}
			if len(gotHTTP) != len(tc.wantHTTP) {
				t.Fatalf("got HTTP rules %v, want %v", gotHTTP, tc.wantHTTP)
			}
			for key, want := range tc.wantHTTP {
				if got, ok := gotHTTP[key]; !ok || got != want {
					t.Errorf("HTTP rule %q: got snippet %q, want %q", key, got, want)
				}
			}

			gotGRPC := map[string]string{}
			for _, route := range ir.GRPCRoutes {
				host := string(route.GRPCRoute.Spec.Hostnames[0])
				for ruleIdx, s := range route.ProviderSpecificIR.ServerSnippetsByRuleIdx {
					gotGRPC[fmt.Sprintf("%s %d", host, ruleIdx)] = s.Value
				}
			}
			if len(gotGRPC) != len(tc.wantGRPC) {
				t.Fatalf("got GRPC snippets %v, want %v", gotGRPC, tc.wantGRPC)
			}
			for key, want := range tc.wantGRPC {
				if gotGRPC[key] != want {
					t.Errorf("GRPC rule %q: got snippet %q, want %q", key, gotGRPC[key], want)
				}
			}

			if warnCount != tc.wantWarnCount {
				t.Errorf("got %d warning notifications, want %d", warnCount, tc.wantWarnCount)
			}
		})
	}
}
