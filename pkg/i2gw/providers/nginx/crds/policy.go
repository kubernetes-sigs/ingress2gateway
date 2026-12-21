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

// Package crds holds minimal mirrors of the F5 NGINX Ingress Controller CRDs.
// Only the fields needed for conversion are declared, to avoid importing
// github.com/nginx/kubernetes-ingress.

package crds

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// PolicyGVK identifies k8s.nginx.org/v1 Policy. Readers must match the full GVK.
var PolicyGVK = schema.GroupVersionKind{Group: "k8s.nginx.org", Version: "v1", Kind: "Policy"}

// Policy mirrors the k8s.nginx.org/v1 Policy resource.
type Policy struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              PolicySpec `json:"spec"`
}

// PolicySpec mirrors Policy.spec. Add further policy types here.
type PolicySpec struct {
	CORS *CORS `json:"cors,omitempty"`
}

// CORS mirrors Policy.spec.cors.
type CORS struct {
	AllowOrigin      []string `json:"allowOrigin"`
	AllowMethods     []string `json:"allowMethods,omitempty"`
	AllowHeaders     []string `json:"allowHeaders,omitempty"`
	AllowCredentials *bool    `json:"allowCredentials,omitempty"`
	ExposeHeaders    []string `json:"exposeHeaders,omitempty"`
	MaxAge           *int32   `json:"maxAge,omitempty"`
}
