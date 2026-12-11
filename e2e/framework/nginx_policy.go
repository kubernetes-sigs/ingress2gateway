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

package framework

import "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

// CORSPolicyConfig describes spec.cors of a k8s.nginx.org/v1 Policy.
type CORSPolicyConfig struct {
	AllowOrigin      []string
	AllowMethods     []string
	AllowHeaders     []string
	ExposeHeaders    []string
	AllowCredentials bool
	MaxAge           int64 // 0 means omitted
}

// CORSPolicy builds a k8s.nginx.org/v1 Policy with a spec.cors section.
func CORSPolicy(name string, c CORSPolicyConfig) unstructured.Unstructured {
	cors := map[string]interface{}{"allowOrigin": toAnySlice(c.AllowOrigin)}
	if len(c.AllowMethods) > 0 {
		cors["allowMethods"] = toAnySlice(c.AllowMethods)
	}
	if len(c.AllowHeaders) > 0 {
		cors["allowHeaders"] = toAnySlice(c.AllowHeaders)
	}
	if len(c.ExposeHeaders) > 0 {
		cors["exposeHeaders"] = toAnySlice(c.ExposeHeaders)
	}
	if c.AllowCredentials {
		cors["allowCredentials"] = true
	}
	if c.MaxAge > 0 {
		cors["maxAge"] = c.MaxAge
	}
	return unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "k8s.nginx.org/v1",
		"kind":       "Policy",
		"metadata":   map[string]interface{}{"name": name},
		"spec":       map[string]interface{}{"cors": cors},
	}}
}

// The unstructured helpers require []interface{} rather than []string.
func toAnySlice(in []string) []interface{} {
	out := make([]interface{}, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}
