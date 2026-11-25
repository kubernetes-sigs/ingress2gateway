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
	"regexp"
	"strconv"
	"strings"

	ngfv1alpha1 "github.com/nginx/nginx-gateway-fabric/v2/apis/v1alpha1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

// ngfSizePattern matches NGINX Gateway Fabric's Size CRD validation pattern.
var ngfSizePattern = regexp.MustCompile(`^\d{1,4}(k|m|g)?$`)

type BuilderMap struct {
	ClientSettingsPolicy map[types.NamespacedName]*ngfv1alpha1.ClientSettingsPolicy
	AccessPolicy         map[types.NamespacedName]*ngfv1alpha1.AccessPolicy
}

func NewBuilderMap() *BuilderMap {
	return &BuilderMap{
		ClientSettingsPolicy: make(map[types.NamespacedName]*ngfv1alpha1.ClientSettingsPolicy),
		AccessPolicy:         make(map[types.NamespacedName]*ngfv1alpha1.AccessPolicy),
	}
}

// toNginxSize converts a K8s resource.Quantity into an NGF Size string (^\d{1,4}(k|m|g)?$).
func toNginxSize(q *resource.Quantity) (string, bool) {
	if q == nil {
		return "", false
	}

	raw := q.String()
	converted := raw
	switch {
	case strings.HasSuffix(raw, "Ki"):
		converted = strings.TrimSuffix(raw, "Ki") + "k"
	case strings.HasSuffix(raw, "Mi"):
		converted = strings.TrimSuffix(raw, "Mi") + "m"
	case strings.HasSuffix(raw, "Gi"):
		converted = strings.TrimSuffix(raw, "Gi") + "g"
	}

	// If q used DecimalSI and K8s formatted bytes with a decimal SI suffix (e.g. 1000 -> "1k" or 1000000 -> "1M"),
	// check exact byte value when Format == DecimalSI and raw didn't originate from an explicit decimal/milli unit.
	if q.Format == resource.DecimalSI && (strings.HasSuffix(raw, "M") || strings.HasSuffix(raw, "G") || strings.HasSuffix(raw, "T")) {
		if val, ok := q.AsInt64(); ok && val >= 0 {
			return bytesToNginxSize(val)
		}
	}

	if ngfSizePattern.MatchString(converted) {
		return converted, true
	}

	if val, ok := q.AsInt64(); ok && val >= 0 {
		return bytesToNginxSize(val)
	}

	return "", false
}

func bytesToNginxSize(val int64) (string, bool) {
	if val == 0 {
		return "0", true
	}
	const (
		ki = int64(1) << 10
		mi = int64(1) << 20
		gi = int64(1) << 30
	)
	switch {
	case val%gi == 0 && val/gi <= 9999:
		return strconv.FormatInt(val/gi, 10) + "g", true
	case val%mi == 0 && val/mi <= 9999:
		return strconv.FormatInt(val/mi, 10) + "m", true
	case val%ki == 0 && val/ki <= 9999:
		return strconv.FormatInt(val/ki, 10) + "k", true
	case val <= 9999:
		return strconv.FormatInt(val, 10), true
	default:
		return "", false
	}
}

// EmitClientSettings creates an NGINX Gateway Fabric ClientSettingsPolicy targeting the specified HTTPRoute.
func EmitClientSettings(name, namespace, routeName, maxSize, bufferSize string) *ngfv1alpha1.ClientSettingsPolicy {
	body := &ngfv1alpha1.ClientBody{}
	if maxSize != "" {
		ms := ngfv1alpha1.Size(maxSize)
		body.MaxSize = &ms
	}
	if bufferSize != "" {
		bs := ngfv1alpha1.Size(bufferSize)
		body.BufferSize = &bs
	}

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
			Body: body,
		},
	}
}

// EmitAccessPolicy creates an NGINX Gateway Fabric AccessPolicy targeting the specified HTTPRoute.
func EmitAccessPolicy(name, namespace, routeName string, action ngfv1alpha1.AccessPolicyActionType, addresses []string) *ngfv1alpha1.AccessPolicy {
	rules := make([]ngfv1alpha1.AccessRule, 0, len(addresses))
	for i, addr := range addresses {
		rules = append(rules, ngfv1alpha1.AccessRule{
			Name: fmt.Sprintf("rule-%d", i),
			Source: &ngfv1alpha1.AccessRuleSource{
				Type: ngfv1alpha1.AccessRuleSourceTypeIP,
				IPAddress: &ngfv1alpha1.AccessRuleSourceIPAddress{
					Address: addr,
				},
			},
		})
	}

	return &ngfv1alpha1.AccessPolicy{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "gateway.nginx.org/v1alpha1",
			Kind:       "AccessPolicy",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
		},
		Spec: ngfv1alpha1.AccessPolicySpec{
			Action: action,
			Rules:  rules,
			TargetRefs: []gatewayv1.LocalPolicyTargetReference{
				{
					Group: "gateway.networking.k8s.io",
					Kind:  "HTTPRoute",
					Name:  gatewayv1.ObjectName(routeName),
				},
			},
		},
	}
}
