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
	apiv1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/nginx/crds"
)

type storage struct {
	Ingresses            map[types.NamespacedName]*networkingv1.Ingress
	Services             map[types.NamespacedName]*apiv1.Service
	ServicePorts         map[types.NamespacedName]map[string]int32
	VirtualServers       map[types.NamespacedName]*crds.VirtualServer
	VirtualServerRoutes  map[types.NamespacedName]*crds.VirtualServerRoute
	TransportServers     map[types.NamespacedName]*crds.TransportServer
	GlobalConfigurations map[types.NamespacedName]*crds.GlobalConfiguration
	Policies             map[types.NamespacedName]*crds.Policy
}

// newResourceStorage creates a new storage instance.
func newResourceStorage() *storage {
	return &storage{
		Ingresses:            map[types.NamespacedName]*networkingv1.Ingress{},
		Services:             map[types.NamespacedName]*apiv1.Service{},
		ServicePorts:         map[types.NamespacedName]map[string]int32{},
		VirtualServers:       map[types.NamespacedName]*crds.VirtualServer{},
		VirtualServerRoutes:  map[types.NamespacedName]*crds.VirtualServerRoute{},
		TransportServers:     map[types.NamespacedName]*crds.TransportServer{},
		GlobalConfigurations: map[types.NamespacedName]*crds.GlobalConfiguration{},
		Policies:             map[types.NamespacedName]*crds.Policy{},
	}
}
