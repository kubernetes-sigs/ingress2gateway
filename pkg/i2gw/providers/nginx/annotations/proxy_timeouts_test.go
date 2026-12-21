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
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	providerir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/provider_intermediate"
)

func TestProxySettingsFeature(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		annotations map[string]string
		wantNil     bool
		wantConnect string
		wantRead    string
		wantSend    string
	}{
		{
			name: "all timeouts set",
			annotations: map[string]string{
				nginxProxyConnectTimeoutAnnotation: "30s",
				nginxProxyReadTimeoutAnnotation:    "20s",
				nginxProxySendTimeoutAnnotation:    "10s",
			},
			wantConnect: "30s",
			wantRead:    "20s",
			wantSend:    "10s",
		},
		{
			name: "only read timeout set",
			annotations: map[string]string{
				nginxProxyReadTimeoutAnnotation: "1m",
			},
			wantRead: "1m0s",
		},
		{
			name:        "no annotations",
			annotations: map[string]string{},
			wantNil:     true,
		},
		{
			name: "invalid value is skipped",
			annotations: map[string]string{
				nginxProxyConnectTimeoutAnnotation: "abc",
			},
			wantNil: true,
		},
		{
			name: "invalid value skipped but valid kept",
			annotations: map[string]string{
				nginxProxyConnectTimeoutAnnotation: "abc",
				nginxProxyReadTimeoutAnnotation:    "15s",
			},
			wantRead: "15s",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ingress := networkingv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{
					Name:        "example",
					Namespace:   "default",
					Annotations: tt.annotations,
				},
			}

			key := types.NamespacedName{Namespace: ingress.Namespace, Name: "route"}
			ir := providerir.ProviderIR{
				HTTPRoutes: map[types.NamespacedName]providerir.HTTPRouteContext{
					key: {
						HTTPRoute: gatewayv1.HTTPRoute{
							Spec: gatewayv1.HTTPRouteSpec{
								Rules: []gatewayv1.HTTPRouteRule{{}},
							},
						},
						RuleBackendSources: [][]providerir.BackendSource{
							{{Ingress: &ingress}},
						},
					},
				},
			}

			ProxyTimeoutsFeature(notifications.NoopNotify, nil, nil, &ir)

			got := ir.HTTPRoutes[key].ProviderSpecificIR.ProxyTimeoutsByRuleIdx[0]
			if (got == nil) != tt.wantNil {
				t.Fatalf("got nil = %v, want nil = %v", got == nil, tt.wantNil)
			}
			if tt.wantNil {
				return
			}

			assertDuration(t, "connect", got.Connect, tt.wantConnect)
			assertDuration(t, "read", got.Read, tt.wantRead)
			assertDuration(t, "send", got.Send, tt.wantSend)
		})
	}
}

func assertDuration(t *testing.T, name string, got *gatewayv1.Duration, want string) {
	t.Helper()
	if want == "" {
		if got != nil {
			t.Errorf("%s: expected nil, got %q", name, *got)
		}
		return
	}
	if got == nil {
		t.Fatalf("%s: expected %q, got nil", name, want)
	}
	if string(*got) != want {
		t.Errorf("%s: got %q, want %q", name, *got, want)
	}
}
