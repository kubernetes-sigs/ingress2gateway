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
	"testing"

	networkingv1 "k8s.io/api/networking/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	providerir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/provider_intermediate"
)

func TestIngressForRule(t *testing.T) {
	t.Parallel()
	newIngress := func(name, value string) *networkingv1.Ingress {
		ing := &networkingv1.Ingress{}
		ing.Namespace = "default"
		ing.Name = name
		if value != "" {
			ing.Annotations = map[string]string{nginxClientMaxBodySizeAnnotation: value}
		}
		return ing
	}
	withValue := newIngress("with-value", "10m")
	withoutValue := newIngress("without-value", "")
	sameValue := newIngress("same-value", "10m")
	otherValue := newIngress("other-value", "20m")

	tests := []struct {
		name         string
		sources      []providerir.BackendSource
		want         *networkingv1.Ingress
		wantWarnings int
	}{
		{
			name:    "finds ingress source",
			sources: []providerir.BackendSource{{Ingress: withValue}},
			want:    withValue,
		},
		{
			name:    "nil ingress source",
			sources: []providerir.BackendSource{{Ingress: nil}},
			want:    nil,
		},
		{
			name:    "empty sources",
			sources: nil,
			want:    nil,
		},
		{
			name:    "ingress without annotation",
			sources: []providerir.BackendSource{{Ingress: withoutValue}},
			want:    nil,
		},
		{
			name: "annotation set on a later ingress",
			sources: []providerir.BackendSource{
				{Ingress: nil},
				{Ingress: withoutValue},
				{Ingress: withValue},
			},
			want: withValue,
		},
		{
			name: "same value on multiple ingresses",
			sources: []providerir.BackendSource{
				{Ingress: withValue},
				{Ingress: sameValue},
			},
			want: withValue,
		},
		{
			name: "same ingress repeated",
			sources: []providerir.BackendSource{
				{Ingress: withValue},
				{Ingress: withValue},
			},
			want: withValue,
		},
		{
			name: "conflicting values warn and use first",
			sources: []providerir.BackendSource{
				{Ingress: withValue},
				{Ingress: otherValue},
			},
			want:         withValue,
			wantWarnings: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			warnings := 0
			notify := func(mType notifications.MessageType, _ string, _ ...client.Object) {
				if mType == notifications.WarningNotification {
					warnings++
				}
			}
			got := ingressForRule(notify, tt.sources, nginxClientMaxBodySizeAnnotation)
			if got != tt.want {
				t.Errorf("got %v, want %v", got, tt.want)
			}
			if warnings != tt.wantWarnings {
				t.Errorf("got %d warnings, want %d", warnings, tt.wantWarnings)
			}
		})
	}
}
