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

package providerir

import (
	emitterir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/emitter_intermediate"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/emitter_intermediate/gce"
	"k8s.io/apimachinery/pkg/types"
)

func ToEmitterIR(pIR ProviderIR) emitterir.EmitterIR {
	eIR := emitterir.EmitterIR{
		Gateways:           make(map[types.NamespacedName]emitterir.GatewayContext),
		HTTPRoutes:         make(map[types.NamespacedName]emitterir.HTTPRouteContext),
		GatewayClasses:     make(map[types.NamespacedName]emitterir.GatewayClassContext),
		TLSRoutes:          make(map[types.NamespacedName]emitterir.TLSRouteContext),
		TCPRoutes:          make(map[types.NamespacedName]emitterir.TCPRouteContext),
		UDPRoutes:          make(map[types.NamespacedName]emitterir.UDPRouteContext),
		GRPCRoutes:         make(map[types.NamespacedName]emitterir.GRPCRouteContext),
		BackendTLSPolicies: make(map[types.NamespacedName]emitterir.BackendTLSPolicyContext),
		ReferenceGrants:    make(map[types.NamespacedName]emitterir.ReferenceGrantContext),
		Services:           make(map[types.NamespacedName]emitterir.ServiceContext),
		GceServices:        make(map[types.NamespacedName]gce.ServiceIR),
	}

	for k, v := range pIR.Gateways {
		ctx := emitterir.GatewayContext{Gateway: v.Gateway}
		if v.ProviderSpecificIR.Gce != nil {
			ctx.Gce = v.ProviderSpecificIR.Gce
		}
		eIR.Gateways[k] = ctx
	}
	for k, v := range pIR.HTTPRoutes {
		ctx := emitterir.HTTPRouteContext{HTTPRoute: v.HTTPRoute}
		copyBodySizeToEmitterIR(v.ProviderSpecificIR, &ctx)
		ctx.LocationSnippetsByRuleIdx = v.ProviderSpecificIR.LocationSnippetsByRuleIdx
		ctx.ServerSnippetsByRuleIdx = v.ProviderSpecificIR.ServerSnippetsByRuleIdx
		copyPathRewriteToEmitterIR(v.ProviderSpecificIR, &ctx)
		eIR.HTTPRoutes[k] = ctx
	}
	for k, v := range pIR.GatewayClasses {
		eIR.GatewayClasses[k] = emitterir.GatewayClassContext{GatewayClass: v}
	}
	for k, v := range pIR.TLSRoutes {
		eIR.TLSRoutes[k] = emitterir.TLSRouteContext{TLSRoute: v}
	}
	for k, v := range pIR.TCPRoutes {
		eIR.TCPRoutes[k] = emitterir.TCPRouteContext{TCPRoute: v}
	}
	for k, v := range pIR.UDPRoutes {
		eIR.UDPRoutes[k] = emitterir.UDPRouteContext{UDPRoute: v}
	}
	for k, v := range pIR.GRPCRoutes {
		ctx := emitterir.GRPCRouteContext{GRPCRoute: v.GRPCRoute}
		ctx.LocationSnippetsByRuleIdx = v.ProviderSpecificIR.LocationSnippetsByRuleIdx
		ctx.ServerSnippetsByRuleIdx = v.ProviderSpecificIR.ServerSnippetsByRuleIdx
		eIR.GRPCRoutes[k] = ctx
	}
	for k, v := range pIR.BackendTLSPolicies {
		eIR.BackendTLSPolicies[k] = emitterir.BackendTLSPolicyContext{BackendTLSPolicy: v}
	}
	for k, v := range pIR.ReferenceGrants {
		eIR.ReferenceGrants[k] = emitterir.ReferenceGrantContext{ReferenceGrant: v}
	}
	for k, v := range pIR.Services {
		eIR.Services[k] = emitterir.ServiceContext{
			SessionAffinity: v.SessionAffinity,
		}
		if v.Gce != nil {
			eIR.GceServices[k] = *v.Gce
		}
	}

	return eIR
}

func copyBodySizeToEmitterIR(providerRoute ProviderSpecificHTTPRouteIR, emitterRoute *emitterir.HTTPRouteContext) {
	if len(providerRoute.BodySizeByRuleIdx) == 0 {
		return
	}
	emitterRoute.BodySizeByRuleIdx = providerRoute.BodySizeByRuleIdx
}

func copyPathRewriteToEmitterIR(providerRoute ProviderSpecificHTTPRouteIR, emitterRoute *emitterir.HTTPRouteContext) {
	if len(providerRoute.PathRewriteByRuleIdx) == 0 {
		return
	}
	emitterRoute.PathRewriteByRuleIdx = providerRoute.PathRewriteByRuleIdx
}
