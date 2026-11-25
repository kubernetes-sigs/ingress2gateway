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
	"context"
	"io"

	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw"
	emitterir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/emitter_intermediate"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	providerir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/provider_intermediate"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/nginx/annotations"
)

const Name = "nginx"

// NginxIngressClassFlag is the provider-specific flag used to select the ingress class.
const NginxIngressClassFlag = "ingress-class"

func init() {
	i2gw.ProviderConstructorByName[Name] = NewProvider
	i2gw.RegisterProviderSpecificFlag(Name, i2gw.ProviderSpecificFlag{
		Name:         NginxIngressClassFlag,
		Description:  "The name of the ingress class to select. Defaults to 'nginx'",
		DefaultValue: annotations.NginxIngressClass,
	})
}

type Provider struct {
	*storage
	*resourceReader
	*resourcesToIRConverter
	notify notifications.NotifyFunc
}

// NewProvider constructs and returns the nginx implementation of i2gw.Provider.
func NewProvider(conf *i2gw.ProviderConf) i2gw.Provider {
	var notify notifications.NotifyFunc = notifications.NoopNotify
	if conf != nil && conf.Report != nil {
		notify = conf.Report.Notifier(Name)
	}

	return &Provider{
		storage:                newResourceStorage(),
		resourceReader:         newResourceReader(conf),
		resourcesToIRConverter: newResourcesToIRConverter(notify, conf),
		notify:                 notify,
	}
}

// ReadResourcesFromCluster reads resources from the Kubernetes cluster.
func (p *Provider) ReadResourcesFromCluster(ctx context.Context) error {
	st, err := p.readResourcesFromCluster(ctx)
	if err != nil {
		return err
	}
	p.storage = st
	return nil
}

// ReadResourcesFromFile reads resources from a YAML file.
func (p *Provider) ReadResourcesFromFile(_ context.Context, reader io.Reader) error {
	st, err := p.readResourcesFromFile(reader)
	if err != nil {
		return err
	}
	p.storage = st
	return nil
}

// ToIR converts the provider resources to intermediate representation.
func (p *Provider) ToIR() (emitterir.EmitterIR, field.ErrorList) {
	pIR, extByRoute, errs := p.resourcesToIRConverter.convert(p.storage)
	eIR := providerir.ToEmitterIR(pIR)

	for routeKey, ext := range extByRoute {
		eRoute, ok := eIR.HTTPRoutes[routeKey]
		if !ok || ext == nil {
			continue
		}
		if len(ext.corsByRuleIdx) > 0 {
			eRoute.CorsPolicyByRuleIdx = ext.corsByRuleIdx
		}
		if len(ext.ipRangeByRuleIdx) > 0 {
			eRoute.IPRangeControlByRuleIdx = ext.ipRangeByRuleIdx
		}
		eIR.HTTPRoutes[routeKey] = eRoute
	}

	return eIR, errs
}
