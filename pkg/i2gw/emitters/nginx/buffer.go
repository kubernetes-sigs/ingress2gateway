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

	ngfv1alpha1 "github.com/nginx/nginx-gateway-fabric/v2/apis/v1alpha1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw"
	emitterir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/emitter_intermediate"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
)

// sortedRouteKeys returns the HTTPRoute keys of the IR in a deterministic order.
func sortedRouteKeys(ir emitterir.EmitterIR) []types.NamespacedName {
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

	return routeKeys
}

// emitClientSettingsPolicies emits a route-scoped ClientSettingsPolicy
func (e *Emitter) emitClientSettingsPolicies(ir emitterir.EmitterIR, gatewayResources *i2gw.GatewayResources) {
	for _, routeKey := range sortedRouteKeys(ir) {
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

// emitProxySettingsPolicies emits a route-scoped ProxySettingsPolicy
func (e *Emitter) emitProxySettingsPolicies(ir emitterir.EmitterIR, gatewayResources *i2gw.GatewayResources) {
	for _, routeKey := range sortedRouteKeys(ir) {
		route := ir.HTTPRoutes[routeKey]

		if len(route.ProxyTimeoutsByRuleIdx) == 0 {
			continue
		}

		ruleIndexes := make([]int, 0, len(route.ProxyTimeoutsByRuleIdx))
		for ruleIdx := range route.ProxyTimeoutsByRuleIdx {
			ruleIndexes = append(ruleIndexes, ruleIdx)
		}
		// sorting makes output deterministic for testing
		sort.Ints(ruleIndexes)

		var connect, read, send *gatewayv1.Duration
		valid := true

		for _, ruleIdx := range ruleIndexes {
			if ruleIdx < 0 || ruleIdx >= len(route.Spec.Rules) {
				valid = false
				break
			}

			timeouts := route.ProxyTimeoutsByRuleIdx[ruleIdx]
			if timeouts == nil {
				continue
			}

			if !mergeDuration(&connect, timeouts.Connect) ||
				!mergeDuration(&read, timeouts.Read) ||
				!mergeDuration(&send, timeouts.Send) {
				valid = false
				break
			}
		}

		if !valid {
			e.notify(
				notifications.ErrorNotification,
				"skipping ProxySettingsPolicy as HTTPRoute rules have conflicting proxy timeouts",
				&route.HTTPRoute,
			)
			continue
		}

		if connect == nil && read == nil && send == nil {
			continue
		}

		ngfConnect, ngfRead, ngfSend, err := convertDurations(connect, read, send)
		if err != nil {
			e.notify(
				notifications.ErrorNotification,
				fmt.Sprintf("skipping ProxySettingsPolicy for route %s/%s: %v", route.Namespace, route.Name, err),
				&route.HTTPRoute,
			)
			continue
		}

		policyName := fmt.Sprintf("%s-proxy-settings", route.Name)
		policy := EmitProxySettings(
			policyName,
			route.Namespace,
			route.Name,
			ngfConnect,
			ngfRead,
			ngfSend,
		)

		object, convErr := i2gw.CastToUnstructured(policy)
		if convErr != nil {
			e.notify(
				notifications.ErrorNotification,
				fmt.Sprintf("failed to convert ProxySettingsPolicy %s: %v", policyName, convErr),
				policy,
			)
			continue
		}

		gatewayResources.GatewayExtensions = append(gatewayResources.GatewayExtensions, *object)

		route.ProxyTimeoutsByRuleIdx = nil
		ir.HTTPRoutes[routeKey] = route
	}
}

// convertDurations converts the connect, read and send Gateway API Durations to
// their NGINX Gateway Fabric equivalents, returning the first conversion error.
func convertDurations(
	connect, read, send *gatewayv1.Duration,
) (ngfConnect, ngfRead, ngfSend *ngfv1alpha1.Duration, err error) {
	if ngfConnect, err = convertOptionalDuration(connect); err != nil {
		return nil, nil, nil, err
	}
	if ngfRead, err = convertOptionalDuration(read); err != nil {
		return nil, nil, nil, err
	}
	if ngfSend, err = convertOptionalDuration(send); err != nil {
		return nil, nil, nil, err
	}
	return ngfConnect, ngfRead, ngfSend, nil
}

// mergeDuration merges an incoming duration into dst. It returns false if dst is
// already set to a different value, indicating a conflict.
func mergeDuration(dst **gatewayv1.Duration, incoming *gatewayv1.Duration) bool {
	if incoming == nil {
		return true
	}
	if *dst == nil {
		*dst = incoming
		return true
	}
	return **dst == *incoming
}

// convertOptionalDuration converts an optional Gateway API Duration to an NGF
// Duration, returning nil when the input is nil.
func convertOptionalDuration(d *gatewayv1.Duration) (*ngfv1alpha1.Duration, error) {
	if d == nil {
		return nil, nil
	}
	converted, err := toNginxDuration(d)
	if err != nil {
		return nil, err
	}
	return &converted, nil
}
