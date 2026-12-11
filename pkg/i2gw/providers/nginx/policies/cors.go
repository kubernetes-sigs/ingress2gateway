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
	"fmt"
	"regexp"
	"strings"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/nginx/crds"
	"k8s.io/apimachinery/pkg/types"

	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

const (
	// defaultMaxAge is used when the Policy omits maxAge. Gateway API's own
	// default (5s) would otherwise apply, which differs from NGINX's.
	defaultMaxAge int32 = 86400

	maxOrigins = 64
	maxMethods = 9
	maxHeaders = 64
)

// Mirrors the CORSOrigin validation pattern in gateway-api.
var originPattern = regexp.MustCompile(`^(\*|http(s)?://((\*\.)?([a-zA-Z0-9\-]+\.)*[a-zA-Z0-9\-]+|\*)(:[0-9]{1,5})?)$`)

var validMethods = map[string]bool{
	"GET": true, "HEAD": true, "POST": true, "PUT": true, "DELETE": true,
	"CONNECT": true, "OPTIONS": true, "TRACE": true, "PATCH": true, "*": true,
}

// ApplyCORS resolves refs against store and appends a CORS filter to rule.
// owner is the Ingress (or VirtualServer) and is only used for notifications.
func ApplyCORS(notify notifications.NotifyFunc, owner client.Object, refs []PolicyRef, store map[types.NamespacedName]*crds.Policy, rule *gatewayv1.HTTPRouteRule) {
	var cors *crds.CORS
	var chosen PolicyRef

	for _, ref := range refs {
		p, ok := store[types.NamespacedName{Namespace: ref.Namespace, Name: ref.Name}]
		if !ok {
			notify(notifications.WarningNotification, fmt.Sprintf(
				"Policy %s/%s not found. May be missing or hidden by Namespace filtering (-n)",
				ref.Namespace, ref.Name), owner)
			continue
		}
		if p.Spec.CORS == nil {
			continue
		}
		if cors != nil {
			notify(notifications.WarningNotification, fmt.Sprintf(
				"Multiple CORS policies referenced. Using %s/%s and ignoring %s/%s",
				chosen.Namespace, chosen.Name, ref.Namespace, ref.Name), owner)
			continue
		}
		cors, chosen = p.Spec.CORS, ref
	}
	if cors == nil {
		return
	}

	for _, f := range rule.Filters {
		if f.Type == gatewayv1.HTTPRouteFilterCORS {
			notify(notifications.WarningNotification, fmt.Sprintf(
				"Rule already has a CORS Filter. Ignoring CORS policy %s/%s",
				chosen.Namespace, chosen.Name), owner)
			return
		}
	}

	filter, warnings := BuildCORSFilter(cors)
	for _, w := range warnings {
		notify(notifications.WarningNotification,
			fmt.Sprintf("CORS Policy %s/%s: %s", chosen.Namespace, chosen.Name, w), owner)
	}
	if filter == nil {
		return
	}
	rule.Filters = append(rule.Filters, gatewayv1.HTTPRouteFilter{
		Type: gatewayv1.HTTPRouteFilterCORS,
		CORS: filter,
	})
}

func BuildCORSFilter(c *crds.CORS) (*gatewayv1.HTTPCORSFilter, []string) {
	var warnings []string

	origins, w := buildOrigins(c.AllowOrigin)
	warnings = append(warnings, w...)
	if len(origins) == 0 {
		return nil, append(warnings, "no valid allowOrigins value, skipping policy")
	}

	credentials := c.AllowCredentials != nil && *c.AllowCredentials
	for _, o := range origins {
		if o == "*" && credentials {
			// NGINX Ingress Controller also rejects this combination
			return nil, append(warnings, "allowOrigin \"*\" with allowCredentials: true is not allowed, skipping policy")
		}
	}

	filter := &gatewayv1.HTTPCORSFilter{
		AllowOrigins:     origins,
		AllowCredentials: c.AllowCredentials,
		MaxAge:           defaultMaxAge,
	}

	methods, w := buildMethods(c.AllowMethods)
	filter.AllowMethods = methods
	warnings = append(warnings, w...)

	filter.AllowHeaders, w = buildHeaders("allowHeaders", c.AllowHeaders)
	warnings = append(warnings, w...)
	filter.ExposeHeaders, w = buildHeaders("exposeHeaders", c.ExposeHeaders)
	warnings = append(warnings, w...)

	if c.MaxAge != nil {
		if *c.MaxAge >= 1 {
			filter.MaxAge = *c.MaxAge
		} else {
			warnings = append(warnings, fmt.Sprintf("maxAge %d is below the minimum (1). using %d", *c.MaxAge, defaultMaxAge))
		}
	}

	return filter, warnings
}

func buildOrigins(in []string) ([]gatewayv1.CORSOrigin, []string) {
	var out []gatewayv1.CORSOrigin
	var warnings []string
	for _, o := range in {
		o = strings.TrimSpace(o)
		if !originPattern.MatchString(o) {
			warnings = append(warnings, fmt.Sprintf("dropping origin %q, not supported by Gateway API", o))
			continue
		}
		out = append(out, gatewayv1.CORSOrigin(o))
	}

	// Gateway API forbids "*" alongside other origins. "*" already covers them
	for _, o := range out {
		if o == "*" && len(out) > 1 {
			warnings = append(warnings, "allowOrigins contains \"*\" alongside other origins. Using \"*\" only")
			return []gatewayv1.CORSOrigin{"*"}, warnings
		}
	}
	out, warnings = truncate(out, maxOrigins, "allowOrigin", warnings)
	return out, warnings
}

func buildMethods(in []string) ([]gatewayv1.HTTPMethodWithWildcard, []string) {
	var out []gatewayv1.HTTPMethodWithWildcard
	var warnings []string

	for _, m := range in {
		u := strings.ToUpper(strings.TrimSpace(m))
		if !validMethods[u] {
			warnings = append(warnings, fmt.Sprintf("dropping method %q, not supported by Gateway API", m))
			continue
		}
		out = append(out, gatewayv1.HTTPMethodWithWildcard(u))
	}
	for _, m := range out {
		if m == "*" && len(out) > 1 {
			warnings = append(warnings, "allowMethods contains \"*\" alongside other methods. Using \"*\" only")
			return []gatewayv1.HTTPMethodWithWildcard{"*"}, warnings
		}
	}
	out, warnings = truncate(out, maxMethods, "allowMethods", warnings)
	return out, warnings
}

func buildHeaders(field string, in []string) ([]gatewayv1.HTTPHeaderName, []string) {
	var out []gatewayv1.HTTPHeaderName
	var warnings []string
	for _, h := range in {
		if h = strings.TrimSpace(h); h != "" {
			out = append(out, gatewayv1.HTTPHeaderName(h))
		}
	}
	if field == "allowHeaders" {
		for _, h := range out {
			if h == "*" && len(out) > 1 {
				warnings = append(warnings, `allowHeaders contains "*" alongside other headers; using "*" only`)
				return []gatewayv1.HTTPHeaderName{"*"}, warnings
			}
		}
	}
	out, warnings = truncate(out, maxHeaders, field, warnings)
	return out, warnings
}

func truncate[T any](in []T, limit int, field string, warnings []string) ([]T, []string) {
	if len(in) > limit {
		warnings = append(warnings, fmt.Sprintf("%s has %d entries; truncating to Gateway API's limit of %d", field, len(in), limit))
		return in[:limit], warnings
	}
	return in, warnings
}
