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
	"fmt"
	"sort"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw"
	emitterir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/emitter_intermediate"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
)

func quantitiesEqual(a, b *resource.Quantity) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.Equal(*b)
}

// emitClientSettingsPolicies emits a route-scoped ClientSettingsPolicy.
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

		// ClientSettingsPolicy targets the entire HTTPRoute, so every rule on the
		// route must specify an identical BodySize configuration.
		valid := len(route.Spec.Rules) > 0 && len(route.BodySizeByRuleIdx) == len(route.Spec.Rules)
		var first *emitterir.BodySize

		if valid {
			for ruleIdx := 0; ruleIdx < len(route.Spec.Rules); ruleIdx++ {
				bodySize, exists := route.BodySizeByRuleIdx[ruleIdx]
				if !exists || bodySize == nil || (bodySize.MaxSize == nil && bodySize.BufferSize == nil) {
					valid = false
					break
				}
				if first == nil {
					first = bodySize
					continue
				}
				if !quantitiesEqual(first.MaxSize, bodySize.MaxSize) || !quantitiesEqual(first.BufferSize, bodySize.BufferSize) {
					valid = false
					break
				}
			}
		}

		if !valid || first == nil {
			e.notify(
				notifications.ErrorNotification,
				"skipping ClientSettingsPolicy as HTTPRoute rules have incomplete or conflicting body size",
				&route.HTTPRoute,
			)
			continue
		}

		var maxSizeStr, bufferSizeStr string
		if first.MaxSize != nil {
			var ok bool
			maxSizeStr, ok = toNginxSize(first.MaxSize)
			if !ok {
				e.notify(
					notifications.ErrorNotification,
					fmt.Sprintf("skipping ClientSettingsPolicy as max body size %q is outside NGINX Gateway Fabric's supported Size format", first.MaxSize.String()),
					&route.HTTPRoute,
				)
				continue
			}
		}
		if first.BufferSize != nil {
			var ok bool
			bufferSizeStr, ok = toNginxSize(first.BufferSize)
			if !ok {
				e.notify(
					notifications.ErrorNotification,
					fmt.Sprintf("skipping ClientSettingsPolicy as body buffer size %q is outside NGINX Gateway Fabric's supported Size format", first.BufferSize.String()),
					&route.HTTPRoute,
				)
				continue
			}
		}

		policyName := fmt.Sprintf("%s-client-settings", route.Name)
		policy := EmitClientSettings(
			policyName,
			route.Namespace,
			route.Name,
			maxSizeStr,
			bufferSizeStr,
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
		route.BodySizeByRuleIdx = nil
		ir.HTTPRoutes[routeKey] = route
	}
}
