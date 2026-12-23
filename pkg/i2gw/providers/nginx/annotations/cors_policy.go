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
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	providerir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/provider_intermediate"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/nginx/crds"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/nginx/policies"
)

// CORSPolicyFeature converts k8s.nginx.org/v1 Policy resources with spec.cors,
// attached through the nginx.org/policies annotation, into HTTPRoute CORS filters.
// It returns a closure because FeatureParser has no access to storage.
//
// Each rule only receives the policies of its own source Ingress, even when
// several Ingresses share a host. The filter is written straight into the
// rule rather than through CorsPolicyByRuleIdx, so it is unaffected by rule
// indices shifting when GRPCServicesFeature removes HTTP rules. Register this
// feature before GRPCServicesFeature.
func CORSPolicyFeature(store map[types.NamespacedName]*crds.Policy) i2gw.FeatureParser {
	return func(notify notifications.NotifyFunc, _ []networkingv1.Ingress, _ map[types.NamespacedName]map[string]int32, ir *providerir.ProviderIR) field.ErrorList {
		for key, route := range ir.HTTPRoutes {
			for i := range route.HTTPRoute.Spec.Rules {
				if i >= len(route.RuleBackendSources) {
					continue
				}
				ing := ingressForRule(notify, route.RuleBackendSources[i], nginxPoliciesAnnotation)
				if ing == nil {
					continue
				}
				value := ing.Annotations[nginxPoliciesAnnotation]
				if value == "" {
					continue
				}

				refs := policies.ParsePolicyRefs(splitAndTrimCommaList(value), ing.Namespace)
				// Rules is a slice, so mutating the element updates the stored route.
				policies.ApplyCORS(notify, ing, refs, store, &route.HTTPRoute.Spec.Rules[i])
			}
			ir.HTTPRoutes[key] = route
		}
		return nil
	}
}
