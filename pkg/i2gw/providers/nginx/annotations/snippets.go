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

	emitterir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/emitter_intermediate"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	providerir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/provider_intermediate"
)

// snippetKind describes one kind of snippet annotation and where its results are stored on each route type.
type snippetKind struct {
	annotation string
	httpTarget func(*providerir.ProviderSpecificHTTPRouteIR) *map[int]*emitterir.Snippets
	grpcTarget func(*providerir.ProviderSpecificGRPCRouteIR) *map[int]*emitterir.Snippets
}

var (
	locationSnippets = snippetKind{
		annotation: nginxLocationSnippetsAnnotation,
		httpTarget: func(ir *providerir.ProviderSpecificHTTPRouteIR) *map[int]*emitterir.Snippets {
			return &ir.LocationSnippetsByRuleIdx
		},
		grpcTarget: func(ir *providerir.ProviderSpecificGRPCRouteIR) *map[int]*emitterir.Snippets {
			return &ir.LocationSnippetsByRuleIdx
		},
	}
	serverSnippets = snippetKind{
		annotation: nginxServerSnippetsAnnotation,
		httpTarget: func(ir *providerir.ProviderSpecificHTTPRouteIR) *map[int]*emitterir.Snippets {
			return &ir.ServerSnippetsByRuleIdx
		},
		grpcTarget: func(ir *providerir.ProviderSpecificGRPCRouteIR) *map[int]*emitterir.Snippets {
			return &ir.ServerSnippetsByRuleIdx
		},
	}
)

// LocationSnippetsFeature processes nginx.org/location-snippets annotations and converts to IR
func LocationSnippetsFeature(
	notify notifications.NotifyFunc,
	_ []networkingv1.Ingress,
	_ map[types.NamespacedName]map[string]int32,
	pIR *providerir.ProviderIR,
) field.ErrorList {
	return snippetsFeature(notify, pIR, locationSnippets)
}

// ServerSnippetsFeature processes nginx.org/server-snippets annotations and converts to IR
func ServerSnippetsFeature(
	notify notifications.NotifyFunc,
	_ []networkingv1.Ingress,
	_ map[types.NamespacedName]map[string]int32,
	pIR *providerir.ProviderIR,
) field.ErrorList {
	return snippetsFeature(notify, pIR, serverSnippets)
}

// snippetsFeature populates the per-rule snippets of every HTTPRoute and GRPCRoute in the IR for the given kind.
func snippetsFeature(notify notifications.NotifyFunc, pIR *providerir.ProviderIR, kind snippetKind) field.ErrorList {
	// Snippets are parsed once per Ingress so that notifications are not repeated for every rule.
	cache := map[types.NamespacedName]*emitterir.Snippets{}
	snippetsFor := func(ing *networkingv1.Ingress) *emitterir.Snippets {
		nsname := types.NamespacedName{Namespace: ing.Namespace, Name: ing.Name}
		if s, ok := cache[nsname]; ok {
			return s
		}
		s := processSnippets(notify, ing, kind.annotation)
		cache[nsname] = s
		return s
	}

	for key, route := range pIR.HTTPRoutes {
		target := kind.httpTarget(&route.ProviderSpecificIR)
		for ruleIdx := range route.HTTPRoute.Spec.Rules {
			if ruleIdx >= len(route.RuleBackendSources) {
				continue
			}

			ingress := ingressForRule(notify, route.RuleBackendSources[ruleIdx], kind.annotation)
			if ingress == nil {
				continue
			}

			snippets := snippetsFor(ingress)
			if snippets == nil {
				continue
			}

			if *target == nil {
				*target = make(map[int]*emitterir.Snippets)
			}
			(*target)[ruleIdx] = snippets
		}
		pIR.HTTPRoutes[key] = route
	}

	for key, route := range pIR.GRPCRoutes {
		target := kind.grpcTarget(&route.ProviderSpecificIR)
		for ruleIdx := range route.GRPCRoute.Spec.Rules {
			if ruleIdx >= len(route.RuleBackendSources) {
				continue
			}

			ingress := ingressForRule(notify, route.RuleBackendSources[ruleIdx], kind.annotation)
			if ingress == nil {
				continue
			}

			snippets := snippetsFor(ingress)
			if snippets == nil {
				continue
			}

			if *target == nil {
				*target = make(map[int]*emitterir.Snippets)
			}
			(*target)[ruleIdx] = snippets
		}
		pIR.GRPCRoutes[key] = route
	}

	return nil
}

// processSnippets parses the snippets held in the given annotation on an Ingress and returns the provider-neutral
// representation, or nil if the annotation is not present or empty. Snippet contents are not validated.
func processSnippets(
	notify notifications.NotifyFunc,
	ingress *networkingv1.Ingress,
	annotation string,
) *emitterir.Snippets {
	value := strings.TrimSpace(ingress.Annotations[annotation])
	if value == "" {
		return nil
	}

	notify(
		notifications.WarningNotification,
		fmt.Sprintf(
			"%s annotation is not validated by NGINX Gateway Fabric and may produce invalid configuration",
			annotation,
		),
		ingress,
	)

	annotationPath := field.NewPath(
		ingress.Namespace,
		ingress.Name,
		"metadata",
		"annotations",
		fmt.Sprintf("%q", annotation),
	)

	return &emitterir.Snippets{
		Source: types.NamespacedName{Namespace: ingress.Namespace, Name: ingress.Name},
		Value:  value,
		Metadata: emitterir.NewExtensionFeatureMetadata(
			fmt.Sprintf("%s/%s", ingress.Namespace, ingress.Name),
			[]*field.Path{annotationPath},
			"snippet not converted, Gateway API has no equivalent",
		),
	}
}
