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
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
	gatewayv1beta1 "sigs.k8s.io/gateway-api/apis/v1beta1"

	emitterir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/emitter_intermediate"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	providerir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/provider_intermediate"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/nginx/crds"
)

const (
	nginxPoliciesAnnotation     = "nginx.org/policies"
	nginxPlusPoliciesAnnotation = "nginx.com/policies"
)

// routeExtensions holds EmitterIR rule-indexed fields that are not carried on ProviderSpecificHTTPRouteIR.
type routeExtensions struct {
	corsByRuleIdx    map[int]*emitterir.CORSConfig
	ipRangeByRuleIdx map[int]*emitterir.IPRangeControl
}

// resolvedPolicies aggregates the converted effects of a list of NIC Policy references.
type resolvedPolicies struct {
	cors        *emitterir.CORSConfig
	ipRange     *emitterir.IPRangeControl
	filters     []gatewayv1.HTTPRouteFilter
	ingressMTLS *crds.IngressMTLS
	ingressPol  *crds.Policy
	egressMTLS  *crds.EgressMTLS
	egressPol   *crds.Policy
}

// resolvePolicyRefs resolves policy lists ordered from outermost (VirtualServer spec) to innermost (route).
// Later levels override earlier ones per policy type. For accessControl, entries within one level add up
// (as NIC does) and a level that has accessControl replaces the outer one (as an nginx location overrides its server).
func resolvePolicyRefs(
	notify notifications.NotifyFunc,
	levels [][]crds.PolicyReference,
	defaultNS string,
	owner client.Object,
	st *storage,
	pIR *providerir.ProviderIR,
	warnedPolicies map[types.NamespacedName]bool,
) resolvedPolicies {
	var out resolvedPolicies

	for _, refs := range levels {
		outerIPRange := out.ipRange
		out.ipRange = nil

		for _, ref := range refs {
			if ref.Name == "" {
				continue
			}
			ns := ref.Namespace
			if ns == "" {
				ns = defaultNS
			}
			polKey := types.NamespacedName{Namespace: ns, Name: ref.Name}
			pol, exists := st.Policies[polKey]
			if !exists || pol == nil {
				notify(
					notifications.WarningNotification,
					fmt.Sprintf("Referenced Policy %s/%s was not found in input resources", ns, ref.Name),
					owner,
				)
				continue
			}

			applyPolicySpec(notify, pol, defaultNS, st, pIR, &out, warnedPolicies)
		}

		if out.ipRange == nil {
			out.ipRange = outerIPRange
		}
	}

	return out
}

func applyPolicySpec(
	notify notifications.NotifyFunc,
	pol *crds.Policy,
	routeNS string,
	st *storage,
	pIR *providerir.ProviderIR,
	out *resolvedPolicies,
	warnedPolicies map[types.NamespacedName]bool,
) {
	polKey := types.NamespacedName{Namespace: pol.Namespace, Name: pol.Name}
	firstVisit := !warnedPolicies[polKey]
	warnedPolicies[polKey] = true

	spec := pol.Spec

	if spec.AccessControl != nil {
		if len(spec.AccessControl.Allow) > 0 || len(spec.AccessControl.Deny) > 0 {
			if out.ipRange == nil {
				out.ipRange = &emitterir.IPRangeControl{
					Metadata: emitterir.NewExtensionFeatureMetadata(
						fmt.Sprintf("Policy/%s/%s", pol.Namespace, pol.Name),
						[]*field.Path{field.NewPath("spec", "accessControl")},
						"IP access control policy is not supported by the selected emitter",
					),
				}
			}
			// NIC adds up allow/deny entries of every accessControl policy in the same list.
			out.ipRange.AllowList = append(out.ipRange.AllowList, spec.AccessControl.Allow...)
			out.ipRange.DenyList = append(out.ipRange.DenyList, spec.AccessControl.Deny...)
		}
	}

	if spec.CORS != nil {
		out.cors = convertCORSPolicy(spec.CORS)
	}

	if spec.HSTS != nil {
		if firstVisit && spec.HSTS.BehindProxy {
			notify(
				notifications.WarningNotification,
				"Policy spec.hsts.behindProxy has no Gateway API equivalent; Strict-Transport-Security will be set unconditionally",
				pol,
			)
		}
		out.filters = replaceOrAppendHSTSFilter(out.filters, buildHSTSFilterFromPolicy(spec.HSTS))
	}

	if spec.ExternalAuth != nil {
		extFilter := convertExternalAuthPolicy(notify, pol, routeNS, st, pIR, firstVisit)
		if extFilter != nil {
			out.filters = replaceOrAppendFilterByType(out.filters, *extFilter)
		}
	}

	if spec.IngressMTLS != nil {
		out.ingressMTLS = spec.IngressMTLS
		out.ingressPol = pol
	}

	if spec.EgressMTLS != nil {
		out.egressMTLS = spec.EgressMTLS
		out.egressPol = pol
	}

	if !firstVisit {
		return
	}

	// Report NIC Policy sub-specs that have no standard Gateway API or EmitterIR field.
	unsupported := []struct {
		present bool
		name    string
	}{
		{spec.RateLimit != nil, "rateLimit"},
		{spec.ConnectionLimit != nil, "connectionLimit"},
		{spec.BasicAuth != nil, "basicAuth"},
		{spec.JWTAuth != nil, "jwt"},
		{spec.OIDC != nil, "oidc"},
		{spec.OIDCNative != nil, "oidcNative"},
		{spec.WAF != nil, "waf"},
		{spec.APIKey != nil, "apiKey"},
		{spec.Cache != nil, "cache"},
	}
	for _, u := range unsupported {
		if u.present {
			notify(
				notifications.WarningNotification,
				fmt.Sprintf("Policy spec.%s cannot be converted via standard Gateway API or EmitterIR", u.name),
				pol,
			)
		}
	}
}

func convertCORSPolicy(c *crds.CORS) *emitterir.CORSConfig {
	cfg := &emitterir.CORSConfig{}
	for _, o := range c.AllowOrigin {
		if strings.TrimSpace(o) != "" {
			cfg.AllowOrigins = append(cfg.AllowOrigins, gatewayv1.CORSOrigin(strings.TrimSpace(o)))
		}
	}
	for _, m := range c.AllowMethods {
		if strings.TrimSpace(m) != "" {
			cfg.AllowMethods = append(cfg.AllowMethods, gatewayv1.HTTPMethodWithWildcard(strings.TrimSpace(m)))
		}
	}
	for _, h := range c.AllowHeaders {
		if strings.TrimSpace(h) != "" {
			cfg.AllowHeaders = append(cfg.AllowHeaders, gatewayv1.HTTPHeaderName(strings.TrimSpace(h)))
		}
	}
	for _, h := range c.ExposeHeaders {
		if strings.TrimSpace(h) != "" {
			cfg.ExposeHeaders = append(cfg.ExposeHeaders, gatewayv1.HTTPHeaderName(strings.TrimSpace(h)))
		}
	}
	if c.AllowCredentials != nil {
		cfg.AllowCredentials = ptr.To(*c.AllowCredentials)
	}
	if c.MaxAge != nil {
		cfg.MaxAge = *c.MaxAge
	} else {
		cfg.MaxAge = 86400
	}
	return cfg
}

func buildHSTSFilterFromPolicy(h *crds.HSTS) gatewayv1.HTTPRouteFilter {
	maxAge := 31536000
	if h.MaxAge != nil {
		maxAge = *h.MaxAge
	}
	parts := []string{"max-age=" + strconv.Itoa(maxAge)}
	if h.IncludeSubDomains {
		parts = append(parts, "includeSubDomains")
	}
	if h.Preload {
		parts = append(parts, "preload")
	}
	return gatewayv1.HTTPRouteFilter{
		Type: gatewayv1.HTTPRouteFilterResponseHeaderModifier,
		ResponseHeaderModifier: &gatewayv1.HTTPHeaderFilter{
			Set: []gatewayv1.HTTPHeader{
				{
					Name:  "Strict-Transport-Security",
					Value: strings.Join(parts, "; "),
				},
			},
		},
	}
}

func replaceOrAppendHSTSFilter(filters []gatewayv1.HTTPRouteFilter, hsts gatewayv1.HTTPRouteFilter) []gatewayv1.HTTPRouteFilter {
	for i, f := range filters {
		if f.Type == gatewayv1.HTTPRouteFilterResponseHeaderModifier && f.ResponseHeaderModifier != nil {
			for j, hdr := range f.ResponseHeaderModifier.Set {
				if strings.EqualFold(string(hdr.Name), "Strict-Transport-Security") {
					filters[i].ResponseHeaderModifier.Set[j] = hsts.ResponseHeaderModifier.Set[0]
					return filters
				}
			}
		}
	}
	return append(filters, hsts)
}

func replaceOrAppendFilterByType(filters []gatewayv1.HTTPRouteFilter, f gatewayv1.HTTPRouteFilter) []gatewayv1.HTTPRouteFilter {
	for i, existing := range filters {
		if existing.Type == f.Type {
			filters[i] = f
			return filters
		}
	}
	return append(filters, f)
}

func convertExternalAuthPolicy(
	notify notifications.NotifyFunc,
	pol *crds.Policy,
	routeNS string,
	st *storage,
	pIR *providerir.ProviderIR,
	emitWarnings bool,
) *gatewayv1.HTTPRouteFilter {
	ext := pol.Spec.ExternalAuth
	if ext == nil || ext.AuthServiceName == "" {
		return nil
	}

	svcNS, svcName := splitNamespacedRef(ext.AuthServiceName, pol.Namespace)
	var portNum int32
	if len(ext.AuthServicePorts) > 0 {
		portNum = int32(ext.AuthServicePorts[0])
	} else if svc, ok := st.Services[types.NamespacedName{Namespace: svcNS, Name: svcName}]; ok && len(svc.Spec.Ports) > 0 {
		portNum = svc.Spec.Ports[0].Port
	}

	backendObj := gatewayv1.BackendObjectReference{
		Name: gatewayv1.ObjectName(svcName),
	}
	if portNum > 0 {
		backendObj.Port = ptr.To(gatewayv1.PortNumber(portNum))
	}
	if svcNS != routeNS {
		ns := gatewayv1.Namespace(svcNS)
		backendObj.Namespace = &ns
		ensureServiceReferenceGrant(pIR, routeNS, svcNS, gatewayv1.Kind("HTTPRoute"))
	}

	var httpCfg *gatewayv1.HTTPAuthConfig
	if ext.AuthURI != "" || len(ext.AuthResponseHeaders) > 0 {
		httpCfg = &gatewayv1.HTTPAuthConfig{
			Path:                   ext.AuthURI,
			AllowedResponseHeaders: append([]string(nil), ext.AuthResponseHeaders...),
		}
	}

	if emitWarnings {
		notify(
			notifications.InfoNotification,
			"Policy spec.externalAuth mapped to HTTPRoute ExternalAuth filter (requires experimental Gateway API support in NGINX Gateway Fabric)",
			pol,
		)
		if ext.AuthSigninURI != "" || ext.AuthSnippets != "" {
			notify(
				notifications.WarningNotification,
				"Policy spec.externalAuth fields authSigninURI and authSnippets have no Gateway API equivalent and were omitted",
				pol,
			)
		}
	}

	return &gatewayv1.HTTPRouteFilter{
		Type: gatewayv1.HTTPRouteFilterExternalAuth,
		ExternalAuth: &gatewayv1.HTTPExternalAuthFilter{
			ExternalAuthProtocol: gatewayv1.HTTPRouteExternalAuthHTTPProtocol,
			BackendRef:           backendObj,
			HTTPAuthConfig:       httpCfg,
		},
	}
}

func applyIngressMTLSToGateway(
	notify notifications.NotifyFunc,
	gw *gatewayv1.Gateway,
	pol *crds.Policy,
	mtls *crds.IngressMTLS,
	httpsPort *gatewayv1.PortNumber,
	warnedPolicies map[types.NamespacedName]bool,
	pIR *providerir.ProviderIR,
) {
	if mtls == nil || mtls.ClientCertSecret == "" {
		return
	}

	mode := gatewayv1.AllowValidOnly
	switch mtls.VerifyClient {
	case "optional", "optional_no_ca":
		mode = gatewayv1.AllowInsecureFallback
	case "off":
		notify(notifications.WarningNotification, "Policy spec.ingressMTLS.verifyClient=off disables mTLS and was skipped", pol)
		return
	}

	polKey := types.NamespacedName{Namespace: pol.Namespace, Name: pol.Name}
	if !warnedPolicies[types.NamespacedName{Namespace: polKey.Namespace, Name: polKey.Name + ":mtls"}] {
		warnedPolicies[types.NamespacedName{Namespace: polKey.Namespace, Name: polKey.Name + ":mtls"}] = true
		if mtls.CrlFileName != "" || mtls.VerifyDepth != nil {
			notify(
				notifications.WarningNotification,
				"Policy spec.ingressMTLS fields crlFileName and verifyDepth have no Gateway API equivalent",
				pol,
			)
		}
	}

	objRef := gatewayv1.ObjectReference{
		Group: "",
		Kind:  "Secret",
		Name:  gatewayv1.ObjectName(mtls.ClientCertSecret),
	}
	if pol.Namespace != gw.Namespace {
		ns := gatewayv1.Namespace(pol.Namespace)
		objRef.Namespace = &ns
		ensureSecretReferenceGrantFromGateway(pIR, gw.Namespace, pol.Namespace)
	}

	tlsValidation := &gatewayv1.FrontendTLSValidation{
		CACertificateRefs: []gatewayv1.ObjectReference{objRef},
		Mode:              mode,
	}

	if gw.Spec.TLS == nil {
		gw.Spec.TLS = &gatewayv1.GatewayTLSConfig{}
	}
	if gw.Spec.TLS.Frontend == nil {
		gw.Spec.TLS.Frontend = &gatewayv1.FrontendTLSConfig{}
	}

	if httpsPort != nil && *httpsPort != 443 {
		for i := range gw.Spec.TLS.Frontend.PerPort {
			if gw.Spec.TLS.Frontend.PerPort[i].Port == *httpsPort {
				gw.Spec.TLS.Frontend.PerPort[i].TLS.Validation = tlsValidation
				return
			}
		}
		gw.Spec.TLS.Frontend.PerPort = append(gw.Spec.TLS.Frontend.PerPort, gatewayv1.TLSPortConfig{
			Port: *httpsPort,
			TLS:  gatewayv1.TLSConfig{Validation: tlsValidation},
		})
		return
	}

	gw.Spec.TLS.Frontend.Default.Validation = tlsValidation
}

// warnSharedFrontendMTLS reports ports where Gateway client-certificate validation (set from an ingressMTLS Policy)
// also covers hosts that did not reference that Policy: Gateway API sets it per port, NIC set it per VirtualServer.
func warnSharedFrontendMTLS(notify notifications.NotifyFunc, pIR *providerir.ProviderIR) {
	for _, key := range sortedKeys(pIR.Gateways) {
		gw := pIR.Gateways[key].Gateway
		if gw.Spec.TLS == nil || gw.Spec.TLS.Frontend == nil {
			continue
		}
		fe := gw.Spec.TLS.Frontend

		// A PerPort entry replaces the Default for its port.
		validated := func(port gatewayv1.PortNumber) bool {
			for _, pp := range fe.PerPort {
				if pp.Port == port {
					return pp.TLS.Validation != nil
				}
			}
			return fe.Default.Validation != nil
		}

		listenersByPort := map[gatewayv1.PortNumber][]string{}
		hostsByPort := map[gatewayv1.PortNumber]map[string]bool{}
		for _, l := range gw.Spec.Listeners {
			if l.TLS == nil || (l.TLS.Mode != nil && *l.TLS.Mode != gatewayv1.TLSModeTerminate) || !validated(l.Port) {
				continue
			}
			host := "*"
			if l.Hostname != nil {
				host = string(*l.Hostname)
			}
			if hostsByPort[l.Port] == nil {
				hostsByPort[l.Port] = map[string]bool{}
			}
			hostsByPort[l.Port][host] = true
			listenersByPort[l.Port] = append(listenersByPort[l.Port], string(l.Name))
		}

		for _, port := range slices.Sorted(maps.Keys(hostsByPort)) {
			if len(hostsByPort[port]) < 2 {
				continue
			}
			notify(
				notifications.WarningNotification,
				fmt.Sprintf("Gateway %s/%s: client certificate validation from an ingressMTLS Policy applies to every TLS listener on port %d (%s), "+
					"not only the VirtualServer that referenced it; clients of the other hosts will be asked for a certificate",
					gw.Namespace, gw.Name, port, strings.Join(listenersByPort[port], ", ")),
				&gw,
			)
		}
	}
}

func applyEgressMTLS(
	notify notifications.NotifyFunc,
	gw *gatewayv1.Gateway,
	serviceNS, serviceName, fallbackHost string,
	pol *crds.Policy,
	egress *crds.EgressMTLS,
	pIR *providerir.ProviderIR,
	warnedPolicies map[types.NamespacedName]bool,
) {
	if egress == nil {
		return
	}

	if pol != nil {
		warnKey := types.NamespacedName{Namespace: pol.Namespace, Name: pol.Name + ":egress"}
		if !warnedPolicies[warnKey] {
			warnedPolicies[warnKey] = true
			if egress.Ciphers != "" || egress.Protocols != "" || egress.VerifyDepth != nil {
				notify(
					notifications.WarningNotification,
					"Policy spec.egressMTLS fields ciphers, protocols, and verifyDepth have no Gateway API equivalent",
					pol,
				)
			}
		}
	}

	if egress.TLSSecret != "" && gw != nil {
		if gw.Spec.TLS == nil {
			gw.Spec.TLS = &gatewayv1.GatewayTLSConfig{}
		}
		if gw.Spec.TLS.Backend == nil {
			gw.Spec.TLS.Backend = &gatewayv1.GatewayBackendTLS{}
		}
		secretRef := &gatewayv1.SecretObjectReference{
			Group: ptr.To(gatewayv1.Group("")),
			Kind:  ptr.To(gatewayv1.Kind("Secret")),
			Name:  gatewayv1.ObjectName(egress.TLSSecret),
		}
		if pol != nil && pol.Namespace != gw.Namespace {
			ns := gatewayv1.Namespace(pol.Namespace)
			secretRef.Namespace = &ns
			ensureSecretReferenceGrantFromGateway(pIR, gw.Namespace, pol.Namespace)
		}
		gw.Spec.TLS.Backend.ClientCertificateRef = secretRef
	}

	if serviceName == "" {
		return
	}

	hostname := egress.SSLName
	if hostname == "" {
		hostname = fallbackHost
	}
	if hostname == "" {
		hostname = serviceName
	}

	validation := gatewayv1.BackendTLSPolicyValidation{
		Hostname: gatewayv1.PreciseHostname(hostname),
	}
	if egress.TrustedCertSecret != "" {
		validation.CACertificateRefs = []gatewayv1.LocalObjectReference{
			{
				Group: "",
				Kind:  "Secret",
				Name:  gatewayv1.ObjectName(egress.TrustedCertSecret),
			},
		}
	} else {
		wellKnown := gatewayv1.WellKnownCACertificatesSystem
		validation.WellKnownCACertificates = &wellKnown
	}

	policyName := fmt.Sprintf("%s-backend-tls", serviceName)
	btls := gatewayv1.BackendTLSPolicy{
		TypeMeta: metav1.TypeMeta{
			APIVersion: gatewayv1.GroupVersion.String(),
			Kind:       "BackendTLSPolicy",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      policyName,
			Namespace: serviceNS,
		},
		Spec: gatewayv1.BackendTLSPolicySpec{
			TargetRefs: []gatewayv1.LocalPolicyTargetReferenceWithSectionName{
				{
					LocalPolicyTargetReference: gatewayv1.LocalPolicyTargetReference{
						Group: "",
						Kind:  "Service",
						Name:  gatewayv1.ObjectName(serviceName),
					},
				},
			},
			Validation: validation,
		},
	}

	if pIR.BackendTLSPolicies == nil {
		pIR.BackendTLSPolicies = make(map[types.NamespacedName]gatewayv1.BackendTLSPolicy)
	}
	pIR.BackendTLSPolicies[types.NamespacedName{Namespace: serviceNS, Name: policyName}] = btls
}

// applyIngressPolicyAnnotations resolves nginx.org/policies and nginx.com/policies annotations on Ingresses.
func applyIngressPolicyAnnotations(
	notify notifications.NotifyFunc,
	st *storage,
	pIR *providerir.ProviderIR,
	extByRoute map[types.NamespacedName]*routeExtensions,
	warnedPolicies map[types.NamespacedName]bool,
) {
	routeKeys := make([]types.NamespacedName, 0, len(pIR.HTTPRoutes))
	for k := range pIR.HTTPRoutes {
		routeKeys = append(routeKeys, k)
	}
	sort.Slice(routeKeys, func(i, j int) bool {
		if routeKeys[i].Namespace == routeKeys[j].Namespace {
			return routeKeys[i].Name < routeKeys[j].Name
		}
		return routeKeys[i].Namespace < routeKeys[j].Namespace
	})

	for _, key := range routeKeys {
		routeCtx := pIR.HTTPRoutes[key]
		for ruleIdx := range routeCtx.HTTPRoute.Spec.Rules {
			if ruleIdx >= len(routeCtx.RuleBackendSources) {
				continue
			}
			var ing *networkingv1.Ingress
			for _, src := range routeCtx.RuleBackendSources[ruleIdx] {
				if src.Ingress != nil {
					ing = src.Ingress
					break
				}
			}
			if ing == nil {
				continue
			}

			raw := strings.TrimSpace(ing.Annotations[nginxPoliciesAnnotation])
			plusRaw := strings.TrimSpace(ing.Annotations[nginxPlusPoliciesAnnotation])
			combined := strings.Trim(raw+","+plusRaw, ",")
			if combined == "" {
				continue
			}

			var refs []crds.PolicyReference
			for _, part := range strings.Split(combined, ",") {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				pNS, pName := splitNamespacedRef(part, ing.Namespace)
				refs = append(refs, crds.PolicyReference{Namespace: pNS, Name: pName})
			}

			resolved := resolvePolicyRefs(notify, [][]crds.PolicyReference{refs}, ing.Namespace, ing, st, pIR, warnedPolicies)
			if resolved.ingressMTLS != nil || resolved.egressMTLS != nil {
				notify(
					notifications.ErrorNotification,
					"ingressMTLS/egressMTLS Policies referenced from Ingress annotations are not converted; configure client and backend certificates on the Gateway manually",
					ing,
				)
			}
			if len(resolved.filters) > 0 {
				routeCtx.HTTPRoute.Spec.Rules[ruleIdx].Filters = append(routeCtx.HTTPRoute.Spec.Rules[ruleIdx].Filters, resolved.filters...)
			}
			// CORS for nginx.org/policies is already handled by annotations.CORSPolicyFeature.
			if resolved.cors != nil && raw == "" && !ruleHasCORSFilter(routeCtx.HTTPRoute.Spec.Rules[ruleIdx]) {
				ext := ensureRouteExtensions(extByRoute, key)
				ext.corsByRuleIdx[ruleIdx] = resolved.cors
			}
			if resolved.ipRange != nil {
				ext := ensureRouteExtensions(extByRoute, key)
				ext.ipRangeByRuleIdx[ruleIdx] = resolved.ipRange
			}
		}
		pIR.HTTPRoutes[key] = routeCtx
	}
}

func ruleHasCORSFilter(rule gatewayv1.HTTPRouteRule) bool {
	for _, f := range rule.Filters {
		if f.Type == gatewayv1.HTTPRouteFilterCORS {
			return true
		}
	}
	return false
}

func ensureRouteExtensions(m map[types.NamespacedName]*routeExtensions, key types.NamespacedName) *routeExtensions {
	ext, ok := m[key]
	if !ok {
		ext = &routeExtensions{
			corsByRuleIdx:    make(map[int]*emitterir.CORSConfig),
			ipRangeByRuleIdx: make(map[int]*emitterir.IPRangeControl),
		}
		m[key] = ext
	}
	return ext
}

func splitNamespacedRef(ref, defaultNS string) (string, string) {
	if idx := strings.IndexByte(ref, '/'); idx != -1 {
		return ref[:idx], ref[idx+1:]
	}
	return defaultNS, ref
}

func ensureServiceReferenceGrant(pIR *providerir.ProviderIR, fromNS, toNS string, fromKind gatewayv1.Kind) {
	if fromNS == toNS || fromNS == "" || toNS == "" {
		return
	}
	if pIR.ReferenceGrants == nil {
		pIR.ReferenceGrants = make(map[types.NamespacedName]gatewayv1beta1.ReferenceGrant)
	}
	name := fmt.Sprintf("allow-%s-%s-to-service", strings.ToLower(string(fromKind)), fromNS)
	key := types.NamespacedName{Namespace: toNS, Name: name}
	if _, exists := pIR.ReferenceGrants[key]; exists {
		return
	}
	rg := gatewayv1beta1.ReferenceGrant{
		TypeMeta: metav1.TypeMeta{
			APIVersion: gatewayv1beta1.GroupVersion.String(),
			Kind:       "ReferenceGrant",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: toNS,
		},
		Spec: gatewayv1beta1.ReferenceGrantSpec{
			From: []gatewayv1beta1.ReferenceGrantFrom{
				{
					Group:     gatewayv1.GroupName,
					Kind:      fromKind,
					Namespace: gatewayv1.Namespace(fromNS),
				},
			},
			To: []gatewayv1beta1.ReferenceGrantTo{
				{
					Group: "",
					Kind:  "Service",
				},
			},
		},
	}
	pIR.ReferenceGrants[key] = rg
}

func ensureSecretReferenceGrantFromGateway(pIR *providerir.ProviderIR, fromNS, toNS string) {
	if fromNS == toNS || fromNS == "" || toNS == "" {
		return
	}
	if pIR.ReferenceGrants == nil {
		pIR.ReferenceGrants = make(map[types.NamespacedName]gatewayv1beta1.ReferenceGrant)
	}
	name := fmt.Sprintf("allow-gateway-%s-to-secret", fromNS)
	key := types.NamespacedName{Namespace: toNS, Name: name}
	if _, exists := pIR.ReferenceGrants[key]; exists {
		return
	}
	rg := gatewayv1beta1.ReferenceGrant{
		TypeMeta: metav1.TypeMeta{
			APIVersion: gatewayv1beta1.GroupVersion.String(),
			Kind:       "ReferenceGrant",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: toNS,
		},
		Spec: gatewayv1beta1.ReferenceGrantSpec{
			From: []gatewayv1beta1.ReferenceGrantFrom{
				{
					Group:     gatewayv1.GroupName,
					Kind:      "Gateway",
					Namespace: gatewayv1.Namespace(fromNS),
				},
			},
			To: []gatewayv1beta1.ReferenceGrantTo{
				{
					Group: "",
					Kind:  "Secret",
				},
			},
		},
	}
	pIR.ReferenceGrants[key] = rg
}
