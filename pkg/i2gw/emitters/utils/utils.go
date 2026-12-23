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

package utils

import (
	"fmt"
	"strings"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw"
	emitterir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/emitter_intermediate"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
	gatewayv1alpha2 "sigs.k8s.io/gateway-api/apis/v1alpha2"
	gatewayv1beta1 "sigs.k8s.io/gateway-api/apis/v1beta1"
)

// AddHTTPRouteRuleNames assigns sequential names ("rule-0", "rule-1", etc.)
// to all HTTPRoute rules in the EmitterIR. Emitters that support the extended
// HTTPRoute rule name field should call this at the start of their Emit method.
func AddHTTPRouteRuleNames(ir emitterir.EmitterIR) {
	for key, ctx := range ir.HTTPRoutes {
		for idx := range ctx.Spec.Rules {
			ctx.Spec.Rules[idx].Name = ptr.To(gatewayv1.SectionName(fmt.Sprintf("rule-%d", idx)))
		}
		ir.HTTPRoutes[key] = ctx
	}
}

type uniqueBackendRefsKey struct {
	Name      gatewayv1.ObjectName
	Namespace gatewayv1.Namespace
	Port      gatewayv1.PortNumber
	Group     gatewayv1.Group
	Kind      gatewayv1.Kind
}

// removeBackendRefsDuplicates removes duplicate backendRefs from a list of backendRefs.
func removeBackendRefsDuplicates(backendRefs []gatewayv1.HTTPBackendRef) []gatewayv1.HTTPBackendRef {
	uniqueBackendRefs := map[uniqueBackendRefsKey]*gatewayv1.HTTPBackendRef{}

	for _, backendRef := range backendRefs {
		var k uniqueBackendRefsKey

		group := gatewayv1.Group("")
		kind := gatewayv1.Kind("Service")

		if backendRef.Group != nil && *backendRef.Group != "core" {
			group = *backendRef.Group
		}

		if backendRef.Kind != nil {
			kind = *backendRef.Kind
		}

		k.Name = backendRef.Name
		k.Group = group
		k.Kind = kind

		if backendRef.Port != nil {
			k.Port = *backendRef.Port
		}

		if oldRef, exists := uniqueBackendRefs[k]; exists {
			if oldRef.Weight != nil && backendRef.Weight != nil {
				*oldRef.Weight += *backendRef.Weight
			}
		} else {
			uniqueBackendRefs[k] = backendRef.DeepCopy()
		}
	}
	result := make([]gatewayv1.HTTPBackendRef, 0, len(uniqueBackendRefs))
	for _, backendRef := range uniqueBackendRefs {
		result = append(result, *backendRef)
	}
	return result
}

// ToGatewayResources converts the received emitterir.IR to i2gw.GatewayResource
// without taking into consideration any emitter specific logic.
func ToGatewayResources(ir emitterir.EmitterIR) (i2gw.GatewayResources, field.ErrorList) {
	gatewayResources := i2gw.GatewayResources{
		Gateways:           make(map[types.NamespacedName]gatewayv1.Gateway),
		HTTPRoutes:         make(map[types.NamespacedName]gatewayv1.HTTPRoute),
		GatewayClasses:     make(map[types.NamespacedName]gatewayv1.GatewayClass),
		GRPCRoutes:         make(map[types.NamespacedName]gatewayv1.GRPCRoute),
		TLSRoutes:          make(map[types.NamespacedName]gatewayv1.TLSRoute),
		TCPRoutes:          make(map[types.NamespacedName]gatewayv1alpha2.TCPRoute),
		UDPRoutes:          make(map[types.NamespacedName]gatewayv1alpha2.UDPRoute),
		BackendTLSPolicies: make(map[types.NamespacedName]gatewayv1.BackendTLSPolicy),
		ReferenceGrants:    make(map[types.NamespacedName]gatewayv1beta1.ReferenceGrant),
	}
	for key, gatewayContext := range ir.Gateways {
		gatewayResources.Gateways[key] = gatewayContext.Gateway
	}
	for key, httpRouteContext := range ir.HTTPRoutes {
		gatewayResources.HTTPRoutes[key] = httpRouteContext.HTTPRoute
		hr := gatewayResources.HTTPRoutes[key]
		for i := range hr.Spec.Rules {
			hr.Spec.Rules[i].BackendRefs = removeBackendRefsDuplicates(hr.Spec.Rules[i].BackendRefs)
		}
		gatewayResources.HTTPRoutes[key] = hr
	}
	for key, val := range ir.GatewayClasses {
		gatewayResources.GatewayClasses[key] = val.GatewayClass
	}
	for key, val := range ir.GRPCRoutes {
		gatewayResources.GRPCRoutes[key] = val.GRPCRoute
	}
	for key, val := range ir.TLSRoutes {
		gatewayResources.TLSRoutes[key] = val.TLSRoute
	}
	for key, val := range ir.TCPRoutes {
		gatewayResources.TCPRoutes[key] = val.TCPRoute
	}
	for key, val := range ir.UDPRoutes {
		gatewayResources.UDPRoutes[key] = val.UDPRoute
	}
	for key, val := range ir.BackendTLSPolicies {
		gatewayResources.BackendTLSPolicies[key] = val.BackendTLSPolicy
	}
	for key, val := range ir.ReferenceGrants {
		gatewayResources.ReferenceGrants[key] = val.ReferenceGrant
	}
	return gatewayResources, nil
}

func LogUnparsedErrors(ir emitterir.EmitterIR, notify notifications.NotifyFunc) {
	// currently, we only really have unparsed errors in the HTTPRouteContext, but we can expand this function as needed if we have unparsed errors in other contexts in the future.
	for _, httpRouteContext := range ir.HTTPRoutes {
		for _, unparsedExtension := range httpRouteContext.UnparsedExtensions() {
			if unparsedExtension == nil {
				continue
			}
			source := unparsedExtension.Source()
			paths := strings.Builder{}
			for _, p := range unparsedExtension.Paths() {
				paths.WriteString(p.String())
				paths.WriteString(", ")
			}

			message := unparsedExtension.FailureMessage()

			notify(notifications.WarningNotification,
				fmt.Sprintf("Failed to apply %s from %s: %s", strings.TrimSuffix(paths.String(), ", "), source, message),
				&httpRouteContext.HTTPRoute,
			)
		}
	}

	for _, grpcRouteContext := range ir.GRPCRoutes {
		for _, unparsedExtension := range grpcRouteContext.UnparsedExtensions() {
			if unparsedExtension == nil {
				continue
			}
			paths := make([]string, 0, len(unparsedExtension.Paths()))
			for _, p := range unparsedExtension.Paths() {
				paths = append(paths, p.String())
			}
			notify(notifications.WarningNotification,
				fmt.Sprintf("Failed to apply %s from %s: %s",
					strings.Join(paths, ", "), unparsedExtension.Source(), unparsedExtension.FailureMessage()),
				&grpcRouteContext.GRPCRoute,
			)
		}
	}

	for svcKey, serviceContext := range ir.Services {
		for _, unparsedExtension := range serviceContext.UnparsedExtensions() {
			if unparsedExtension == nil {
				continue
			}
			meta := unparsedExtension

			source := meta.Source()
			paths := strings.Builder{}
			for _, p := range meta.Paths() {
				paths.WriteString(p.String())
				paths.WriteString(", ")
			}

			message := meta.FailureMessage()

			svc := corev1.Service{
				TypeMeta: metav1.TypeMeta{
					Kind:       "Service",
					APIVersion: "v1",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      svcKey.Name,
					Namespace: svcKey.Namespace,
				},
			}

			notify(notifications.WarningNotification,
				fmt.Sprintf("failed to parse %s from Ingress %s: %s", source, strings.TrimSuffix(paths.String(), ", "), message),
				&svc,
			)
		}
	}
}
