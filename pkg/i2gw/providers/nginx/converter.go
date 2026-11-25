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
}

func newResourcesToIRConverter(notify notifications.NotifyFunc) *resourcesToIRConverter {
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
	}
}

func (c *resourcesToIRConverter) convert(storage *storage) (providerir.ProviderIR, field.ErrorList) {
	ingressList := []networkingv1.Ingress{}
	for _, ingress := range storage.Ingresses {
		if ingress != nil {
			ingressList = append(ingressList, *ingress)
		}
	}

	for i := range storage.VirtualServers {
		ingress, err := virtualServerToIngress(c.notify, &storage.VirtualServers[i])
		if err != nil {
			return providerir.ProviderIR{}, field.ErrorList{field.InternalError(field.NewPath("spec"), err)}
		}
		if ingress != nil {
			ingressList = append(ingressList, *ingress)
		}
	}

	ir, errorList := common.ToIR(ingressList, []networkingv1.Ingress{}, storage.ServicePorts, c.implementationSpecificOptions)
	if len(errorList) > 0 {
		return providerir.ProviderIR{}, errorList
	}

	// Policy-based features need storage, which FeatureParser doesn't receive,
	// so run them here. This must stay before the parsers below: GRPCServicesFeature
	// removes HTTP rules and SSLRedirectFeature prepends one, both of which shift
	// the indices into RuleBackendSources that CORSPolicyFeature relies on.
	errorList = append(errorList, annotations.CORSPolicyFeature(storage.Policies)(c.notify, ingressList, storage.ServicePorts, &ir)...)

	for _, parseFeatureFunc := range c.featureParsers {
		errs := parseFeatureFunc(c.notify, ingressList, storage.ServicePorts, &ir)
		errorList = append(errorList, errs...)
	}

	return ir, errorList
}
