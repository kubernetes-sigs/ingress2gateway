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

package nginx

import (
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	providerir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/provider_intermediate"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/common"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/nginx/annotations"
)

type resourcesToIRConverter struct {
	featureParsers                []i2gw.FeatureParser
	implementationSpecificOptions i2gw.ProviderImplementationSpecificOptions
	notify                        notifications.NotifyFunc
	ingressClass                  string
}

func newResourcesToIRConverter(notify notifications.NotifyFunc, conf *i2gw.ProviderConf) *resourcesToIRConverter {
	ingressClass := annotations.NginxIngressClass
	if conf != nil && conf.ProviderSpecificFlags != nil {
		if ps := conf.ProviderSpecificFlags[Name]; ps != nil && ps[NginxIngressClassFlag] != "" {
			ingressClass = ps[NginxIngressClassFlag]
		}
	}

	return &resourcesToIRConverter{
		featureParsers: []i2gw.FeatureParser{
			annotations.ListenPortsFeature,
			annotations.RewriteTargetFeature,
			annotations.HeaderManipulationFeature,
			annotations.PathRegexFeature,
			annotations.SSLRedirectFeature,
			annotations.HSTSFeature,
			annotations.WebSocketServicesFeature,
			annotations.SSLServicesFeature,
			annotations.GRPCServicesFeature,
			annotations.BodySizeFeature,
		},
		implementationSpecificOptions: i2gw.ProviderImplementationSpecificOptions{},
		notify:                        notify,
		ingressClass:                  ingressClass,
	}
}

func (c *resourcesToIRConverter) convert(st *storage) (providerir.ProviderIR, map[types.NamespacedName]*routeExtensions, field.ErrorList) {
	if st == nil {
		st = newResourceStorage()
	}

	ingressList := []networkingv1.Ingress{}
	for _, k := range sortedKeys(st.Ingresses) {
		if ing := st.Ingresses[k]; ing != nil {
			ingressList = append(ingressList, *ing)
		}
	}

	ir, errorList := common.ToIR(ingressList, []networkingv1.Ingress{}, st.ServicePorts, c.implementationSpecificOptions)
	if len(errorList) > 0 {
		return providerir.ProviderIR{}, nil, errorList
	}

	// Policy-based features need storage, which FeatureParser doesn't receive,
	// so run them here. This must stay before the parsers below: GRPCServicesFeature
	// removes HTTP rules and SSLRedirectFeature prepends one, both of which shift
	// the indices into RuleBackendSources that CORSPolicyFeature relies on.
	errorList = append(errorList, annotations.CORSPolicyFeature(st.Policies)(c.notify, ingressList, st.ServicePorts, &ir)...)

	for _, parseFeatureFunc := range c.featureParsers {
		errs := parseFeatureFunc(c.notify, ingressList, st.ServicePorts, &ir)
		errorList = append(errorList, errs...)
	}

	extByRoute := make(map[types.NamespacedName]*routeExtensions)
	warnedPolicies := make(map[types.NamespacedName]bool)

	applyIngressPolicyAnnotations(c.notify, st, &ir, extByRoute, warnedPolicies)
	convertVirtualServers(c.notify, st, c.ingressClass, &ir, extByRoute, warnedPolicies)
	convertTransportServers(c.notify, st, c.ingressClass, &ir)
	warnSharedFrontendMTLS(c.notify, &ir)

	return ir, extByRoute, errorList
}
