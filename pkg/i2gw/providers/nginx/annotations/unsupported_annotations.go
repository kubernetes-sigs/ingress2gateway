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

package annotations

import (
	"fmt"
	"sort"
	"strings"

	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	providerir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/provider_intermediate"
)

// UnsupportedAnnotationsFeature warns about nginx.org/* annotations that have no conversion.
// It never returns errors, so the conversion output is unaffected.
func UnsupportedAnnotationsFeature(notify notifications.NotifyFunc, ingresses []networkingv1.Ingress, _ map[types.NamespacedName]map[string]int32, _ *providerir.ProviderIR) field.ErrorList {
	for i := range ingresses {
		ingress := &ingresses[i]

		// Sorted so the notifications are deterministic.
		keys := make([]string, 0, len(ingress.Annotations))
		for key := range ingress.Annotations {
			keys = append(keys, key)
		}
		sort.Strings(keys)

		for _, key := range keys {
			if !strings.HasPrefix(key, nginxOrgPrefix) {
				continue
			}
			if _, ok := supportedAnnotations[key]; ok {
				continue
			}
			notify(notifications.WarningNotification,
				fmt.Sprintf("%s: annotation is not supported by ingress2gateway and will be ignored", key),
				ingress)
		}
	}

	return nil
}
