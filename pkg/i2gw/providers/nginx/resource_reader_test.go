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
	"strings"
	"testing"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/nginx/crds"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
)

const ingressesWithMixedClasses = `
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: ingress-nginx-class
spec:
  ingressClassName: nginx
  rules:
  - http:
      paths:
      - path: /
        pathType: Prefix
        backend:
          service:
            name: test
            port:
              number: 80
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: ingress-custom-class
spec:
  ingressClassName: nginx-ic
  rules:
  - http:
      paths:
      - path: /
        pathType: Prefix
        backend:
          service:
            name: test
            port:
              number: 80
`

func TestResourceReader_FiltersByIngressClass_FromFile(t *testing.T) {
	tests := []struct {
		name        string
		flags       map[string]map[string]string
		wantIngress string
	}{
		{
			name:        "defaults to nginx when flag is not set",
			flags:       nil,
			wantIngress: "ingress-nginx-class",
		},
		{
			name: "defaults to nginx when flag is empty",
			flags: map[string]map[string]string{
				Name: {NginxIngressClassFlag: ""},
			},
			wantIngress: "ingress-nginx-class",
		},
		{
			name: "honors ingress-class flag",
			flags: map[string]map[string]string{
				Name: {NginxIngressClassFlag: "nginx-ic"},
			},
			wantIngress: "ingress-custom-class",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rr := newResourceReader(&i2gw.ProviderConf{ProviderSpecificFlags: tt.flags})

			storage, err := rr.readResourcesFromFile(strings.NewReader(ingressesWithMixedClasses))
			require.NoError(t, err)

			require.Len(t, storage.Ingresses, 1, "expected exactly one ingress to be selected")
			for key := range storage.Ingresses {
				assert.Equal(t, tt.wantIngress, key.Name)
			}
		})
	}
}

const mixedResourcesWithoutPolicies = `
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: ing
  namespace: default
spec:
  ingressClassName: nginx
  rules:
  - http:
      paths:
      - path: /
        pathType: Prefix
        backend:
          service:
            name: svc
            port:
              number: 80
---
apiVersion: v1
kind: Service
metadata:
  name: svc
  namespace: default
spec:
  ports:
  - name: http
    port: 80
`

func TestResourceReader_ReadsPolicies_FromFile(t *testing.T) {
	t.Parallel()

	const nginxPolicy = `
apiVersion: k8s.nginx.org/v1
kind: Policy
metadata:
  name: cors-policy
  namespace: default
spec:
  cors:
    allowOrigin: ["https://example.com"]
    allowMethods: ["GET"]
    allowCredentials: true
    maxAge: 600
`
	const foreignPolicy = `
apiVersion: other.example.com/v1
kind: Policy
metadata:
  name: foreign
  namespace: default
spec:
  cors:
    allowOrigin: ["*"]
`

	tests := []struct {
		name         string
		input        string
		namespace    string
		wantPolicies []types.NamespacedName
		wantCORS     *crds.CORS // expected spec.cors of cors-policy, if present
		wantServices int
	}{
		{
			name:         "mixed file stores only the NGINX Policy",
			input:        mixedResourcesWithoutPolicies + "---" + nginxPolicy + "---" + foreignPolicy,
			wantPolicies: []types.NamespacedName{{Namespace: "default", Name: "cors-policy"}},
			wantCORS: &crds.CORS{
				AllowOrigin:      []string{"https://example.com"},
				AllowMethods:     []string{"GET"},
				AllowCredentials: ptr.To(true),
				MaxAge:           ptr.To(int32(600)),
			},
			wantServices: 1,
		},
		{
			name:         "other project's Policy kind is ignored",
			input:        foreignPolicy,
			wantPolicies: nil,
		},
		{
			name:         "namespace flag excludes policies from other namespaces",
			input:        nginxPolicy,
			namespace:    "other",
			wantPolicies: nil,
		},
		{
			name:         "no policies",
			input:        mixedResourcesWithoutPolicies,
			wantPolicies: nil,
			wantServices: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rr := newResourceReader(&i2gw.ProviderConf{Namespace: tt.namespace})
			s, err := rr.readResourcesFromFile(strings.NewReader(tt.input))
			require.NoError(t, err)

			assert.Len(t, s.Policies, len(tt.wantPolicies))
			for _, key := range tt.wantPolicies {
				require.Contains(t, s.Policies, key)
			}
			if tt.wantCORS != nil {
				got := s.Policies[tt.wantPolicies[0]]
				require.NotNil(t, got.Spec.CORS)
				assert.Equal(t, tt.wantCORS, got.Spec.CORS)
			}
			assert.Len(t, s.ServicePorts, tt.wantServices,
				"input must be buffered so services are read after ingresses")
		})
	}
}
