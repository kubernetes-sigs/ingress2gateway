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
	"slices"
	"sort"

	ngfv1alpha1 "github.com/nginx/nginx-gateway-fabric/v2/apis/v1alpha1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw"
	emitterir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/emitter_intermediate"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
)

// emitAccessPolicies emits route-scoped NGINX Gateway Fabric AccessPolicy resources
// from IPRangeControlByRuleIdx.
func (e *Emitter) emitAccessPolicies(ir emitterir.EmitterIR, gatewayResources *i2gw.GatewayResources) {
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

		if len(route.IPRangeControlByRuleIdx) == 0 {
			continue
		}

		// AccessPolicy targets the entire HTTPRoute, so all rules on the route
		// must share the same IP range control configuration.
		valid := len(route.Spec.Rules) > 0 && len(route.IPRangeControlByRuleIdx) == len(route.Spec.Rules)
		var first *emitterir.IPRangeControl

		if valid {
			for ruleIdx := 0; ruleIdx < len(route.Spec.Rules); ruleIdx++ {
				ipCtrl, exists := route.IPRangeControlByRuleIdx[ruleIdx]
				if !exists || ipCtrl == nil || (len(ipCtrl.AllowList) == 0 && len(ipCtrl.DenyList) == 0) {
					valid = false
					break
				}
				if first == nil {
					first = ipCtrl
					continue
				}
				if !slices.Equal(first.AllowList, ipCtrl.AllowList) || !slices.Equal(first.DenyList, ipCtrl.DenyList) {
					valid = false
					break
				}
			}
		}

		if !valid || first == nil {
			e.notify(
				notifications.ErrorNotification,
				"skipping AccessPolicy as HTTPRoute rules have incomplete or conflicting IP range control",
				&route.HTTPRoute,
			)
			continue
		}

		bothPresent := len(first.AllowList) > 0 && len(first.DenyList) > 0
		var policies []*ngfv1alpha1.AccessPolicy

		if len(first.DenyList) > 0 {
			name := fmt.Sprintf("%s-access", route.Name)
			if bothPresent {
				name = fmt.Sprintf("%s-access-deny", route.Name)
			}
			policies = append(policies, EmitAccessPolicy(name, route.Namespace, route.Name, ngfv1alpha1.AccessPolicyActionDeny, first.DenyList))
		}
		if len(first.AllowList) > 0 {
			name := fmt.Sprintf("%s-access", route.Name)
			if bothPresent {
				name = fmt.Sprintf("%s-access-allow", route.Name)
			}
			policies = append(policies, EmitAccessPolicy(name, route.Namespace, route.Name, ngfv1alpha1.AccessPolicyActionAllow, first.AllowList))
		}

		convertedAll := true
		for _, policy := range policies {
			object, err := i2gw.CastToUnstructured(policy)
			if err != nil {
				e.notify(
					notifications.ErrorNotification,
					fmt.Sprintf("failed to convert AccessPolicy %s: %v", policy.Name, err),
					policy,
				)
				convertedAll = false
				continue
			}
			gatewayResources.GatewayExtensions = append(gatewayResources.GatewayExtensions, *object)
		}

		if convertedAll {
			route.IPRangeControlByRuleIdx = nil
			ir.HTTPRoutes[routeKey] = route
		}
	}
}
