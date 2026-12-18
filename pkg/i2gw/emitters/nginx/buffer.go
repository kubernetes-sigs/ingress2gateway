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
	"cmp"
	"fmt"
	"maps"
	"slices"
	"sort"

	ngfv1alpha1 "github.com/nginx/nginx-gateway-fabric/v2/apis/v1alpha1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw"
	emitterir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/emitter_intermediate"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
)

// emitClientSettingsPolicies emits a route-scoped ClientSettingsPolicy
func (e *Emitter) emitClientSettingsPolicies(ir emitterir.EmitterIR, gatewayResources *i2gw.GatewayResources) {
	routeKeys := make([]types.NamespacedName, 0, len(ir.HTTPRoutes))
	for key := range ir.HTTPRoutes {
		routeKeys = append(routeKeys, key)
	}

	sort.Slice(routeKeys, func(i, j int) bool {
		if routeKeys[i].Namespace == routeKeys[j].Namespace {
			return routeKeys[i].Name < routeKeys[j].Name
		}
		return routeKeys[i].Namespace < routeKeys[j].Namespace
	})

	for _, routeKey := range routeKeys {
		route := ir.HTTPRoutes[routeKey]

		if len(route.BodySizeByRuleIdx) == 0 {
			continue
		}

		ruleIndexes := make([]int, 0, len(route.BodySizeByRuleIdx))
		for ruleIdx := range route.BodySizeByRuleIdx {
			ruleIndexes = append(ruleIndexes, ruleIdx)
		}
		// sorting makes output deterministic for testing
		sort.Ints(ruleIndexes)

		var maxSize *resource.Quantity
		valid := true
		hasUnsupportedBufferSize := false

		for _, ruleIdx := range ruleIndexes {
			if ruleIdx < 0 || ruleIdx >= len(route.Spec.Rules) {
				valid = false
				break
			}

			bodySize := route.BodySizeByRuleIdx[ruleIdx]
			if bodySize == nil || bodySize.MaxSize == nil {
				valid = false
				break
			}
			if maxSize == nil {
				maxSize = bodySize.MaxSize
				continue
			}

			if !maxSize.Equal(*bodySize.MaxSize) {
				valid = false
				break
			}
		}

		for _, bodySize := range route.BodySizeByRuleIdx {
			if bodySize != nil && bodySize.BufferSize != nil {
				hasUnsupportedBufferSize = true
				break
			}
		}

		if hasUnsupportedBufferSize {
			e.notify(
				notifications.WarningNotification,
				"skipping ClientSettingsPolicy as body buffer size is not supported",
				&route.HTTPRoute,
			)
			continue
		}

		if !valid || maxSize == nil {
			e.notify(
				notifications.ErrorNotification,
				"skipping ClientSettingsPolicy as HTTPRoute rules have incomplete or conflicting body size",
				&route.HTTPRoute,
			)
			continue
		}

		policyName := fmt.Sprintf("%s-client-settings", route.Name)
		policy := EmitClientSettings(
			policyName,
			route.Namespace,
			route.Name,
			maxSize.String(),
		)

		object, err := i2gw.CastToUnstructured(policy)
		if err != nil {
			e.notify(
				notifications.ErrorNotification,
				fmt.Sprintf("failed to convert ClientSettingsPolicy %s: %v", policyName, err),
				policy,
			)
			continue
		}

		gatewayResources.GatewayExtensions = append(gatewayResources.GatewayExtensions, *object)

		// mark successfully emitted as processed
		fullyProcessed := true
		for _, bodySize := range route.BodySizeByRuleIdx {
			if bodySize != nil && bodySize.BufferSize != nil {
				fullyProcessed = false
				break
			}
		}

		if fullyProcessed {
			route.BodySizeByRuleIdx = nil
			ir.HTTPRoutes[routeKey] = route
		}
	}
}

// snippetsKind describes one kind of snippet (location or server) so a single code path can emit its SnippetsFilters.
type snippetsKind struct {
	name        string
	context     ngfv1alpha1.NginxContext
	httpRouteBy func(*emitterir.HTTPRouteContext) *map[int]*emitterir.Snippets
	grpcRouteBy func(*emitterir.GRPCRouteContext) *map[int]*emitterir.Snippets
}

var (
	locationSnippets = snippetsKind{
		name:    "location",
		context: ngfv1alpha1.NginxContextHTTPServerLocation,
		httpRouteBy: func(c *emitterir.HTTPRouteContext) *map[int]*emitterir.Snippets {
			return &c.LocationSnippetsByRuleIdx
		},
		grpcRouteBy: func(c *emitterir.GRPCRouteContext) *map[int]*emitterir.Snippets {
			return &c.LocationSnippetsByRuleIdx
		},
	}
	serverSnippets = snippetsKind{
		name:    "server",
		context: ngfv1alpha1.NginxContextHTTPServer,
		httpRouteBy: func(c *emitterir.HTTPRouteContext) *map[int]*emitterir.Snippets {
			return &c.ServerSnippetsByRuleIdx
		},
		grpcRouteBy: func(c *emitterir.GRPCRouteContext) *map[int]*emitterir.Snippets {
			return &c.ServerSnippetsByRuleIdx
		},
	}
)

// emitLocationSnippetsFilter emits one SnippetsFilter per source Ingress with location snippets, and attaches
// it via an ExtensionRef filter to every HTTPRoute and GRPCRoute rule generated from that Ingress.
func (e *Emitter) emitLocationSnippetsFilter(ir emitterir.EmitterIR, gatewayResources *i2gw.GatewayResources) {
	e.emitSnippetsFilters(locationSnippets, ir, gatewayResources)
}

// emitServerSnippetsFilter emits one SnippetsFilter per source Ingress with server snippets, and attaches
// it via an ExtensionRef filter to every HTTPRoute and GRPCRoute rule generated from that Ingress.
func (e *Emitter) emitServerSnippetsFilter(ir emitterir.EmitterIR, gatewayResources *i2gw.GatewayResources) {
	e.emitSnippetsFilters(serverSnippets, ir, gatewayResources)
}

func (e *Emitter) emitSnippetsFilters(kind snippetsKind, ir emitterir.EmitterIR, gatewayResources *i2gw.GatewayResources) {
	filters := map[types.NamespacedName]*ngfv1alpha1.SnippetsFilter{}

	// filterFor returns the name of the SnippetsFilter for the snippet's source Ingress, creating it on first use.
	filterFor := func(snippets *emitterir.Snippets) string {
		key := types.NamespacedName{
			Namespace: snippets.Source.Namespace,
			Name:      fmt.Sprintf("%s-%s-snippets", snippets.Source.Name, kind.name),
		}
		if _, exists := filters[key]; !exists {
			filters[key] = EmitSnippetsFilter(key.Name, key.Namespace, kind.context, snippets.Value)
		}
		return key.Name
	}

	for _, routeKey := range sortedRouteKeys(ir.HTTPRoutes) {
		routeCtx := ir.HTTPRoutes[routeKey]
		snippetsByRule := kind.httpRouteBy(&routeCtx)
		if len(*snippetsByRule) == 0 {
			continue
		}

		route := gatewayResources.HTTPRoutes[routeKey]
		rules := slices.Clone(route.Spec.Rules)
		for _, ruleIdx := range slices.Sorted(maps.Keys(*snippetsByRule)) {
			snippets := (*snippetsByRule)[ruleIdx]
			if snippets == nil || ruleIdx < 0 || ruleIdx >= len(rules) {
				continue
			}

			rules[ruleIdx].Filters = append(slices.Clone(rules[ruleIdx].Filters), gatewayv1.HTTPRouteFilter{
				Type:         gatewayv1.HTTPRouteFilterExtensionRef,
				ExtensionRef: snippetsFilterExtensionRef(filterFor(snippets)),
			})
		}
		route.Spec.Rules = rules
		gatewayResources.HTTPRoutes[routeKey] = route

		*snippetsByRule = nil
		ir.HTTPRoutes[routeKey] = routeCtx
	}

	for _, routeKey := range sortedRouteKeys(ir.GRPCRoutes) {
		routeCtx := ir.GRPCRoutes[routeKey]
		snippetsByRule := kind.grpcRouteBy(&routeCtx)
		if len(*snippetsByRule) == 0 {
			continue
		}
		route := gatewayResources.GRPCRoutes[routeKey]
		rules := slices.Clone(route.Spec.Rules)
		for _, ruleIdx := range slices.Sorted(maps.Keys(*snippetsByRule)) {
			snippets := (*snippetsByRule)[ruleIdx]
			if snippets == nil || ruleIdx < 0 || ruleIdx >= len(rules) {
				continue
			}
			rules[ruleIdx].Filters = append(slices.Clone(rules[ruleIdx].Filters), gatewayv1.GRPCRouteFilter{
				Type:         gatewayv1.GRPCRouteFilterExtensionRef,
				ExtensionRef: snippetsFilterExtensionRef(filterFor(snippets)),
			})
		}
		route.Spec.Rules = rules
		gatewayResources.GRPCRoutes[routeKey] = route

		*snippetsByRule = nil
		ir.GRPCRoutes[routeKey] = routeCtx
	}

	for _, key := range sortedRouteKeys(filters) {
		filter := filters[key]
		object, err := i2gw.CastToUnstructured(filter)
		if err != nil {
			e.notify(
				notifications.ErrorNotification,
				fmt.Sprintf("failed to convert SnippetsFilter %s: %v", key.Name, err),
				filter,
			)
			continue
		}
		gatewayResources.GatewayExtensions = append(gatewayResources.GatewayExtensions, *object)
		e.notify(
			notifications.InfoNotification,
			"SnippetsFilter requires snippets to be enabled in NGINX Gateway Fabric (Helm: nginxGateway.snippets.enable=true); "+
				"snippet contents are not validated",
			filter,
		)
	}
}

// sortedRouteKeys returns the map keys ordered by namespace then name, for deterministic output.
func sortedRouteKeys[V any](m map[types.NamespacedName]V) []types.NamespacedName {
	return slices.SortedFunc(maps.Keys(m), func(a, b types.NamespacedName) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
	})
}
