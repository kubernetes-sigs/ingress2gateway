/*
Copyright The Kubernetes Authors.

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
	"slices"
	"testing"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw"
	emitterir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/emitter_intermediate"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

type expectedPolicy struct {
	name      string
	namespace string
	target    string
	maxSize   string
}

func TestEmitClientSettingsPolicies(t *testing.T) {
	t.Parallel()
	routeA := types.NamespacedName{
		Namespace: "default",
		Name:      "route-a",
	}
	routeB := types.NamespacedName{
		Namespace: "default",
		Name:      "route-b",
	}
	otherRoute := types.NamespacedName{
		Namespace: "other",
		Name:      "route-other",
	}

	tests := []struct {
		name              string
		ir                emitterir.EmitterIR
		wantPolicies      []expectedPolicy
		wantNotifications []notifications.MessageType
		wantIRClearedFor  []types.NamespacedName
		wantIRRetainedFor []types.NamespacedName
	}{
		{
			name: "one rule and one body size",
			ir: emitterir.EmitterIR{
				HTTPRoutes: map[types.NamespacedName]emitterir.HTTPRouteContext{
					routeA: routeContext(routeA, 1, map[int]*emitterir.BodySize{
						0: {MaxSize: quantity("60k")},
					}),
				},
			},
			wantPolicies: []expectedPolicy{
				{
					name:      "route-a-client-settings",
					namespace: "default",
					target:    "route-a",
					maxSize:   "60k",
				},
			},
			wantIRClearedFor: []types.NamespacedName{routeA},
		},
		{
			name: "multiple rules, identical sizes",
			ir: emitterir.EmitterIR{
				HTTPRoutes: map[types.NamespacedName]emitterir.HTTPRouteContext{
					routeA: routeContext(routeA, 2, map[int]*emitterir.BodySize{
						0: {MaxSize: quantity("60k")},
						1: {MaxSize: quantity("60k")},
					}),
				},
			},
			wantPolicies: []expectedPolicy{
				{
					name:      "route-a-client-settings",
					namespace: "default",
					target:    "route-a",
					maxSize:   "60k",
				},
			},
			wantIRClearedFor: []types.NamespacedName{routeA},
		},
		{
			name: "multiple rules with conflicting sizes",
			ir: emitterir.EmitterIR{
				HTTPRoutes: map[types.NamespacedName]emitterir.HTTPRouteContext{
					routeA: routeContext(routeA, 2, map[int]*emitterir.BodySize{
						0: {MaxSize: quantity("60k")},
						1: {MaxSize: quantity("100k")},
					}),
				},
			},
			wantNotifications: []notifications.MessageType{
				notifications.ErrorNotification,
			},
			wantIRRetainedFor: []types.NamespacedName{routeA},
		},
		{
			name: "Multiple routes and namespaces",
			ir: emitterir.EmitterIR{
				HTTPRoutes: map[types.NamespacedName]emitterir.HTTPRouteContext{
					routeB: routeContext(routeB, 1, map[int]*emitterir.BodySize{
						0: {MaxSize: quantity("100k")},
					}),
					otherRoute: routeContext(otherRoute, 1, map[int]*emitterir.BodySize{
						0: {MaxSize: quantity("1m")},
					}),
				},
			},
			wantPolicies: []expectedPolicy{
				{
					name:      "route-b-client-settings",
					namespace: "default",
					target:    "route-b",
					maxSize:   "100k",
				},
				{
					name:      "route-other-client-settings",
					namespace: "other",
					target:    "route-other",
					maxSize:   "1m",
				},
			},
			wantIRClearedFor: []types.NamespacedName{
				routeB,
				otherRoute,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var gotNotifications []notifications.Notification

			notify := func(level notifications.MessageType, message string, objects ...client.Object) {
				gotNotifications = append(gotNotifications, notifications.Notification{
					Type:           level,
					Message:        message,
					CallingObjects: objects,
				})
			}
			emitter := &Emitter{
				builderMap: NewBuilderMap(),
				notify:     notify,
			}

			gatewayResources := i2gw.GatewayResources{}
			emitter.emitClientSettingsPolicies(tt.ir, &gatewayResources)

			if len(gatewayResources.GatewayExtensions) != len(tt.wantPolicies) {
				t.Fatalf("expected %d policies but got %d",
					len(tt.wantPolicies),
					len(gatewayResources.GatewayExtensions),
				)
			}

			for i, want := range tt.wantPolicies {
				t.Run("policy-"+want.name, func(t *testing.T) {
					t.Parallel()
					policy := gatewayResources.GatewayExtensions[i]

					if policy.GetAPIVersion() != "gateway.nginx.org/v1alpha1" {
						t.Errorf(
							"expected API version %q, got %q",
							"gateway.nginx.org/v1alpha1",
							policy.GetAPIVersion(),
						)
					}

					if policy.GetKind() != "ClientSettingsPolicy" {
						t.Errorf("Expected %q, got %q",
							"ClientSettingsPolicy",
							policy.GetKind(),
						)
					}

					if policy.GetName() != want.name {
						t.Errorf("Expected name %q, but got %q", want.name, policy.GetName())
					}

					if policy.GetNamespace() != want.namespace {
						t.Errorf("Expected namespace %q, but got %q", want.namespace, policy.GetNamespace())
					}

					targetName, found, err := unstructured.NestedString(
						policy.Object,
						"spec", "targetRef", "name",
					)

					if err != nil {
						t.Fatalf("reading targetRef.name: %v", err)
					}

					if !found {
						t.Fatalf("targetRef.name was not emitted")
					}

					if targetName != want.target {
						t.Errorf("expected targetRef.name %q, but got %q", want.target, targetName)
					}

					maxSize, found, err := unstructured.NestedString(
						policy.Object,
						"spec", "body", "maxSize",
					)

					if err != nil {
						t.Fatalf("reading body.mazSize %v", err)
					}

					if !found {
						t.Fatalf("body.maxSize was not emitted")
					}

					if maxSize != want.maxSize {
						t.Errorf(
							"expexted maxSize %q, but got %q",
							want.maxSize,
							maxSize,
						)
					}
				})
			}

			for _, key := range tt.wantIRClearedFor {
				if bodySizes := tt.ir.HTTPRoutes[key].BodySizeByRuleIdx; bodySizes != nil {
					t.Errorf(
						"expected BodySizeByRuleIdx for %s to be cleared, but got %v",
						key,
						bodySizes,
					)
				}
			}

			for _, key := range tt.wantIRRetainedFor {
				if bodySizes := tt.ir.HTTPRoutes[key].BodySizeByRuleIdx; bodySizes == nil {
					t.Errorf(
						"expected BodySizeByRuleIdx for %s to be retained",
						key,
					)
				}
			}

			if len(gotNotifications) != len(tt.wantNotifications) {
				t.Fatalf(
					"expected %d notifications, but got %d",
					len(tt.wantNotifications),
					len(gotNotifications),
				)
			}

			for i, wantType := range tt.wantNotifications {
				if gotNotifications[i].Type != wantType {
					t.Errorf(
						"notification %d: expected type %v, but got %v",
						i,
						wantType,
						gotNotifications[i].Type,
					)
				}
			}
		})
	}
}

func routeContext(key types.NamespacedName, ruleCount int, bodySizes map[int]*emitterir.BodySize) emitterir.HTTPRouteContext {
	return emitterir.HTTPRouteContext{
		HTTPRoute: gatewayv1.HTTPRoute{
			ObjectMeta: metav1.ObjectMeta{
				Name:      key.Name,
				Namespace: key.Namespace,
			},
			Spec: gatewayv1.HTTPRouteSpec{
				Rules: make([]gatewayv1.HTTPRouteRule, ruleCount),
			},
		},
		BodySizeByRuleIdx: bodySizes,
	}
}

func quantity(value string) *resource.Quantity {
	q := resource.MustParse(value)
	return &q
}

func snippets(ingressNamespace, ingressName, value string) *emitterir.Snippets {
	return &emitterir.Snippets{
		Source:   types.NamespacedName{Namespace: ingressNamespace, Name: ingressName},
		Value:    value,
		Metadata: emitterir.NewExtensionFeatureMetadata(ingressNamespace+"/"+ingressName, nil, "not supported"),
	}
}

func TestEmitSnippetsFilter(t *testing.T) {
	t.Parallel()

	httpKey := types.NamespacedName{Namespace: "default", Name: "cafe-cafe-example-com"}
	grpcKey := types.NamespacedName{Namespace: "default", Name: "grpc-cafe-example-com"}

	cafeSnippet := snippets("default", "cafe", "add_header X-Test value;")
	otherSnippet := snippets("default", "other", "return 200;")

	ir := emitterir.EmitterIR{
		HTTPRoutes: map[types.NamespacedName]emitterir.HTTPRouteContext{
			httpKey: {
				HTTPRoute: gatewayv1.HTTPRoute{
					ObjectMeta: metav1.ObjectMeta{Name: httpKey.Name, Namespace: httpKey.Namespace},
					Spec: gatewayv1.HTTPRouteSpec{Rules: []gatewayv1.HTTPRouteRule{
						{Filters: []gatewayv1.HTTPRouteFilter{{Type: gatewayv1.HTTPRouteFilterRequestHeaderModifier}}},
						{},
						{},
					}},
				},
				// rule 0 and 1 come from "cafe", rule 2 from "other"
				LocationSnippetsByRuleIdx: map[int]*emitterir.Snippets{0: cafeSnippet, 1: cafeSnippet, 2: otherSnippet},
			},
		},
		GRPCRoutes: map[types.NamespacedName]emitterir.GRPCRouteContext{
			grpcKey: {
				GRPCRoute: gatewayv1.GRPCRoute{
					ObjectMeta: metav1.ObjectMeta{Name: grpcKey.Name, Namespace: grpcKey.Namespace},
					Spec:       gatewayv1.GRPCRouteSpec{Rules: []gatewayv1.GRPCRouteRule{{}, {}}},
				},
				// only rule 1 has snippets; it shares the "cafe" Ingress with the HTTPRoute
				LocationSnippetsByRuleIdx: map[int]*emitterir.Snippets{1: cafeSnippet},
			},
		},
	}

	var gotNotifications []notifications.Notification
	emitter := &Emitter{
		builderMap: NewBuilderMap(),
		notify: func(level notifications.MessageType, message string, objects ...client.Object) {
			gotNotifications = append(gotNotifications, notifications.Notification{Type: level, Message: message, CallingObjects: objects})
		},
	}

	gatewayResources, errs := emitter.Emit(ir)
	if len(errs) > 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}

	// One filter per source Ingress, shared across HTTPRoute and GRPCRoute rules.
	wantFilters := map[string]string{
		"cafe-location-snippets":  "add_header X-Test value;",
		"other-location-snippets": "return 200;",
	}
	if len(gatewayResources.GatewayExtensions) != len(wantFilters) {
		t.Fatalf("expected %d SnippetsFilters, got %d", len(wantFilters), len(gatewayResources.GatewayExtensions))
	}
	for _, obj := range gatewayResources.GatewayExtensions {
		if obj.GetKind() != "SnippetsFilter" || obj.GetAPIVersion() != "gateway.nginx.org/v1alpha1" {
			t.Errorf("unexpected object %s %s", obj.GetAPIVersion(), obj.GetKind())
		}
		if obj.GetNamespace() != "default" {
			t.Errorf("filter %s: expected namespace default, got %q", obj.GetName(), obj.GetNamespace())
		}
		wantValue, ok := wantFilters[obj.GetName()]
		if !ok {
			t.Errorf("unexpected SnippetsFilter %q", obj.GetName())
			continue
		}
		snippetList, _, _ := unstructured.NestedSlice(obj.Object, "spec", "snippets")
		if len(snippetList) != 1 {
			t.Fatalf("filter %s: expected 1 snippet, got %d", obj.GetName(), len(snippetList))
		}
		snippet := snippetList[0].(map[string]interface{})
		if snippet["context"] != "http.server.location" || snippet["value"] != wantValue {
			t.Errorf("filter %s: got snippet %v, want context http.server.location value %q", obj.GetName(), snippet, wantValue)
		}
	}

	wantRef := func(name string) gatewayv1.LocalObjectReference {
		return gatewayv1.LocalObjectReference{Group: "gateway.nginx.org", Kind: "SnippetsFilter", Name: gatewayv1.ObjectName(name)}
	}

	httpRules := gatewayResources.HTTPRoutes[httpKey].Spec.Rules
	wantHTTPRefs := []string{"cafe-location-snippets", "cafe-location-snippets", "other-location-snippets"}
	for i, wantName := range wantHTTPRefs {
		filters := httpRules[i].Filters
		last := filters[len(filters)-1]
		if last.Type != gatewayv1.HTTPRouteFilterExtensionRef || last.ExtensionRef == nil || *last.ExtensionRef != wantRef(wantName) {
			t.Errorf("HTTPRoute rule %d: got filter %+v, want ExtensionRef to %s", i, last, wantName)
		}
	}
	if len(httpRules[0].Filters) != 2 || httpRules[0].Filters[0].Type != gatewayv1.HTTPRouteFilterRequestHeaderModifier {
		t.Errorf("HTTPRoute rule 0: existing filters not preserved: %+v", httpRules[0].Filters)
	}

	grpcRules := gatewayResources.GRPCRoutes[grpcKey].Spec.Rules
	if len(grpcRules[0].Filters) != 0 {
		t.Errorf("GRPCRoute rule 0: expected no filters, got %+v", grpcRules[0].Filters)
	}
	if len(grpcRules[1].Filters) != 1 ||
		grpcRules[1].Filters[0].Type != gatewayv1.GRPCRouteFilterExtensionRef ||
		*grpcRules[1].Filters[0].ExtensionRef != wantRef("cafe-location-snippets") {
		t.Errorf("GRPCRoute rule 1: got filters %+v, want ExtensionRef to cafe-location-snippets", grpcRules[1].Filters)
	}

	infoCount := 0
	for _, n := range gotNotifications {
		if n.Type == notifications.InfoNotification {
			infoCount++
		}
	}
	if infoCount != len(wantFilters) {
		t.Errorf("expected %d info notifications, got %d: %+v", len(wantFilters), infoCount, gotNotifications)
	}

	for _, n := range gotNotifications {
		if n.Type == notifications.WarningNotification {
			t.Errorf("unexpected warning for snippets handled by the nginx emitter: %s", n.Message)
		}
	}
	if ir.HTTPRoutes[httpKey].LocationSnippetsByRuleIdx != nil || ir.GRPCRoutes[grpcKey].LocationSnippetsByRuleIdx != nil {
		t.Errorf("expected LocationSnippetsByRuleIdx to be cleared after emitting")
	}
}

func TestEmitServerSnippetsFilter(t *testing.T) {
	t.Parallel()

	httpKey := types.NamespacedName{Namespace: "default", Name: "cafe-cafe-example-com"}
	grpcKey := types.NamespacedName{Namespace: "default", Name: "grpc-cafe-example-com"}

	cafeServer := snippets("default", "cafe", "location / { return 302 /coffee; }")
	otherServer := snippets("default", "other", "return 404;")
	cafeLocation := snippets("default", "cafe", "add_header X-Test value;")

	ir := emitterir.EmitterIR{
		HTTPRoutes: map[types.NamespacedName]emitterir.HTTPRouteContext{
			httpKey: {
				HTTPRoute: gatewayv1.HTTPRoute{
					ObjectMeta: metav1.ObjectMeta{Name: httpKey.Name, Namespace: httpKey.Namespace},
					Spec: gatewayv1.HTTPRouteSpec{Rules: []gatewayv1.HTTPRouteRule{
						{Filters: []gatewayv1.HTTPRouteFilter{{Type: gatewayv1.HTTPRouteFilterRequestHeaderModifier}}},
						{},
						{},
						{},
					}},
				},
				// rules 0 and 1 come from "cafe", rule 2 from "other", rule 3 from an Ingress without server snippets
				ServerSnippetsByRuleIdx: map[int]*emitterir.Snippets{0: cafeServer, 1: cafeServer, 2: otherServer},
				// rule 1 also has location snippets, so it references both filters
				LocationSnippetsByRuleIdx: map[int]*emitterir.Snippets{1: cafeLocation},
			},
		},
		GRPCRoutes: map[types.NamespacedName]emitterir.GRPCRouteContext{
			grpcKey: {
				GRPCRoute: gatewayv1.GRPCRoute{
					ObjectMeta: metav1.ObjectMeta{Name: grpcKey.Name, Namespace: grpcKey.Namespace},
					Spec:       gatewayv1.GRPCRouteSpec{Rules: []gatewayv1.GRPCRouteRule{{}, {}}},
				},
				// only rule 1 has server snippets; it shares the "cafe" Ingress with the HTTPRoute
				ServerSnippetsByRuleIdx: map[int]*emitterir.Snippets{1: cafeServer},
			},
		},
	}

	var gotNotifications []notifications.Notification
	emitter := &Emitter{
		builderMap: NewBuilderMap(),
		notify: func(level notifications.MessageType, message string, objects ...client.Object) {
			gotNotifications = append(gotNotifications, notifications.Notification{Type: level, Message: message, CallingObjects: objects})
		},
	}

	gatewayResources, errs := emitter.Emit(ir)
	if len(errs) > 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}

	// One filter per source Ingress and snippet context, shared across HTTPRoute and GRPCRoute rules.
	type wantSnippet struct{ context, value string }
	wantFilters := map[string]wantSnippet{
		"cafe-server-snippets":   {"http.server", "location / { return 302 /coffee; }"},
		"other-server-snippets":  {"http.server", "return 404;"},
		"cafe-location-snippets": {"http.server.location", "add_header X-Test value;"},
	}
	if len(gatewayResources.GatewayExtensions) != len(wantFilters) {
		t.Fatalf("expected %d SnippetsFilters, got %d", len(wantFilters), len(gatewayResources.GatewayExtensions))
	}
	for _, obj := range gatewayResources.GatewayExtensions {
		if obj.GetKind() != "SnippetsFilter" || obj.GetAPIVersion() != "gateway.nginx.org/v1alpha1" {
			t.Errorf("unexpected object %s %s", obj.GetAPIVersion(), obj.GetKind())
		}
		want, ok := wantFilters[obj.GetName()]
		if !ok {
			t.Errorf("unexpected SnippetsFilter %q", obj.GetName())
			continue
		}
		snippetList, _, _ := unstructured.NestedSlice(obj.Object, "spec", "snippets")
		if len(snippetList) != 1 {
			t.Fatalf("filter %s: expected 1 snippet, got %d", obj.GetName(), len(snippetList))
		}
		snippet := snippetList[0].(map[string]interface{})
		if snippet["context"] != want.context || snippet["value"] != want.value {
			t.Errorf("filter %s: got snippet %v, want context %s value %q", obj.GetName(), snippet, want.context, want.value)
		}
	}

	refNames := func(filters []gatewayv1.HTTPRouteFilter) []string {
		var names []string
		for _, f := range filters {
			if f.Type == gatewayv1.HTTPRouteFilterExtensionRef && f.ExtensionRef != nil {
				names = append(names, string(f.ExtensionRef.Name))
			}
		}
		return names
	}

	httpRules := gatewayResources.HTTPRoutes[httpKey].Spec.Rules
	wantHTTPRefs := [][]string{
		{"cafe-server-snippets"},
		{"cafe-location-snippets", "cafe-server-snippets"},
		{"other-server-snippets"},
		nil,
	}
	for i, want := range wantHTTPRefs {
		if got := refNames(httpRules[i].Filters); !slices.Equal(got, want) {
			t.Errorf("HTTPRoute rule %d: got ExtensionRefs %v, want %v", i, got, want)
		}
	}
	if len(httpRules[0].Filters) != 2 || httpRules[0].Filters[0].Type != gatewayv1.HTTPRouteFilterRequestHeaderModifier {
		t.Errorf("HTTPRoute rule 0: existing filters not preserved: %+v", httpRules[0].Filters)
	}

	grpcRules := gatewayResources.GRPCRoutes[grpcKey].Spec.Rules
	if len(grpcRules[0].Filters) != 0 {
		t.Errorf("GRPCRoute rule 0: expected no filters, got %+v", grpcRules[0].Filters)
	}
	wantRef := gatewayv1.LocalObjectReference{Group: "gateway.nginx.org", Kind: "SnippetsFilter", Name: "cafe-server-snippets"}
	if len(grpcRules[1].Filters) != 1 ||
		grpcRules[1].Filters[0].Type != gatewayv1.GRPCRouteFilterExtensionRef ||
		*grpcRules[1].Filters[0].ExtensionRef != wantRef {
		t.Errorf("GRPCRoute rule 1: got filters %+v, want ExtensionRef to cafe-server-snippets", grpcRules[1].Filters)
	}

	for _, n := range gotNotifications {
		if n.Type == notifications.WarningNotification {
			t.Errorf("unexpected warning for snippets handled by the nginx emitter: %s", n.Message)
		}
	}
	if ir.HTTPRoutes[httpKey].ServerSnippetsByRuleIdx != nil || ir.GRPCRoutes[grpcKey].ServerSnippetsByRuleIdx != nil {
		t.Errorf("expected ServerSnippetsByRuleIdx to be cleared after emitting")
	}
}
