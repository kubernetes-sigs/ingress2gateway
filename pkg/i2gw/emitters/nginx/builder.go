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
	"fmt"
	"strings"
	"time"

	ngfv1alpha1 "github.com/nginx/nginx-gateway-fabric/v2/apis/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

type BuilderMap struct {
	ClientSettingsPolicy map[types.NamespacedName]*ngfv1alpha1.ClientSettingsPolicy
	ProxySettingsPolicy  map[types.NamespacedName]*ngfv1alpha1.ProxySettingsPolicy
}

func NewBuilderMap() *BuilderMap {
	return &BuilderMap{
		ClientSettingsPolicy: make(map[types.NamespacedName]*ngfv1alpha1.ClientSettingsPolicy),
		ProxySettingsPolicy:  make(map[types.NamespacedName]*ngfv1alpha1.ProxySettingsPolicy),
	}
}

// convert K8s quantity back to NGINX size for spec
func toNginxSize(value string) string {
	switch {
	case strings.HasSuffix(value, "Ki"):
		return strings.TrimSuffix(value, "Ki") + "k"
	case strings.HasSuffix(value, "Mi"):
		return strings.TrimSuffix(value, "Mi") + "m"
	case strings.HasSuffix(value, "Gi"):
		return strings.TrimSuffix(value, "Gi") + "g"
	default:
		return value
	}
}

// EmitClientSettings creates an NGINX Gateway Fabric ClientSettingsPolicy targeting the specified HTTPRoute
func EmitClientSettings(name, namespace string, routeName string, maxSize string) *ngfv1alpha1.ClientSettingsPolicy {
	maxSize = toNginxSize(maxSize)
	maxSizeQuantity := ngfv1alpha1.Size(maxSize)

	return &ngfv1alpha1.ClientSettingsPolicy{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "gateway.nginx.org/v1alpha1",
			Kind:       "ClientSettingsPolicy",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
		},
		Spec: ngfv1alpha1.ClientSettingsPolicySpec{
			TargetRef: gatewayv1.LocalPolicyTargetReference{
				Group: "gateway.networking.k8s.io",
				Kind:  "HTTPRoute",
				Name:  gatewayv1.ObjectName(routeName),
			},
			Body: &ngfv1alpha1.ClientBody{
				MaxSize: &maxSizeQuantity,
			},
		},
	}
}

// toNginxDuration converts a Gateway API Duration (a Go time.Duration string
// such as "1m30s" or "500ms") into an NGINX Gateway Fabric Duration.
//
// NGF Durations must match ^[0-9]{1,4}(ms|s|m|h)?$, i.e. a single integer with
// a single unit and at most four digits. The coarsest unit that represents the
// duration exactly and fits within four digits is selected. Returns an error if
// the value cannot be represented.
func toNginxDuration(d *gatewayv1.Duration) (ngfv1alpha1.Duration, error) {
	if d == nil {
		return "", fmt.Errorf("nil duration")
	}

	parsed, err := time.ParseDuration(string(*d))
	if err != nil {
		return "", fmt.Errorf("invalid duration %q: %w", string(*d), err)
	}
	if parsed < 0 {
		return "", fmt.Errorf("negative duration %q", string(*d))
	}

	if parsed == 0 {
		return ngfv1alpha1.Duration("0s"), nil
	}

	for _, unit := range []struct {
		suffix   string
		duration time.Duration
	}{
		{"h", time.Hour},
		{"m", time.Minute},
		{"s", time.Second},
		{"ms", time.Millisecond},
	} {
		if parsed%unit.duration != 0 {
			continue
		}
		value := int64(parsed / unit.duration)
		if value > 9999 {
			continue
		}
		return ngfv1alpha1.Duration(fmt.Sprintf("%d%s", value, unit.suffix)), nil
	}

	return "", fmt.Errorf("duration %q cannot be represented as an NGINX duration", string(*d))
}

// EmitProxySettings creates an NGINX Gateway Fabric ProxySettingsPolicy targeting
// the specified HTTPRoute with the given upstream proxy timeouts.
func EmitProxySettings(
	name, namespace, routeName string,
	connect, read, send *ngfv1alpha1.Duration,
) *ngfv1alpha1.ProxySettingsPolicy {
	return &ngfv1alpha1.ProxySettingsPolicy{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "gateway.nginx.org/v1alpha1",
			Kind:       "ProxySettingsPolicy",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
		},
		Spec: ngfv1alpha1.ProxySettingsPolicySpec{
			TargetRefs: []gatewayv1.LocalPolicyTargetReference{
				{
					Group: "gateway.networking.k8s.io",
					Kind:  "HTTPRoute",
					Name:  gatewayv1.ObjectName(routeName),
				},
			},
			Timeout: &ngfv1alpha1.ProxyTimeout{
				Connect: connect,
				Read:    read,
				Send:    send,
			},
		},
	}
}
