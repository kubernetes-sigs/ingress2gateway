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

package e2e

import (
	"net/http"
	"regexp"
	"testing"

	"github.com/kubernetes-sigs/ingress2gateway/e2e/framework"
	"github.com/kubernetes-sigs/ingress2gateway/e2e/implementation"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/nginx"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// NGINX Ingress Controller CORS Policy (nginx.org/policies): Istio + standard emitter. These
// tests need the controller with custom resources enabled, so they use the nginx-ic-crd class.

var nginxCRDProviderFlags = map[string]map[string]string{
	nginx.Name: {
		nginx.NginxIngressClassFlag: framework.NginxCRDIngressClass,
	},
}

func exactHeader(s string) *framework.MaybeNegativePattern {
	return &framework.MaybeNegativePattern{Pattern: regexp.MustCompile("^" + regexp.QuoteMeta(s) + "$")}
}

func containsHeader(s string) *framework.MaybeNegativePattern {
	return &framework.MaybeNegativePattern{Pattern: regexp.MustCompile(`(?i).*` + regexp.QuoteMeta(s) + `.*`)}
}

func nginxCORSTestCase(policy unstructured.Unstructured, verifiers ...framework.Verifier) *framework.TestCase {
	return &framework.TestCase{
		GatewayImplementation:  implementation.IstioName,
		AllowExperimentalGWAPI: true,
		Providers:              []string{nginx.Name},
		ProviderFlags:          nginxCRDProviderFlags,
		NginxCustomResources:   true,
		Resources:              []unstructured.Unstructured{policy},
		Ingresses: []*networkingv1.Ingress{
			framework.BasicIngress().
				WithName("cors").
				WithIngressClass(framework.NginxCRDIngressClass).
				WithAnnotation("nginx.org/policies", policy.GetName()).
				Build(),
		},
		Verifiers: map[string][]framework.Verifier{"cors": verifiers},
	}
}

func TestNginxCORSPolicy(t *testing.T) {
	t.Parallel()

	const (
		origin       = "https://cors.example.com"
		allowHeaders = "X-Requested-With, Content-Type"
	)

	fullPolicy := func() unstructured.Unstructured {
		return framework.CORSPolicy("cors-policy", framework.CORSPolicyConfig{
			AllowOrigin:      []string{origin},
			AllowMethods:     []string{"GET", "POST", "OPTIONS"},
			AllowHeaders:     []string{"X-Requested-With", "Content-Type"},
			ExposeHeaders:    []string{"X-Expose-1", "X-Expose-2"},
			AllowCredentials: true,
			MaxAge:           600,
		})
	}

	t.Run("preflight request", func(t *testing.T) {
		runTestCase(t, nginxCORSTestCase(fullPolicy(),
			&framework.HTTPRequestVerifier{
				Path:         "/",
				Method:       http.MethodOptions,
				AllowedCodes: []int{http.StatusOK, http.StatusNoContent},
				RequestHeaders: map[string]string{
					"Origin":                         origin,
					"Access-Control-Request-Method":  "POST",
					"Access-Control-Request-Headers": allowHeaders,
				},
				HeaderMatches: []framework.HeaderMatch{
					{Name: "Access-Control-Allow-Origin", Patterns: []*framework.MaybeNegativePattern{exactHeader(origin)}},
					{Name: "Access-Control-Allow-Methods", Patterns: []*framework.MaybeNegativePattern{
						containsHeader("GET"), containsHeader("POST"), containsHeader("OPTIONS"),
					}},
					{Name: "Access-Control-Allow-Headers", Patterns: []*framework.MaybeNegativePattern{
						containsHeader("X-Requested-With"), containsHeader("Content-Type"),
					}},
					{Name: "Access-Control-Allow-Credentials", Patterns: []*framework.MaybeNegativePattern{exactHeader("true")}},
					{Name: "Access-Control-Max-Age", Patterns: []*framework.MaybeNegativePattern{exactHeader("600")}},
				},
			},
		))
	})

	t.Run("simple request", func(t *testing.T) {
		runTestCase(t, nginxCORSTestCase(fullPolicy(),
			&framework.HTTPRequestVerifier{
				Path:           "/",
				Method:         http.MethodGet,
				RequestHeaders: map[string]string{"Origin": origin},
				HeaderMatches: []framework.HeaderMatch{
					{Name: "Access-Control-Allow-Origin", Patterns: []*framework.MaybeNegativePattern{exactHeader(origin)}},
					{Name: "Access-Control-Expose-Headers", Patterns: []*framework.MaybeNegativePattern{
						containsHeader("X-Expose-1"), containsHeader("X-Expose-2"),
					}},
				},
			},
		))
	})

	t.Run("origin not allowed", func(t *testing.T) {
		policy := framework.CORSPolicy("cors-policy", framework.CORSPolicyConfig{
			AllowOrigin:  []string{origin, "https://other.example.com"},
			AllowMethods: []string{"GET", "OPTIONS"},
		})
		runTestCase(t, nginxCORSTestCase(policy, &framework.HTTPRequestVerifier{
			Path:           "/",
			Method:         http.MethodGet,
			RequestHeaders: map[string]string{"Origin": "https://evil.example.com"},
			HeaderAbsent:   []string{"Access-Control-Allow-Origin"},
		}))
	})

	t.Run("default max age", func(t *testing.T) {
		policy := framework.CORSPolicy("cors-default", framework.CORSPolicyConfig{
			AllowOrigin:  []string{origin},
			AllowMethods: []string{"GET", "OPTIONS"},
		})
		runTestCase(t, nginxCORSTestCase(policy,
			&framework.HTTPRequestVerifier{
				Path:         "/",
				Method:       http.MethodOptions,
				AllowedCodes: []int{http.StatusOK, http.StatusNoContent},
				RequestHeaders: map[string]string{
					"Origin":                        origin,
					"Access-Control-Request-Method": "GET",
				},
				HeaderMatches: []framework.HeaderMatch{
					{Name: "Access-Control-Max-Age", Patterns: []*framework.MaybeNegativePattern{exactHeader("86400")}},
				},
			},
		))
	})
}
