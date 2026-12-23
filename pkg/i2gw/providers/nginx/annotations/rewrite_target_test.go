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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	providerir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/provider_intermediate"
)

type recordedNotification struct {
	msgType notifications.MessageType
	msg     string
}

func newRewriteTargetIngress(name string, annotations map[string]string) *networkingv1.Ingress {
	return &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   "default",
			Annotations: annotations,
		},
	}
}

// buildRewriteTargetIR builds a route with one rule per entry in ruleSources.
func buildRewriteTargetIR(ruleSources ...*networkingv1.Ingress) (providerir.ProviderIR, types.NamespacedName) {
	key := types.NamespacedName{Namespace: "default", Name: "route"}
	rules := make([]gatewayv1.HTTPRouteRule, len(ruleSources))
	sources := make([][]providerir.BackendSource, len(ruleSources))
	for i, ing := range ruleSources {
		sources[i] = []providerir.BackendSource{{Ingress: ing}}
	}
	return providerir.ProviderIR{
		HTTPRoutes: map[types.NamespacedName]providerir.HTTPRouteContext{
			key: {
				HTTPRoute:          gatewayv1.HTTPRoute{Spec: gatewayv1.HTTPRouteSpec{Rules: rules}},
				RuleBackendSources: sources,
			},
		},
	}, key
}

func TestRewriteTargetFeature(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		annotations map[string]string
		wantRewrite bool
		wantTarget  string
		wantCapture bool
		wantNotify  notifications.MessageType // empty means no notification expected
	}{
		{
			name:        "simple rewrite",
			annotations: map[string]string{nginxRewriteTargetAnnotation: "/cafe/coffee"},
			wantRewrite: true,
			wantTarget:  "/cafe/coffee",
		},
		{
			name:        "annotation value is trimmed",
			annotations: map[string]string{nginxRewriteTargetAnnotation: "  /cafe  "},
			wantRewrite: true,
			wantTarget:  "/cafe",
		},
		{
			name: "regex path without capture references",
			annotations: map[string]string{
				nginxRewriteTargetAnnotation: "/cafe",
				nginxPathRegexAnnotation:     "case_sensitive",
			},
			wantRewrite: true,
			wantTarget:  "/cafe",
		},
		{
			name: "regex path with capture references",
			annotations: map[string]string{
				nginxRewriteTargetAnnotation: "/cafe/$1/$2",
				nginxPathRegexAnnotation:     "case_sensitive",
			},
			wantRewrite: true,
			wantTarget:  "/cafe/$1/$2",
			wantCapture: true,
		},
		{
			name: "exact path-regex with capture references is skipped",
			annotations: map[string]string{
				nginxRewriteTargetAnnotation: "/cafe/$1",
				nginxPathRegexAnnotation:     "exact",
			},
			wantNotify: notifications.WarningNotification,
		},
		{
			name: "capture references without path-regex is skipped",
			annotations: map[string]string{
				nginxRewriteTargetAnnotation: "/cafe/$1",
			},
			wantNotify: notifications.WarningNotification,
		},
		{
			name: "rewrites takes precedence",
			annotations: map[string]string{
				nginxRewriteTargetAnnotation: "/cafe",
				nginxRewritesAnnotation:      "serviceName=coffee rewrite=/c",
			},
			wantNotify: notifications.WarningNotification,
		},
		{
			name:        "invalid target is skipped",
			annotations: map[string]string{nginxRewriteTargetAnnotation: "noslash"},
			wantNotify:  notifications.ErrorNotification,
		},
		{
			name:        "empty annotation is a no-op",
			annotations: map[string]string{nginxRewriteTargetAnnotation: ""},
		},
		{
			name:        "whitespace-only annotation is a no-op",
			annotations: map[string]string{nginxRewriteTargetAnnotation: "   "},
		},
		{
			name:        "no annotation is a no-op",
			annotations: map[string]string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ing := newRewriteTargetIngress("example", tt.annotations)
			ir, key := buildRewriteTargetIR(ing)

			var got []recordedNotification
			notify := func(mt notifications.MessageType, msg string, _ ...client.Object) {
				got = append(got, recordedNotification{mt, msg})
			}

			if errs := RewriteTargetFeature(notify, nil, nil, &ir); len(errs) != 0 {
				t.Fatalf("unexpected errors: %v", errs)
			}

			rewrite := ir.HTTPRoutes[key].ProviderSpecificIR.PathRewriteByRuleIdx[0]
			if (rewrite != nil) != tt.wantRewrite {
				t.Fatalf("rewrite present = %v, want %v", rewrite != nil, tt.wantRewrite)
			}
			if rewrite != nil {
				if rewrite.ReplaceFullPath != tt.wantTarget {
					t.Errorf("ReplaceFullPath = %q, want %q", rewrite.ReplaceFullPath, tt.wantTarget)
				}
				if rewrite.RegexCaptureGroupReferences != tt.wantCapture {
					t.Errorf("RegexCaptureGroupReferences = %v, want %v", rewrite.RegexCaptureGroupReferences, tt.wantCapture)
				}
			}

			if tt.wantNotify == "" {
				if len(got) != 0 {
					t.Errorf("unexpected notifications: %v", got)
				}
				return
			}
			if len(got) != 1 || got[0].msgType != tt.wantNotify {
				t.Errorf("notifications = %v, want one of type %s", got, tt.wantNotify)
			}
		})
	}
}

func TestRewriteTargetFeature_PerRuleSource(t *testing.T) {
	t.Parallel()

	annotated := newRewriteTargetIngress("annotated", map[string]string{nginxRewriteTargetAnnotation: "/new"})
	plain := newRewriteTargetIngress("plain", nil)

	// Rules 0 and 2 come from the annotated Ingress, rule 1 from another Ingress merged into the same HTTPRoute.
	ir, key := buildRewriteTargetIR(annotated, plain, annotated)

	var got []recordedNotification
	notify := func(mt notifications.MessageType, msg string, _ ...client.Object) {
		got = append(got, recordedNotification{mt, msg})
	}
	RewriteTargetFeature(notify, nil, nil, &ir)

	byRule := ir.HTTPRoutes[key].ProviderSpecificIR.PathRewriteByRuleIdx
	if byRule[0] == nil || byRule[2] == nil {
		t.Errorf("expected rewrites for rules 0 and 2, got %v", byRule)
	}
	if byRule[1] != nil {
		t.Errorf("expected no rewrite for rule 1, got %v", byRule[1])
	}
	if len(got) != 0 {
		t.Errorf("unexpected notifications: %v", got)
	}
}

func TestRewriteTargetFeature_NotifiesOncePerIngress(t *testing.T) {
	t.Parallel()

	bad := newRewriteTargetIngress("bad", map[string]string{nginxRewriteTargetAnnotation: "http://evil"})
	ir, key := buildRewriteTargetIR(bad, bad, bad)

	var got []recordedNotification
	notify := func(mt notifications.MessageType, msg string, _ ...client.Object) {
		got = append(got, recordedNotification{mt, msg})
	}
	RewriteTargetFeature(notify, nil, nil, &ir)

	if len(got) != 1 || got[0].msgType != notifications.ErrorNotification {
		t.Errorf("notifications = %v, want exactly one error", got)
	}
	if n := len(ir.HTTPRoutes[key].ProviderSpecificIR.PathRewriteByRuleIdx); n != 0 {
		t.Errorf("expected no rewrites, got %d", n)
	}
}

func TestValidateRewriteTarget(t *testing.T) {
	t.Parallel()

	tests := []struct {
		target  string
		wantErr bool
	}{
		{"/", false},
		{"/cafe/coffee", false},
		{"/cafe/$1/$2", false},
		{"/a-b_c.d", false},
		{"noslash", true},
		{"", true},
		{"http://example.com/a", true},
		{"https://example.com/a", true},
		{"//a", true},
		{"/a//b", true},
		{"/a/../b", true},
		{"/a/..", true},
		{`/a\..\b`, true},
		{"/a;b", true},
		{"/a{b", true},
		{"/a}b", true},
		{"/a[b", true},
		{"/a|b", true},
		{"/a<b", true},
		{"/a,b", true},
		{"/a^b", true},
		{"/a`b", true},
		{"/a~b", true},
		{"/a b", true},
		{"/a\tb", true},
		{"/a\nb", true},
	}

	for _, tt := range tests {
		t.Run(tt.target, func(t *testing.T) {
			t.Parallel()
			err := validateRewriteTarget(tt.target)
			if (err != nil) != tt.wantErr {
				t.Errorf("validateRewriteTarget(%q) error = %v, wantErr %v", tt.target, err, tt.wantErr)
			}
		})
	}
}
