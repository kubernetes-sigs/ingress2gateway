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

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/common"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/nginx/annotations"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/nginx/crds"
)

type resourceReader struct {
	conf           *i2gw.ProviderConf
	ingressClasses sets.Set[string]
}

// newResourceReader returns a resourceReader instance
func newResourceReader(conf *i2gw.ProviderConf) *resourceReader {
	ingressClass := annotations.NginxIngressClass
	if ps := conf.ProviderSpecificFlags[Name]; ps != nil && ps[NginxIngressClassFlag] != "" {
		ingressClass = ps[NginxIngressClassFlag]
	}

	return &resourceReader{
		conf:           conf,
		ingressClasses: sets.New(ingressClass),
	}
}

// readResourcesFromCluster reads nginx resources from the Kubernetes cluster
func (r *resourceReader) readResourcesFromCluster(ctx context.Context) (*storage, error) {
	storage := newResourceStorage()

	ingresses, err := common.ReadIngressesFromCluster(ctx, r.conf.Client, r.ingressClasses)
	if err != nil {
		return nil, err
	}
	storage.Ingresses = ingresses

	storage.VirtualServers, err = readVirtualServersFromCluster(ctx, r.conf.Client, r.ingressClasses)
	if err != nil {
		return nil, err
	}

	services, err := common.ReadServicesFromCluster(ctx, r.conf.Client)
	if err != nil {
		return nil, err
	}
	storage.ServicePorts = common.GroupServicePortsByPortName(services)

	policies, err := readCRDFromCluster[crds.Policy](ctx, r.conf.Client, crds.PolicyGVK)
	if err != nil {
		return nil, err
	}
	storage.Policies = policies

	return storage, nil
}

// readResourcesFromFile reads nginx resources from a YAML file
func (r *resourceReader) readResourcesFromFile(reader io.Reader) (*storage, error) {
	storage := newResourceStorage()

	// common helpers each consume a resource, so buffer the input once
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("failed to read input %w", err)
	}

	ingresses, err := common.ReadIngressesFromFile(bytes.NewReader(data), r.conf.Namespace, r.ingressClasses)
	if err != nil {
		return nil, err
	}
	storage.Ingresses = ingresses

	storage.VirtualServers, err = readVirtualServersFromFile(bytes.NewReader(data), r.conf.Namespace, r.ingressClasses)
	if err != nil {
		return nil, err
	}

	services, err := common.ReadServicesFromFile(bytes.NewReader(data), r.conf.Namespace)
	if err != nil {
		return nil, err
	}
	storage.ServicePorts = common.GroupServicePortsByPortName(services)

	objs, err := common.ExtractObjectsFromReader(bytes.NewReader(data), r.conf.Namespace)
	if err != nil {
		return nil, fmt.Errorf("failed to extract objects %w", err)
	}
	storage.Policies, err = readCRDFromObjects[crds.Policy](objs, crds.PolicyGVK)
	if err != nil {
		return nil, err
	}

	return storage, nil
}

// readCRDFromCluster lists all objects of gvk and decodes them into T.
// A missing CRD (for example enableCustomResources=false) yields an empty map.
func readCRDFromCluster[T any](ctx context.Context, c client.Client, gvk schema.GroupVersionKind) (map[types.NamespacedName]*T, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
	if err := c.List(ctx, list); err != nil {
		if meta.IsNoMatchError(err) {
			return map[types.NamespacedName]*T{}, nil
		}
		return nil, fmt.Errorf("failed to list %s: %w", gvk.Kind, err)
	}
	return decodeCRDs[T](list.Items, gvk)
}

// readCRDFromObjects decodes the objects matching gvk exactly into T.
func readCRDFromObjects[T any](objs []*unstructured.Unstructured, gvk schema.GroupVersionKind) (map[types.NamespacedName]*T, error) {
	items := make([]unstructured.Unstructured, 0, len(objs))
	for _, o := range objs {
		items = append(items, *o)
	}
	return decodeCRDs[T](items, gvk)
}

func decodeCRDs[T any](items []unstructured.Unstructured, gvk schema.GroupVersionKind) (map[types.NamespacedName]*T, error) {
	result := map[types.NamespacedName]*T{}
	for i := range items {
		u := &items[i]
		if u.GroupVersionKind() != gvk {
			continue
		}
		obj := new(T)
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.UnstructuredContent(), obj); err != nil {
			return nil, fmt.Errorf("failed to decode %s %s/%s: %w", gvk.Kind, u.GetNamespace(), u.GetName(), err)
		}
		result[types.NamespacedName{Namespace: u.GetNamespace(), Name: u.GetName()}] = obj
	}
	return result, nil
}
