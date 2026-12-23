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
	"reflect"
	"testing"

	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
)

type unsupportedNotification struct {
	level   notifications.MessageType
	message string
	object  string
}

func TestUnsupportedAnnotationsFeature(t *testing.T) {
	ing := func(name string, annotations map[string]string) networkingv1.Ingress {
		return networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", Annotations: annotations}}
	}
	warn := func(key, ingress string) unsupportedNotification {
		return unsupportedNotification{
			level:   notifications.WarningNotification,
			message: key + ": annotation is not supported by ingress2gateway and will be ignored",
			object:  ingress,
		}
	}

	tests := []struct {
		name      string
		ingresses []networkingv1.Ingress
		want      []unsupportedNotification
	}{
		{
			name:      "only supported annotations",
			ingresses: []networkingv1.Ingress{ing("a", map[string]string{nginxRewritesAnnotation: "svc=/", nginxHSTSAnnotation: "true"})},
		},
		{
			name:      "single unsupported annotation",
			ingresses: []networkingv1.Ingress{ing("a", map[string]string{"nginx.org/foo": "bar"})},
			want:      []unsupportedNotification{warn("nginx.org/foo", "a")},
		},
		{
			name:      "empty value still warns",
			ingresses: []networkingv1.Ingress{ing("a", map[string]string{"nginx.org/foo": ""})},
			want:      []unsupportedNotification{warn("nginx.org/foo", "a")},
		},
		{
			name: "mixed supported and unsupported, sorted",
			ingresses: []networkingv1.Ingress{ing("a", map[string]string{
				"nginx.org/zzz":         "1",
				nginxRewritesAnnotation: "svc=/",
				"nginx.org/aaa":         "1",
			})},
			want: []unsupportedNotification{warn("nginx.org/aaa", "a"), warn("nginx.org/zzz", "a")},
		},
		{
			name: "non nginx.org annotations ignored",
			ingresses: []networkingv1.Ingress{ing("a", map[string]string{
				"kubernetes.io/ingress.class":   "nginx",
				"nginx.ingress.kubernetes.io/x": "y",
				legacySSLRedirectAnnotation:     "true",
			})},
		},
		{
			name: "multiple ingresses attributed correctly",
			ingresses: []networkingv1.Ingress{
				ing("a", map[string]string{"nginx.org/one": "1"}),
				ing("b", nil),
				ing("c", map[string]string{"nginx.org/two": "2"}),
			},
			want: []unsupportedNotification{warn("nginx.org/one", "a"), warn("nginx.org/two", "c")},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got []unsupportedNotification
			notify := func(level notifications.MessageType, message string, callingObject ...client.Object) {
				got = append(got, unsupportedNotification{level, message, callingObject[0].GetName()})
			}

			errs := UnsupportedAnnotationsFeature(notify, tc.ingresses, nil, nil)
			if len(errs) != 0 {
				t.Fatalf("expected no errors, got %v", errs)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("notifications mismatch\n got: %v\nwant: %v", got, tc.want)
			}
		})
	}
}

// Every annotation consumed by a feature parser must be registered, otherwise users get a false warning.
func TestSupportedAnnotationsRegistered(t *testing.T) {
	required := []string{
		nginxRewritesAnnotation,
		nginxRewriteTargetAnnotation,
		nginxRedirectToHTTPSAnnotation,
		nginxProxyHideHeadersAnnotation,
		nginxProxySetHeadersAnnotation,
		nginxListenPortsAnnotation,
		nginxListenPortsSSLAnnotation,
		nginxSSLServicesAnnotation,
		nginxGRPCServicesAnnotation,
		nginxWebSocketServicesAnnotation,
		nginxPathRegexAnnotation,
		nginxHSTSAnnotation,
		nginxHSTSIncludeSubdomainsAnnotation,
		nginxHSTSMaxAgeAnnotation,
		nginxClientMaxBodySizeAnnotation,
		nginxLocationSnippetsAnnotation,
		nginxServerSnippetsAnnotation,
		nginxPoliciesAnnotation,
	}
	for _, key := range required {
		if _, ok := supportedAnnotations[key]; !ok {
			t.Errorf("%s is missing from supportedAnnotations", key)
		}
	}
}
