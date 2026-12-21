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

import (
	"testing"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/nginx/crds"
	"github.com/stretchr/testify/assert"
	"k8s.io/utils/ptr"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

func TestParsePolicyRefs(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		values  []string
		ownerNS string
		want    []PolicyRef
	}{
		{"bare name defaults to owner namespace", []string{"cors"}, "app", []PolicyRef{{"app", "cors"}}},
		{"ns/name", []string{"other/cors"}, "app", []PolicyRef{{"other", "cors"}}},
		{"whitespace trimmed", []string{"  cors ", " a / b "}, "app", []PolicyRef{{"app", "cors"}, {"a", "b"}}},
		{"empty entries dropped", []string{"", "  ", "ns/"}, "app", nil},
		{"nil input", nil, "app", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, ParsePolicyRefs(tt.values, tt.ownerNS))
		})
	}
}

func TestBuildCORSFilter(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		in           *crds.CORS
		want         *gatewayv1.HTTPCORSFilter
		wantWarnings int
	}{
		{
			name: "full mapping",
			in: &crds.CORS{
				AllowOrigin: []string{"https://example.com"}, AllowMethods: []string{"get", "Post"},
				AllowHeaders: []string{"Content-Type"}, ExposeHeaders: []string{"X-Foo"},
				AllowCredentials: ptr.To(true), MaxAge: ptr.To(int32(600)),
			},
			want: &gatewayv1.HTTPCORSFilter{
				AllowOrigins:     []gatewayv1.CORSOrigin{"https://example.com"},
				AllowMethods:     []gatewayv1.HTTPMethodWithWildcard{"GET", "POST"},
				AllowHeaders:     []gatewayv1.HTTPHeaderName{"Content-Type"},
				ExposeHeaders:    []gatewayv1.HTTPHeaderName{"X-Foo"},
				AllowCredentials: ptr.To(true), MaxAge: 600,
			},
		},
		{
			name: "maxAge defaults to 86400",
			in:   &crds.CORS{AllowOrigin: []string{"*"}},
			want: &gatewayv1.HTTPCORSFilter{AllowOrigins: []gatewayv1.CORSOrigin{"*"}, MaxAge: 86400},
		},
		{
			name: "wildcard subdomain origin kept",
			in:   &crds.CORS{AllowOrigin: []string{"https://*.example.com"}},
			want: &gatewayv1.HTTPCORSFilter{AllowOrigins: []gatewayv1.CORSOrigin{"https://*.example.com"}, MaxAge: 86400},
		},
		{
			name:         "star origin with credentials skipped",
			in:           &crds.CORS{AllowOrigin: []string{"*"}, AllowCredentials: ptr.To(true)},
			want:         nil,
			wantWarnings: 1,
		},
		{
			name:         "invalid origin dropped",
			in:           &crds.CORS{AllowOrigin: []string{"not-a-url", "https://ok.com"}},
			want:         &gatewayv1.HTTPCORSFilter{AllowOrigins: []gatewayv1.CORSOrigin{"https://ok.com"}, MaxAge: 86400},
			wantWarnings: 1,
		},
		{
			name:         "all origins invalid skips policy",
			in:           &crds.CORS{AllowOrigin: []string{"bad"}},
			want:         nil,
			wantWarnings: 2,
		},
		{
			name: "invalid method dropped",
			in:   &crds.CORS{AllowOrigin: []string{"*"}, AllowMethods: []string{"GET", "BREW"}},
			want: &gatewayv1.HTTPCORSFilter{
				AllowOrigins: []gatewayv1.CORSOrigin{"*"},
				AllowMethods: []gatewayv1.HTTPMethodWithWildcard{"GET"}, MaxAge: 86400},
			wantWarnings: 1,
		},
		{
			name:         "star mixed with other origins collapses to star",
			in:           &crds.CORS{AllowOrigin: []string{"*", "https://a.com"}},
			want:         &gatewayv1.HTTPCORSFilter{AllowOrigins: []gatewayv1.CORSOrigin{"*"}, MaxAge: 86400},
			wantWarnings: 1,
		},
		{
			name:         "maxAge below minimum falls back to default",
			in:           &crds.CORS{AllowOrigin: []string{"*"}, MaxAge: ptr.To(int32(0))},
			want:         &gatewayv1.HTTPCORSFilter{AllowOrigins: []gatewayv1.CORSOrigin{"*"}, MaxAge: 86400},
			wantWarnings: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, warnings := BuildCORSFilter(tt.in)
			assert.Equal(t, tt.want, got)
			assert.Len(t, warnings, tt.wantWarnings)
		})
	}
}
