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

package policies

import "strings"

// PolicyRef identifies a policy by Name and Namespace
type PolicyRef struct {
	Namespace string
	Name      string
}

// ParsePolicyRefs parses entries of the form "name" or "namespace/name".
// Whitespace is trimmed, empty entries are dropped and a missing namespace
// defaults to ownerNS. Coma-separated entries are the caller's concern, so the
// Ingress annotation and VirtualServer policies[] can share.
func ParsePolicyRefs(values []string, ownerNS string) []PolicyRef {
	var refs []PolicyRef
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		ns, name, found := strings.Cut(v, "/")
		if !found {
			ns, name = ownerNS, v
		}
		ns, name = strings.TrimSpace(ns), strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if ns == "" {
			ns = ownerNS
		}
		refs = append(refs, PolicyRef{Namespace: ns, Name: name})
	}
	return refs
}
