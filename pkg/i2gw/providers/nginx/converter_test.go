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

package nginx

import (
	"reflect"
	"strings"
	"testing"

	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	providerir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/provider_intermediate"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestNewResourcesToIRConverter(t *testing.T) {
	tests := []struct {
		name string
		want *resourcesToIRConverter
	}{
		{
			name: "basic",
			want: &resourcesToIRConverter{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := newResourcesToIRConverter(notifications.NoopNotify); got == nil {
				t.Errorf("newResourcesToIRConverter() = %v, want non-nil", got)
			}
		})
	}
}

func TestConvertWarnsOnUnsupportedAnnotation(t *testing.T) {
	newStorage := func(annotations map[string]string) *storage {
		s := newResourceStorage()
		key := types.NamespacedName{Namespace: "default", Name: "ing"}
		pathType := networkingv1.PathTypePrefix
		s.Ingresses[key] = &networkingv1.Ingress{
			ObjectMeta: metav1.ObjectMeta{Name: "ing", Namespace: "default", Annotations: annotations},
			Spec: networkingv1.IngressSpec{
				Rules: []networkingv1.IngressRule{{
					Host: "example.com",
					IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{
						Paths: []networkingv1.HTTPIngressPath{{
							Path:     "/",
							PathType: &pathType,
							Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{
								Name: "svc", Port: networkingv1.ServiceBackendPort{Number: 80},
							}},
						}},
					}},
				}},
			},
		}
		return s
	}

	var warnings []string
	notify := func(level notifications.MessageType, message string, _ ...client.Object) {
		if level == notifications.WarningNotification {
			warnings = append(warnings, message)
		}
	}

	irWith, errs := newResourcesToIRConverter(notify).convert(newStorage(map[string]string{"nginx.org/foo": "bar"}))
	if len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], "nginx.org/foo:") {
		t.Fatalf("expected one warning for nginx.org/foo, got %v", warnings)
	}

	// The warning must not change the generated Gateway API resources.
	// (The IR also holds pointers to the source Ingress, which legitimately carries the annotation.)
	irWithout, errs := newResourcesToIRConverter(notifications.NoopNotify).convert(newStorage(nil))
	if len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}

	routesOf := func(ir providerir.ProviderIR) map[types.NamespacedName]gatewayv1.HTTPRoute {
		out := map[types.NamespacedName]gatewayv1.HTTPRoute{}
		for k, v := range ir.HTTPRoutes {
			out[k] = v.HTTPRoute
		}
		return out
	}
	gatewaysOf := func(ir providerir.ProviderIR) map[types.NamespacedName]gatewayv1.Gateway {
		out := map[types.NamespacedName]gatewayv1.Gateway{}
		for k, v := range ir.Gateways {
			out[k] = v.Gateway
		}
		return out
	}
	if !reflect.DeepEqual(gatewaysOf(irWith), gatewaysOf(irWithout)) ||
		!reflect.DeepEqual(routesOf(irWith), routesOf(irWithout)) {
		t.Errorf("generated resources differ when an unsupported annotation is present")
	}
}
