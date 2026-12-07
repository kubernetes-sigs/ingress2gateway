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
	"strings"

	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	emitterir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/emitter_intermediate"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	providerir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/provider_intermediate"
)

// ProxyTimeoutsFeature processes proxy-send-timeouts, proxy-read-timeouts and proxy-connect-timeouts
// and converts to IR
func ProxyTimeoutsFeature(notify notifications.NotifyFunc, _ []networkingv1.Ingress, _ map[types.NamespacedName]map[string]int32, pIR *providerir.ProviderIR) field.ErrorList {
	for key, route := range pIR.HTTPRoutes {
		for ruleIdx := range route.HTTPRoute.Spec.Rules {
			if ruleIdx >= len(route.RuleBackendSources) {
				continue
			}

			ingress := ingressForRule(route.RuleBackendSources[ruleIdx])
			if ingress == nil {
				continue
			}

			timeouts := processProxyTimeoutAnnotations(notify, *ingress)
			if timeouts == nil {
				continue
			}

			if route.ProviderSpecificIR.ProxyTimeoutsByRuleIdx == nil {
				route.ProviderSpecificIR.ProxyTimeoutsByRuleIdx =
					make(map[int]*emitterir.ProxyTimeouts)
			}

			route.ProviderSpecificIR.ProxyTimeoutsByRuleIdx[ruleIdx] = timeouts
		}
		pIR.HTTPRoutes[key] = route
	}
	return nil
}

// processProxyTimeoutAnnotations parses the proxy timeout annotations on an Ingress and returns the proxy timeout
// values, or nil if none of the annotations are present or valid.
func processProxyTimeoutAnnotations(notify notifications.NotifyFunc, ingress networkingv1.Ingress) *emitterir.ProxyTimeouts {
	var (
		connect, read, send *gatewayv1.Duration
	)

	for _, mapping := range []struct {
		annotation string
		target     **gatewayv1.Duration
	}{
		{nginxProxyConnectTimeoutAnnotation, &connect},
		{nginxProxyReadTimeoutAnnotation, &read},
		{nginxProxySendTimeoutAnnotation, &send},
	} {
		value := strings.TrimSpace(ingress.Annotations[mapping.annotation])
		if value == "" {
			continue
		}

		duration, err := parseNginxTime(value)
		if err != nil {
			notify(
				notifications.ErrorNotification,
				fmt.Sprintf("Invalid %s annotation %q: %v, skipping timeout",
					mapping.annotation,
					value,
					err,
				),
				&ingress,
			)
			continue
		}

		*mapping.target = &duration
	}

	if connect == nil && read == nil && send == nil {
		return nil
	}

	return &emitterir.ProxyTimeouts{
		Connect: connect,
		Read:    read,
		Send:    send,
	}
}
