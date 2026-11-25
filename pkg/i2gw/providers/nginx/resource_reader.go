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
	"bytes"
	"context"
	"fmt"
	"io"

	apiv1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/common"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/nginx/annotations"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/nginx/crds"
)

type resourceReader struct {
	conf           *i2gw.ProviderConf
	ingressClasses sets.Set[string]
}

// newResourceReader returns a resourceReader instance.
func newResourceReader(conf *i2gw.ProviderConf) *resourceReader {
	ingressClass := annotations.NginxIngressClass
	if conf != nil && conf.ProviderSpecificFlags != nil {
		if ps := conf.ProviderSpecificFlags[Name]; ps != nil && ps[NginxIngressClassFlag] != "" {
			ingressClass = ps[NginxIngressClassFlag]
		}
	}

	return &resourceReader{
		conf:           conf,
		ingressClasses: sets.New(ingressClass),
	}
}

func (r *resourceReader) matchesIngressClass(resourceClass string) bool {
	if resourceClass == "" {
		return r.ingressClasses.Has(annotations.NginxIngressClass)
	}
	return r.ingressClasses.Has(resourceClass)
}

func (r *resourceReader) defaultNamespace(ns string) string {
	if ns != "" {
		return ns
	}
	if r.conf != nil && r.conf.Namespace != "" {
		return r.conf.Namespace
	}
	return apiv1.NamespaceDefault
}

// readResourcesFromCluster reads nginx resources from the Kubernetes cluster.
func (r *resourceReader) readResourcesFromCluster(ctx context.Context) (*storage, error) {
	res := newResourceStorage()

	ingresses, err := common.ReadIngressesFromCluster(ctx, r.conf.Client, r.ingressClasses)
	if err != nil {
		return nil, err
	}
	res.Ingresses = ingresses

	services, err := common.ReadServicesFromCluster(ctx, r.conf.Client)
	if err != nil {
		return nil, err
	}
	res.Services = services
	res.ServicePorts = common.GroupServicePortsByPortName(services)

	if err := r.readCRDsFromCluster(ctx, res); err != nil {
		return nil, err
	}

	return res, nil
}

// readResourcesFromFile reads nginx resources from a YAML file.
func (r *resourceReader) readResourcesFromFile(reader io.Reader) (*storage, error) {
	res := newResourceStorage()

	// Buffer upfront so Ingresses, Services, and NIC CRDs each read the full input stream.
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("failed to read input manifests: %w", err)
	}

	var ns string
	if r.conf != nil {
		ns = r.conf.Namespace
	}

	ingresses, err := common.ReadIngressesFromFile(bytes.NewReader(data), ns, r.ingressClasses)
	if err != nil {
		return nil, err
	}
	res.Ingresses = ingresses

	services, err := common.ReadServicesFromFile(bytes.NewReader(data), ns)
	if err != nil {
		return nil, err
	}
	res.Services = services
	res.ServicePorts = common.GroupServicePortsByPortName(services)

	objs, err := common.ExtractObjectsFromReader(bytes.NewReader(data), ns)
	if err != nil {
		return nil, fmt.Errorf("failed to extract NIC custom resources: %w", err)
	}
	if err := r.populateCRDsFromUnstructured(objs, res); err != nil {
		return nil, err
	}

	return res, nil
}

func (r *resourceReader) listUnstructuredCRD(ctx context.Context, gvk schema.GroupVersionKind) ([]*unstructured.Unstructured, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))

	if err := r.conf.Client.List(ctx, list); err != nil {
		// Clusters running NIC with enableCustomResources=false will not have k8s.nginx.org CRDs installed.
		if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to list %s: %w", gvk.String(), err)
	}

	objs := make([]*unstructured.Unstructured, 0, len(list.Items))
	for i := range list.Items {
		objs = append(objs, &list.Items[i])
	}
	return objs, nil
}

func (r *resourceReader) readCRDsFromCluster(ctx context.Context, res *storage) error {
	gvks := []schema.GroupVersionKind{
		crds.GlobalConfigurationGVK,
		crds.PolicyGVK,
		crds.VirtualServerRouteGVK,
		crds.VirtualServerGVK,
		crds.TransportServerGVK,
	}

	for _, gvk := range gvks {
		objs, err := r.listUnstructuredCRD(ctx, gvk)
		if err != nil {
			return err
		}
		if err := r.populateCRDsFromUnstructured(objs, res); err != nil {
			return err
		}
	}

	return nil
}

func (r *resourceReader) populateCRDsFromUnstructured(objs []*unstructured.Unstructured, res *storage) error {
	for _, obj := range objs {
		if obj == nil {
			continue
		}
		gvk := obj.GroupVersionKind()
		if gvk.Group != crds.Group || gvk.Version != crds.Version {
			continue
		}

		switch gvk.Kind {
		case crds.VirtualServerKind:
			var vs crds.VirtualServer
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.UnstructuredContent(), &vs); err != nil {
				return fmt.Errorf("failed to parse VirtualServer %s/%s: %w", obj.GetNamespace(), obj.GetName(), err)
			}
			if !r.matchesIngressClass(vs.Spec.IngressClass) {
				continue
			}
			vs.Namespace = r.defaultNamespace(vs.Namespace)
			res.VirtualServers[types.NamespacedName{Namespace: vs.Namespace, Name: vs.Name}] = &vs

		case crds.VirtualServerRouteKind:
			var vsr crds.VirtualServerRoute
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.UnstructuredContent(), &vsr); err != nil {
				return fmt.Errorf("failed to parse VirtualServerRoute %s/%s: %w", obj.GetNamespace(), obj.GetName(), err)
			}
			if !r.matchesIngressClass(vsr.Spec.IngressClass) {
				continue
			}
			vsr.Namespace = r.defaultNamespace(vsr.Namespace)
			res.VirtualServerRoutes[types.NamespacedName{Namespace: vsr.Namespace, Name: vsr.Name}] = &vsr

		case crds.TransportServerKind:
			var ts crds.TransportServer
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.UnstructuredContent(), &ts); err != nil {
				return fmt.Errorf("failed to parse TransportServer %s/%s: %w", obj.GetNamespace(), obj.GetName(), err)
			}
			if !r.matchesIngressClass(ts.Spec.IngressClass) {
				continue
			}
			ts.Namespace = r.defaultNamespace(ts.Namespace)
			res.TransportServers[types.NamespacedName{Namespace: ts.Namespace, Name: ts.Name}] = &ts

		case crds.GlobalConfigurationKind:
			var gc crds.GlobalConfiguration
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.UnstructuredContent(), &gc); err != nil {
				return fmt.Errorf("failed to parse GlobalConfiguration %s/%s: %w", obj.GetNamespace(), obj.GetName(), err)
			}
			gc.Namespace = r.defaultNamespace(gc.Namespace)
			res.GlobalConfigurations[types.NamespacedName{Namespace: gc.Namespace, Name: gc.Name}] = &gc

		case crds.PolicyKind:
			var pol crds.Policy
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.UnstructuredContent(), &pol); err != nil {
				return fmt.Errorf("failed to parse Policy %s/%s: %w", obj.GetNamespace(), obj.GetName(), err)
			}
			if !r.matchesIngressClass(pol.Spec.IngressClass) {
				continue
			}
			pol.Namespace = r.defaultNamespace(pol.Namespace)
			res.Policies[types.NamespacedName{Namespace: pol.Namespace, Name: pol.Name}] = &pol
		}
	}

	return nil
}
