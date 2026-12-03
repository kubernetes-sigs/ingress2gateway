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
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	emitterir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/emitter_intermediate"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	providerir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/provider_intermediate"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/common"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/nginx/annotations"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/nginx/crds"
)

var nginxVarSizeRegex = regexp.MustCompile(`^(?i)(\d+)([bkmg]?)$`)
var regexCaptureGroupPattern = regexp.MustCompile(`\$[1-9]`)

type builtHTTPRule struct {
	rule     gatewayv1.HTTPRouteRule
	bodySize *emitterir.BodySize
	cors     *emitterir.CORSConfig
	ipRange  *emitterir.IPRangeControl
	partKey  string
}

func indexGlobalListeners(st *storage) map[string]crds.GlobalListener {
	idx := make(map[string]crds.GlobalListener)
	keys := sortedKeys(st.GlobalConfigurations)
	for _, k := range keys {
		gc := st.GlobalConfigurations[k]
		if gc == nil {
			continue
		}
		for _, l := range gc.Spec.Listeners {
			if l.Name != "" {
				idx[l.Name] = l
			}
		}
	}
	return idx
}

func ensureGatewayForNamespace(pIR *providerir.ProviderIR, namespace, gwName string) *providerir.GatewayContext {
	if gwName == "" {
		gwName = annotations.NginxIngressClass
	}
	key := types.NamespacedName{Namespace: namespace, Name: gwName}
	gwCtx, exists := pIR.Gateways[key]
	if !exists {
		gw := gatewayv1.Gateway{
			ObjectMeta: metav1.ObjectMeta{
				Name:      gwName,
				Namespace: namespace,
			},
			Spec: gatewayv1.GatewaySpec{
				GatewayClassName: gatewayv1.ObjectName(gwName),
			},
		}
		gw.SetGroupVersionKind(common.GatewayGVK)
		gwCtx = providerir.GatewayContext{Gateway: gw}
		pIR.Gateways[key] = gwCtx
	}
	return &gwCtx
}

func upsertGatewayListener(gw *gatewayv1.Gateway, listener gatewayv1.Listener) {
	for i := range gw.Spec.Listeners {
		existing := &gw.Spec.Listeners[i]
		if existing.Name == listener.Name {
			if listener.TLS != nil && existing.TLS != nil {
				existing.TLS.CertificateRefs = append(existing.TLS.CertificateRefs, listener.TLS.CertificateRefs...)
			} else if listener.TLS != nil {
				existing.TLS = listener.TLS
			}
			return
		}
	}
	gw.Spec.Listeners = append(gw.Spec.Listeners, listener)
}

func convertVirtualServers(
	notify notifications.NotifyFunc,
	st *storage,
	defaultClass string,
	pIR *providerir.ProviderIR,
	extByRoute map[types.NamespacedName]*routeExtensions,
	warnedPolicies map[types.NamespacedName]bool,
) {
	globalListeners := indexGlobalListeners(st)

	vsKeys := sortedKeys(st.VirtualServers)
	for _, vsKey := range vsKeys {
		vs := st.VirtualServers[vsKey]
		if vs == nil {
			continue
		}

		gwName := vs.Spec.IngressClass
		if gwName == "" {
			gwName = defaultClass
		}
		gwCtx := ensureGatewayForNamespace(pIR, vs.Namespace, gwName)

		warnUnsupportedVSFields(notify, vs)

		httpPort := gatewayv1.PortNumber(80)
		var httpsPort *gatewayv1.PortNumber
		if vs.Spec.TLS != nil {
			p := gatewayv1.PortNumber(443)
			httpsPort = &p
		}

		if vs.Spec.Listener != nil {
			if vs.Spec.Listener.HTTP != "" {
				if gl, ok := globalListeners[vs.Spec.Listener.HTTP]; ok && gl.Port > 0 {
					httpPort = gatewayv1.PortNumber(gl.Port)
				} else {
					notify(notifications.WarningNotification, fmt.Sprintf("VirtualServer listener.http %q not found in GlobalConfiguration; defaulting to port 80", vs.Spec.Listener.HTTP), vs)
				}
			}
			if vs.Spec.Listener.HTTPS != "" {
				if gl, ok := globalListeners[vs.Spec.Listener.HTTPS]; ok && gl.Port > 0 {
					p := gatewayv1.PortNumber(gl.Port)
					httpsPort = &p
				} else {
					notify(notifications.WarningNotification, fmt.Sprintf("VirtualServer listener.https %q not found in GlobalConfiguration; defaulting to port 443", vs.Spec.Listener.HTTPS), vs)
					if httpsPort == nil {
						p := gatewayv1.PortNumber(443)
						httpsPort = &p
					}
				}
			}
		}

		var hostPtr *gatewayv1.Hostname
		var hostPrefix string
		if vs.Spec.Host != "" {
			h := gatewayv1.Hostname(vs.Spec.Host)
			hostPtr = &h
			hostPrefix = common.NameFromHost(vs.Spec.Host) + "-"
		}

		httpListenerName := gatewayv1.SectionName(fmt.Sprintf("%shttp", hostPrefix))
		if httpPort != 80 {
			httpListenerName = gatewayv1.SectionName(fmt.Sprintf("%shttp-%d", hostPrefix, httpPort))
		}
		upsertGatewayListener(&gwCtx.Gateway, gatewayv1.Listener{
			Name:     httpListenerName,
			Hostname: hostPtr,
			Port:     httpPort,
			Protocol: gatewayv1.HTTPProtocolType,
		})

		var httpsListenerName gatewayv1.SectionName
		if httpsPort != nil {
			httpsListenerName = gatewayv1.SectionName(fmt.Sprintf("%shttps", hostPrefix))
			if *httpsPort != 443 {
				httpsListenerName = gatewayv1.SectionName(fmt.Sprintf("%shttps-%d", hostPrefix, *httpsPort))
			}
			tlsCfg := &gatewayv1.ListenerTLSConfig{
				Mode: ptr.To(gatewayv1.TLSModeTerminate),
			}
			if vs.Spec.TLS != nil && vs.Spec.TLS.Secret != "" {
				tlsCfg.CertificateRefs = []gatewayv1.SecretObjectReference{
					{
						Group: ptr.To(gatewayv1.Group("")),
						Kind:  ptr.To(gatewayv1.Kind("Secret")),
						Name:  gatewayv1.ObjectName(vs.Spec.TLS.Secret),
					},
				}
			} else {
				notify(notifications.WarningNotification, "VirtualServer enables TLS without spec.tls.secret; Gateway HTTPS listener requires certificateRefs", vs)
			}
			upsertGatewayListener(&gwCtx.Gateway, gatewayv1.Listener{
				Name:     httpsListenerName,
				Hostname: hostPtr,
				Port:     *httpsPort,
				Protocol: gatewayv1.HTTPSProtocolType,
				TLS:      tlsCfg,
			})
		}

		redirectEnabled := vs.Spec.TLS != nil && vs.Spec.TLS.Redirect != nil && vs.Spec.TLS.Redirect.Enable
		if redirectEnabled {
			emitVSHTTPSRedirectRoute(notify, vs, gwName, httpListenerName, pIR)
		}

		var routeParentRefs []gatewayv1.ParentReference
		if redirectEnabled && httpsPort != nil {
			routeParentRefs = []gatewayv1.ParentReference{
				{
					Name:        gatewayv1.ObjectName(gwName),
					SectionName: ptr.To(httpsListenerName),
				},
			}
		} else {
			routeParentRefs = []gatewayv1.ParentReference{
				{
					Name: gatewayv1.ObjectName(gwName),
				},
			}
		}

		vsPolicyLevels := [][]crds.PolicyReference{vs.Spec.Policies}
		vsPolicies := resolvePolicyRefs(notify, vsPolicyLevels, vs.Namespace, vs, st, pIR, warnedPolicies)
		if vsPolicies.ingressMTLS != nil {
			applyIngressMTLSToGateway(notify, &gwCtx.Gateway, vsPolicies.ingressPol, vsPolicies.ingressMTLS, httpsPort, warnedPolicies, pIR)
		}

		upstreamsByName := indexUpstreams(notify, vs, vs.Namespace, vs.Spec.Host, vs.Spec.Upstreams, &gwCtx.Gateway, vsPolicies.egressMTLS, vsPolicies.egressPol, pIR, warnedPolicies)

		var httpRules []builtHTTPRule
		var grpcRules []gatewayv1.GRPCRouteRule
		crossNSRoutes := false

		for _, r := range vs.Spec.Routes {
			if r.Route != "" || r.RouteSelector != nil {
				delegatedCrossNS := convertDelegatedVSRs(
					notify,
					vs,
					r,
					&gwCtx.Gateway,
					gwName,
					vs.Namespace,
					httpListenerName,
					httpsListenerName,
					redirectEnabled && httpsPort != nil,
					st,
					pIR,
					extByRoute,
					warnedPolicies,
				)
				if delegatedCrossNS {
					crossNSRoutes = true
				}
				continue
			}

			rHttp, rGrpc := convertRouteToRules(
				notify,
				vs,
				vs.Namespace,
				vs.Spec.Host,
				r,
				vsPolicyLevels,
				upstreamsByName,
				&gwCtx.Gateway,
				st,
				pIR,
				warnedPolicies,
			)
			httpRules = append(httpRules, rHttp...)
			grpcRules = append(grpcRules, rGrpc...)
		}

		if crossNSRoutes {
			for i := range gwCtx.Gateway.Spec.Listeners {
				l := &gwCtx.Gateway.Spec.Listeners[i]
				if l.Name == httpListenerName || (httpsPort != nil && l.Name == httpsListenerName) {
					fromAll := gatewayv1.NamespacesFromAll
					l.AllowedRoutes = &gatewayv1.AllowedRoutes{
						Namespaces: &gatewayv1.RouteNamespaces{From: &fromAll},
					}
				}
			}
		}

		pIR.Gateways[types.NamespacedName{Namespace: vs.Namespace, Name: gwName}] = *gwCtx

		emitPartitionedHTTPRoutes(vs.Namespace, vs.Name, vs.Spec.Host, routeParentRefs, httpRules, pIR, extByRoute)
		emitGRPCRoute(vs.Namespace, vs.Name, vs.Spec.Host, routeParentRefs, grpcRules, pIR)
	}
}

func warnUnsupportedVSFields(notify notifications.NotifyFunc, vs *crds.VirtualServer) {
	if vs.Spec.TLS != nil && vs.Spec.TLS.CertManager != nil {
		notify(notifications.WarningNotification, "VirtualServer spec.tls.cert-manager is not converted automatically; configure cert-manager Gateway annotations manually", vs)
	}
	if vs.Spec.HTTPSnippets != "" || vs.Spec.ServerSnippets != "" {
		notify(notifications.WarningNotification, "VirtualServer snippets (http-snippets / server-snippets) are outside Gateway API scope and were omitted", vs)
	}
	if vs.Spec.Dos != "" {
		notify(notifications.WarningNotification, "VirtualServer spec.dos (App Protect DoS) has no NGINX Gateway Fabric equivalent", vs)
	}
	if vs.Spec.Gunzip {
		notify(notifications.WarningNotification, "VirtualServer spec.gunzip has no NGINX Gateway Fabric equivalent", vs)
	}
	if vs.Spec.HTTP2 != nil {
		notify(notifications.InfoNotification, "VirtualServer spec.http2 is configured globally on NginxProxy in NGINX Gateway Fabric", vs)
	}
	if vs.Spec.ExternalDNS.Enable {
		notify(notifications.InfoNotification, "VirtualServer spec.externalDNS is not part of Gateway API; configure ExternalDNS annotations on the Gateway or HTTPRoute", vs)
	}
}

func emitVSHTTPSRedirectRoute(
	notify notifications.NotifyFunc,
	vs *crds.VirtualServer,
	gwName string,
	httpListenerName gatewayv1.SectionName,
	pIR *providerir.ProviderIR,
) {
	red := vs.Spec.TLS.Redirect
	if red.BasedOn == "x-forwarded-proto" {
		notify(notifications.WarningNotification, "VirtualServer spec.tls.redirect.basedOn=x-forwarded-proto has no Gateway API equivalent; redirecting based on HTTP listener", vs)
	}
	code := 301
	if red.Code != nil && (*red.Code == 301 || *red.Code == 302) {
		code = *red.Code
	} else if red.Code != nil && *red.Code != 301 && *red.Code != 302 {
		notify(notifications.WarningNotification, fmt.Sprintf("VirtualServer spec.tls.redirect.code=%d is not supported by standard RequestRedirect (only 301 and 302); using 301", *red.Code), vs)
	}

	routeName := fmt.Sprintf("%s-ssl-redirect", vs.Name)
	var hostnames []gatewayv1.Hostname
	if vs.Spec.Host != "" {
		hostnames = []gatewayv1.Hostname{gatewayv1.Hostname(vs.Spec.Host)}
	}
	route := gatewayv1.HTTPRoute{
		ObjectMeta: metav1.ObjectMeta{
			Name:      routeName,
			Namespace: vs.Namespace,
		},
		Spec: gatewayv1.HTTPRouteSpec{
			CommonRouteSpec: gatewayv1.CommonRouteSpec{
				ParentRefs: []gatewayv1.ParentReference{
					{
						Name:        gatewayv1.ObjectName(gwName),
						SectionName: ptr.To(httpListenerName),
					},
				},
			},
			Hostnames: hostnames,
			Rules: []gatewayv1.HTTPRouteRule{
				{
					Filters: []gatewayv1.HTTPRouteFilter{
						{
							Type: gatewayv1.HTTPRouteFilterRequestRedirect,
							RequestRedirect: &gatewayv1.HTTPRequestRedirectFilter{
								Scheme:     ptr.To("https"),
								StatusCode: ptr.To(code),
							},
						},
					},
				},
			},
		},
	}
	route.SetGroupVersionKind(common.HTTPRouteGVK)
	pIR.HTTPRoutes[types.NamespacedName{Namespace: vs.Namespace, Name: routeName}] = providerir.HTTPRouteContext{HTTPRoute: route}
}

func indexUpstreams(
	notify notifications.NotifyFunc,
	owner client.Object,
	ownerNS, host string,
	upstreams []crds.Upstream,
	gw *gatewayv1.Gateway,
	defaultEgress *crds.EgressMTLS,
	defaultEgressPol *crds.Policy,
	pIR *providerir.ProviderIR,
	warnedPolicies map[types.NamespacedName]bool,
) map[string]crds.Upstream {
	byName := make(map[string]crds.Upstream, len(upstreams))
	for _, u := range upstreams {
		byName[u.Name] = u
		warnUnsupportedUpstreamFields(notify, owner, u)

		svcNS, svcName := splitNamespacedRef(u.Service, ownerNS)
		if u.TLS.Enable {
			if defaultEgress != nil {
				applyEgressMTLS(notify, gw, svcNS, svcName, host, defaultEgressPol, defaultEgress, pIR, warnedPolicies)
			} else if svcName != "" {
				if pIR.BackendTLSPolicies == nil {
					pIR.BackendTLSPolicies = make(map[types.NamespacedName]gatewayv1.BackendTLSPolicy)
				}
				polName := fmt.Sprintf("%s-%s-backend-tls", owner.GetName(), svcName)
				pIR.BackendTLSPolicies[types.NamespacedName{Namespace: svcNS, Name: polName}] = common.CreateBackendTLSPolicy(svcNS, polName, svcName)
				notify(
					notifications.WarningNotification,
					fmt.Sprintf("Upstream %q enables TLS without an EgressMTLS Policy; %s created and requires manual hostname/CA verification", u.Name, polName),
					owner,
				)
			}
		}
	}
	return byName
}

func warnUnsupportedUpstreamFields(notify notifications.NotifyFunc, owner client.Object, u crds.Upstream) {
	var unsupported []string
	if len(u.Subselector) > 0 {
		unsupported = append(unsupported, "subselector")
	}
	if u.LBMethod != "" {
		unsupported = append(unsupported, "lb-method")
	}
	if u.Keepalive != nil {
		unsupported = append(unsupported, "keepalive")
	}
	if u.MaxFails != nil || u.FailTimeout != "" {
		unsupported = append(unsupported, "max-fails/fail-timeout")
	}
	if u.MaxConns != nil {
		unsupported = append(unsupported, "max-conns")
	}
	if u.ProxyConnectTimeout != "" || u.ProxyReadTimeout != "" || u.ProxySendTimeout != "" {
		unsupported = append(unsupported, "connect/read/send-timeout")
	}
	if u.ProxyBuffering != nil || u.ProxyBuffers != nil || u.ProxyBufferSize != "" || u.ProxyBusyBuffersSize != "" {
		unsupported = append(unsupported, "buffering/buffers")
	}
	if u.ProxyNextUpstream != "" || u.ProxyNextUpstreamTimeout != "" || u.ProxyNextUpstreamTries != 0 {
		unsupported = append(unsupported, "next-upstream")
	}
	if u.HealthCheck != nil && u.HealthCheck.Enable {
		unsupported = append(unsupported, "healthCheck")
	}
	if u.SlowStart != "" {
		unsupported = append(unsupported, "slow-start")
	}
	if u.Queue != nil {
		unsupported = append(unsupported, "queue")
	}
	if u.UseClusterIP {
		unsupported = append(unsupported, "use-cluster-ip")
	}
	if u.NTLM {
		unsupported = append(unsupported, "ntlm")
	}
	if u.Backup != "" {
		unsupported = append(unsupported, "backup")
	}
	if u.ProxyHTTPVersion != "" {
		unsupported = append(unsupported, "proxy-http-version")
	}
	if len(unsupported) > 0 {
		notify(
			notifications.WarningNotification,
			fmt.Sprintf("Upstream %q fields [%s] cannot be represented in standard Gateway API / EmitterIR", u.Name, strings.Join(unsupported, ", ")),
			owner,
		)
	}
}

func convertDelegatedVSRs(
	notify notifications.NotifyFunc,
	vs *crds.VirtualServer,
	parentRoute crds.Route,
	gw *gatewayv1.Gateway,
	gwName, gwNS string,
	httpListenerName, httpsListenerName gatewayv1.SectionName,
	httpsOnly bool,
	st *storage,
	pIR *providerir.ProviderIR,
	extByRoute map[types.NamespacedName]*routeExtensions,
	warnedPolicies map[types.NamespacedName]bool,
) bool {
	var matched []*crds.VirtualServerRoute

	if parentRoute.Route != "" {
		vsrNS, vsrName := splitNamespacedRef(parentRoute.Route, vs.Namespace)
		if vsr, ok := st.VirtualServerRoutes[types.NamespacedName{Namespace: vsrNS, Name: vsrName}]; ok && vsr != nil {
			matched = append(matched, vsr)
		} else {
			notify(
				notifications.WarningNotification,
				fmt.Sprintf("Referenced VirtualServerRoute %s/%s was not found in input resources", vsrNS, vsrName),
				vs,
			)
		}
	} else if parentRoute.RouteSelector != nil {
		sel, err := metav1.LabelSelectorAsSelector(parentRoute.RouteSelector)
		if err != nil {
			notify(notifications.ErrorNotification, fmt.Sprintf("Invalid routeSelector on VirtualServer %s/%s: %v", vs.Namespace, vs.Name, err), vs)
			return false
		}
		vsrKeys := sortedKeys(st.VirtualServerRoutes)
		for _, k := range vsrKeys {
			vsr := st.VirtualServerRoutes[k]
			if vsr != nil && sel.Matches(labels.Set(vsr.Labels)) {
				matched = append(matched, vsr)
			}
		}
	}

	inheritedPolicies := [][]crds.PolicyReference{vs.Spec.Policies, parentRoute.Policies}
	crossNS := false

	for _, vsr := range matched {
		if vsr.Spec.Host != "" && vs.Spec.Host != "" && vsr.Spec.Host != vs.Spec.Host {
			notify(
				notifications.WarningNotification,
				fmt.Sprintf("VirtualServerRoute %s/%s host %q does not match VirtualServer host %q; skipping", vsr.Namespace, vsr.Name, vsr.Spec.Host, vs.Spec.Host),
				vsr,
			)
			continue
		}

		parentRef := gatewayv1.ParentReference{
			Name: gatewayv1.ObjectName(gwName),
		}
		if httpsOnly {
			parentRef.SectionName = ptr.To(httpsListenerName)
		}
		if vsr.Namespace != gwNS {
			crossNS = true
			ns := gatewayv1.Namespace(gwNS)
			parentRef.Namespace = &ns
		}

		vsrPols := resolvePolicyRefs(notify, inheritedPolicies, vsr.Namespace, vsr, st, pIR, warnedPolicies)
		upstreamsByName := indexUpstreams(notify, vsr, vsr.Namespace, vs.Spec.Host, vsr.Spec.Upstreams, gw, vsrPols.egressMTLS, vsrPols.egressPol, pIR, warnedPolicies)

		var httpRules []builtHTTPRule
		var grpcRules []gatewayv1.GRPCRouteRule
		for _, sub := range vsr.Spec.Subroutes {
			rHttp, rGrpc := convertRouteToRules(
				notify,
				vsr,
				vsr.Namespace,
				vs.Spec.Host,
				sub,
				inheritedPolicies,
				upstreamsByName,
				gw,
				st,
				pIR,
				warnedPolicies,
			)
			httpRules = append(httpRules, rHttp...)
			grpcRules = append(grpcRules, rGrpc...)
		}

		routeBaseName := vsr.Name
		if _, exists := pIR.HTTPRoutes[types.NamespacedName{Namespace: vsr.Namespace, Name: routeBaseName}]; exists {
			routeBaseName = fmt.Sprintf("%s-%s", vs.Name, vsr.Name)
		}
		emitPartitionedHTTPRoutes(vsr.Namespace, routeBaseName, vs.Spec.Host, []gatewayv1.ParentReference{parentRef}, httpRules, pIR, extByRoute)
		emitGRPCRoute(vsr.Namespace, routeBaseName, vs.Spec.Host, []gatewayv1.ParentReference{parentRef}, grpcRules, pIR)
	}

	_ = httpListenerName
	return crossNS
}

func convertRouteToRules(
	notify notifications.NotifyFunc,
	owner client.Object,
	routeNS, host string,
	r crds.Route,
	inheritedPolicyLevels [][]crds.PolicyReference,
	upstreams map[string]crds.Upstream,
	gw *gatewayv1.Gateway,
	st *storage,
	pIR *providerir.ProviderIR,
	warnedPolicies map[types.NamespacedName]bool,
) ([]builtHTTPRule, []gatewayv1.GRPCRouteRule) {
	if len(r.ErrorPages) > 0 {
		notify(notifications.WarningNotification, fmt.Sprintf("Route %q errorPages has no Gateway API equivalent", r.Path), owner)
	}
	if r.LocationSnippets != "" {
		notify(notifications.WarningNotification, fmt.Sprintf("Route %q location-snippets are outside Gateway API scope and were omitted", r.Path), owner)
	}
	if r.Dos != "" {
		notify(notifications.WarningNotification, fmt.Sprintf("Route %q dos (App Protect DoS) has no NGINX Gateway Fabric equivalent", r.Path), owner)
	}

	policyLevels := append(slices.Clip(inheritedPolicyLevels), r.Policies)
	resolvedPol := resolvePolicyRefs(notify, policyLevels, routeNS, owner, st, pIR, warnedPolicies)

	basePathMatch, rawCleanPath := parseNICRoutePath(notify, owner, r.Path)

	var httpRules []builtHTTPRule
	var grpcRules []gatewayv1.GRPCRouteRule

	// Content-based matches run ahead of the route's default action/splits.
	for _, m := range r.Matches {
		matchObj, ok := buildHTTPRouteMatch(notify, owner, basePathMatch, m.Conditions)
		if !ok {
			continue
		}
		hRule, gRule := buildRuleFromActionOrSplits(
			notify,
			owner,
			routeNS,
			host,
			rawCleanPath,
			*basePathMatch.Type,
			[]gatewayv1.HTTPRouteMatch{matchObj},
			m.Action,
			m.Splits,
			resolvedPol,
			upstreams,
			gw,
			pIR,
			warnedPolicies,
		)
		if hRule != nil {
			httpRules = append(httpRules, *hRule)
		}
		if gRule != nil {
			grpcRules = append(grpcRules, *gRule)
		}
	}

	defaultMatch := gatewayv1.HTTPRouteMatch{Path: basePathMatch}
	hRule, gRule := buildRuleFromActionOrSplits(
		notify,
		owner,
		routeNS,
		host,
		rawCleanPath,
		*basePathMatch.Type,
		[]gatewayv1.HTTPRouteMatch{defaultMatch},
		r.Action,
		r.Splits,
		resolvedPol,
		upstreams,
		gw,
		pIR,
		warnedPolicies,
	)
	if hRule != nil {
		httpRules = append(httpRules, *hRule)
	}
	if gRule != nil {
		grpcRules = append(grpcRules, *gRule)
	}

	return httpRules, grpcRules
}

func parseNICRoutePath(notify notifications.NotifyFunc, owner client.Object, raw string) (*gatewayv1.HTTPPathMatch, string) {
	p := strings.TrimSpace(raw)
	if p == "" {
		p = "/"
	}

	switch {
	case strings.HasPrefix(p, "="):
		val := strings.TrimSpace(strings.TrimPrefix(p, "="))
		return &gatewayv1.HTTPPathMatch{
			Type:  ptr.To(gatewayv1.PathMatchExact),
			Value: ptr.To(val),
		}, val

	case strings.HasPrefix(p, "~*"):
		val := strings.TrimSpace(strings.TrimPrefix(p, "~*"))
		if !strings.HasPrefix(val, "(?i)") {
			val = "(?i)" + val
		}
		notify(notifications.WarningNotification, fmt.Sprintf("Route path %q uses case-insensitive regex; injected (?i) flag", raw), owner)
		return &gatewayv1.HTTPPathMatch{
			Type:  ptr.To(gatewayv1.PathMatchRegularExpression),
			Value: ptr.To(val),
		}, val

	case strings.HasPrefix(p, "~"):
		val := strings.TrimSpace(strings.TrimPrefix(p, "~"))
		return &gatewayv1.HTTPPathMatch{
			Type:  ptr.To(gatewayv1.PathMatchRegularExpression),
			Value: ptr.To(val),
		}, val

	case strings.HasPrefix(p, "^~"):
		val := strings.TrimSpace(strings.TrimPrefix(p, "^~"))
		notify(notifications.InfoNotification, fmt.Sprintf("Route path %q uses longest-prefix modifier ^~; mapped to PathPrefix", raw), owner)
		return &gatewayv1.HTTPPathMatch{
			Type:  ptr.To(gatewayv1.PathMatchPathPrefix),
			Value: ptr.To(val),
		}, val

	default:
		return &gatewayv1.HTTPPathMatch{
			Type:  ptr.To(gatewayv1.PathMatchPathPrefix),
			Value: ptr.To(p),
		}, p
	}
}

func buildHTTPRouteMatch(
	notify notifications.NotifyFunc,
	owner client.Object,
	pathMatch *gatewayv1.HTTPPathMatch,
	conditions []crds.Condition,
) (gatewayv1.HTTPRouteMatch, bool) {
	m := gatewayv1.HTTPRouteMatch{
		Path: pathMatch.DeepCopy(),
	}

	for _, cond := range conditions {
		switch {
		case cond.Header != "":
			hmType, hmVal := parseConditionMatchValue(cond.Value)
			ht := gatewayv1.HeaderMatchExact
			if hmType == "regex" {
				ht = gatewayv1.HeaderMatchRegularExpression
			}
			m.Headers = append(m.Headers, gatewayv1.HTTPHeaderMatch{
				Type:  ptr.To(ht),
				Name:  gatewayv1.HTTPHeaderName(cond.Header),
				Value: hmVal,
			})

		case cond.Argument != "":
			qmType, qmVal := parseConditionMatchValue(cond.Value)
			qt := gatewayv1.QueryParamMatchExact
			if qmType == "regex" {
				qt = gatewayv1.QueryParamMatchRegularExpression
			}
			m.QueryParams = append(m.QueryParams, gatewayv1.HTTPQueryParamMatch{
				Type:  ptr.To(qt),
				Name:  gatewayv1.HTTPHeaderName(cond.Argument),
				Value: qmVal,
			})

		case cond.Cookie != "":
			_, cVal := parseConditionMatchValue(cond.Value)
			pattern := fmt.Sprintf(`(?:^|;\s*)%s=%s(?:;|$)`, regexp.QuoteMeta(cond.Cookie), cVal)
			m.Headers = append(m.Headers, gatewayv1.HTTPHeaderMatch{
				Type:  ptr.To(gatewayv1.HeaderMatchRegularExpression),
				Name:  "Cookie",
				Value: pattern,
			})
			notify(notifications.InfoNotification, fmt.Sprintf("Match condition on cookie %q mapped to Cookie header RegularExpression match", cond.Cookie), owner)

		case cond.Variable != "":
			if cond.Variable == "$request_method" {
				method := gatewayv1.HTTPMethod(strings.ToUpper(strings.TrimSpace(cond.Value)))
				m.Method = &method
			} else {
				notify(notifications.WarningNotification, fmt.Sprintf("Match condition on NGINX variable %q has no Gateway API equivalent; skipping match rule", cond.Variable), owner)
				return gatewayv1.HTTPRouteMatch{}, false
			}
		}
	}

	return m, true
}

func parseConditionMatchValue(raw string) (string, string) {
	v := strings.TrimSpace(raw)
	switch {
	case strings.HasPrefix(v, "~*"):
		val := strings.TrimSpace(strings.TrimPrefix(v, "~*"))
		if !strings.HasPrefix(val, "(?i)") {
			val = "(?i)" + val
		}
		return "regex", val
	case strings.HasPrefix(v, "~"):
		return "regex", strings.TrimSpace(strings.TrimPrefix(v, "~"))
	default:
		return "exact", v
	}
}

func buildRuleFromActionOrSplits(
	notify notifications.NotifyFunc,
	owner client.Object,
	routeNS, host, cleanPath string,
	pathType gatewayv1.PathMatchType,
	matches []gatewayv1.HTTPRouteMatch,
	action *crds.Action,
	splits []crds.Split,
	pol resolvedPolicies,
	upstreams map[string]crds.Upstream,
	gw *gatewayv1.Gateway,
	pIR *providerir.ProviderIR,
	warnedPolicies map[types.NamespacedName]bool,
) (*builtHTTPRule, *gatewayv1.GRPCRouteRule) {
	filters := append([]gatewayv1.HTTPRouteFilter(nil), pol.filters...)
	var backendRefs []gatewayv1.HTTPBackendRef
	var grpcBackendRefs []gatewayv1.GRPCBackendRef
	var bodySize *emitterir.BodySize
	var sessionPersistence *gatewayv1.SessionPersistence
	isGRPC := false

	resolveUpstreamRef := func(uName string, weight *int32) {
		u, exists := upstreams[uName]
		if !exists {
			notify(notifications.ErrorNotification, fmt.Sprintf("Referenced upstream %q is not defined", uName), owner)
			return
		}
		svcNS, svcName := splitNamespacedRef(u.Service, routeNS)
		if pol.egressMTLS != nil {
			applyEgressMTLS(notify, gw, svcNS, svcName, host, pol.egressPol, pol.egressMTLS, pIR, warnedPolicies)
		}
		bObj := gatewayv1.BackendObjectReference{
			Name: gatewayv1.ObjectName(svcName),
		}
		if u.Port > 0 {
			p := gatewayv1.PortNumber(u.Port)
			bObj.Port = &p
		}
		if strings.EqualFold(u.Type, "grpc") {
			isGRPC = true
			if svcNS != routeNS {
				ns := gatewayv1.Namespace(svcNS)
				bObj.Namespace = &ns
				ensureServiceReferenceGrant(pIR, routeNS, svcNS, gatewayv1.Kind("GRPCRoute"))
			}
			grpcBackendRefs = append(grpcBackendRefs, gatewayv1.GRPCBackendRef{
				BackendRef: gatewayv1.BackendRef{
					BackendObjectReference: bObj,
					Weight:                 weight,
				},
			})
			return
		}
		if svcNS != routeNS {
			ns := gatewayv1.Namespace(svcNS)
			bObj.Namespace = &ns
			ensureServiceReferenceGrant(pIR, routeNS, svcNS, gatewayv1.Kind("HTTPRoute"))
		}
		backendRefs = append(backendRefs, gatewayv1.HTTPBackendRef{
			BackendRef: gatewayv1.BackendRef{
				BackendObjectReference: bObj,
				Weight:                 weight,
			},
		})
		if bodySize == nil {
			bodySize = buildBodySizeFromUpstream(notify, owner, u)
		}
		if sessionPersistence == nil && u.SessionCookie != nil && u.SessionCookie.Enable {
			sessionPersistence = buildSessionPersistence(notify, owner, u.SessionCookie)
		}
	}

	if len(splits) > 0 {
		for _, sp := range splits {
			if sp.Action == nil {
				continue
			}
			w := int32(sp.Weight)
			switch {
			case sp.Action.Pass != "":
				resolveUpstreamRef(sp.Action.Pass, &w)
			case sp.Action.Proxy != nil && sp.Action.Proxy.Upstream != "":
				resolveUpstreamRef(sp.Action.Proxy.Upstream, &w)
				if sp.Action.Proxy.RewritePath != "" || sp.Action.Proxy.RequestHeaders != nil || sp.Action.Proxy.ResponseHeaders != nil {
					notify(notifications.WarningNotification, fmt.Sprintf("Split proxy modifiers on upstream %q cannot be scoped to individual split backends without per-backend filters and were omitted", sp.Action.Proxy.Upstream), owner)
				}
			default:
				notify(notifications.WarningNotification, "Split action other than pass/proxy has no Gateway API equivalent", owner)
			}
		}
	} else if action != nil {
		switch {
		case action.Pass != "":
			resolveUpstreamRef(action.Pass, nil)

		case action.Proxy != nil:
			resolveUpstreamRef(action.Proxy.Upstream, nil)
			proxyFilters := buildActionProxyFilters(notify, owner, pathType, action.Proxy)
			filters = append(filters, proxyFilters...)

		case action.Redirect != nil:
			redFilter := buildActionRedirectFilter(notify, owner, action.Redirect)
			if redFilter == nil {
				return nil, nil
			}
			filters = append(filters, *redFilter)

		case action.Return != nil:
			notify(notifications.WarningNotification, fmt.Sprintf("Route %q action.return (status %d) has no Gateway API equivalent", cleanPath, action.Return.Code), owner)
			return nil, nil
		}
	} else {
		return nil, nil
	}

	if isGRPC {
		// GRPCRoute has no emitter IR for these, so say so instead of silently dropping access control or auth.
		if pol.ipRange != nil || pol.cors != nil || len(pol.filters) > 0 {
			notify(
				notifications.ErrorNotification,
				fmt.Sprintf("Route %q: accessControl, cors, hsts and externalAuth Policies are not converted for gRPC upstreams; secure the GRPCRoute manually", cleanPath),
				owner,
			)
		}

		var grpcMatches []gatewayv1.GRPCRouteMatch
		gm := gatewayv1.GRPCRouteMatch{}
		svc, method := common.ParseGRPCServiceMethod(cleanPath)
		if svc != "" || method != "" {
			gm.Method = &gatewayv1.GRPCMethodMatch{}
			if svc != "" {
				gm.Method.Service = &svc
			}
			if method != "" {
				gm.Method.Method = &method
			}
		}
		for _, m := range matches {
			for _, h := range m.Headers {
				gm.Headers = append(gm.Headers, gatewayv1.GRPCHeaderMatch{
					Type:  (*gatewayv1.GRPCHeaderMatchType)(h.Type),
					Name:  gatewayv1.GRPCHeaderName(h.Name),
					Value: h.Value,
				})
			}
			if len(m.QueryParams) > 0 || m.Method != nil {
				notify(notifications.WarningNotification, fmt.Sprintf("Route %q: argument and $request_method match conditions do not apply to gRPC and were omitted", cleanPath), owner)
			}
		}
		if gm.Method != nil || len(gm.Headers) > 0 {
			grpcMatches = append(grpcMatches, gm)
		}
		return nil, &gatewayv1.GRPCRouteRule{
			Matches:     grpcMatches,
			BackendRefs: grpcBackendRefs,
		}
	}

	rule := gatewayv1.HTTPRouteRule{
		Matches:            matches,
		Filters:            filters,
		BackendRefs:        backendRefs,
		SessionPersistence: sessionPersistence,
	}

	return &builtHTTPRule{
		rule:     rule,
		bodySize: bodySize,
		cors:     pol.cors,
		ipRange:  pol.ipRange,
		partKey:  computeRoutePartitionKey(bodySize, pol.ipRange),
	}, nil
}

func buildBodySizeFromUpstream(notify notifications.NotifyFunc, owner client.Object, u crds.Upstream) *emitterir.BodySize {
	if u.ClientMaxBodySize == "" && u.ClientBodyBufferSize == "" {
		return nil
	}
	var maxQty, bufQty *resource.Quantity
	var paths []*field.Path

	if u.ClientMaxBodySize != "" {
		q, err := parseNICSizeQuantity(u.ClientMaxBodySize)
		if err != nil {
			notify(notifications.ErrorNotification, fmt.Sprintf("Upstream %q invalid client-max-body-size %q: %v", u.Name, u.ClientMaxBodySize, err), owner)
		} else {
			maxQty = q
			paths = append(paths, field.NewPath("spec", "upstreams", u.Name, "client-max-body-size"))
		}
	}
	if u.ClientBodyBufferSize != "" {
		q, err := parseNICSizeQuantity(u.ClientBodyBufferSize)
		if err != nil {
			notify(notifications.ErrorNotification, fmt.Sprintf("Upstream %q invalid client-body-buffer-size %q: %v", u.Name, u.ClientBodyBufferSize, err), owner)
		} else {
			bufQty = q
			paths = append(paths, field.NewPath("spec", "upstreams", u.Name, "client-body-buffer-size"))
		}
	}
	if maxQty == nil && bufQty == nil {
		return nil
	}
	return &emitterir.BodySize{
		MaxSize:    maxQty,
		BufferSize: bufQty,
		Metadata: emitterir.NewExtensionFeatureMetadata(
			fmt.Sprintf("%s/%s/upstream/%s", owner.GetNamespace(), owner.GetName(), u.Name),
			paths,
			"body size configuration is not supported by the selected emitter",
		),
	}
}

func parseNICSizeQuantity(s string) (*resource.Quantity, error) {
	m := nginxVarSizeRegex.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return nil, fmt.Errorf("invalid NGINX size %q", s)
	}
	var k8sStr string
	switch strings.ToLower(m[2]) {
	case "", "b":
		k8sStr = m[1]
	case "k":
		k8sStr = m[1] + "Ki"
	case "m":
		k8sStr = m[1] + "Mi"
	case "g":
		k8sStr = m[1] + "Gi"
	}
	q, err := resource.ParseQuantity(k8sStr)
	if err != nil {
		return nil, err
	}
	return &q, nil
}

func buildSessionPersistence(notify notifications.NotifyFunc, owner client.Object, sc *crds.SessionCookie) *gatewayv1.SessionPersistence {
	cookieType := gatewayv1.CookieBasedSessionPersistence
	sp := &gatewayv1.SessionPersistence{
		Type: &cookieType,
	}
	if sc.Name != "" {
		sp.SessionName = ptr.To(sc.Name)
	}
	if sc.Expires != "" && sc.Expires != "max" {
		if d, err := time.ParseDuration(sc.Expires); err == nil {
			dur := gatewayv1.Duration(d.String())
			perm := gatewayv1.PermanentCookieLifetimeType
			sp.AbsoluteTimeout = &dur
			sp.CookieConfig = &gatewayv1.CookieConfig{LifetimeType: &perm}
		} else {
			notify(notifications.WarningNotification, fmt.Sprintf("SessionCookie expires %q could not be converted to Gateway API Duration; defaulting to Session lifetime", sc.Expires), owner)
		}
	} else if sc.Expires == "max" {
		dur := gatewayv1.Duration("8760h")
		perm := gatewayv1.PermanentCookieLifetimeType
		sp.AbsoluteTimeout = &dur
		sp.CookieConfig = &gatewayv1.CookieConfig{LifetimeType: &perm}
	}
	notify(notifications.InfoNotification, "Upstream sessionCookie mapped to HTTPRouteRule.sessionPersistence (requires experimental Gateway API support in NGINX Gateway Fabric)", owner)
	return sp
}

func buildActionProxyFilters(
	notify notifications.NotifyFunc,
	owner client.Object,
	pathType gatewayv1.PathMatchType,
	proxy *crds.ActionProxy,
) []gatewayv1.HTTPRouteFilter {
	var filters []gatewayv1.HTTPRouteFilter

	if proxy.RewritePath != "" {
		if regexCaptureGroupPattern.MatchString(proxy.RewritePath) || strings.Contains(proxy.RewritePath, "${") {
			notify(notifications.WarningNotification, fmt.Sprintf("Action proxy.rewritePath %q uses regex capture groups or NGINX variables unsupported by Gateway API URLRewrite", proxy.RewritePath), owner)
		} else {
			mod := &gatewayv1.HTTPPathModifier{}
			if pathType == gatewayv1.PathMatchExact {
				mod.Type = gatewayv1.FullPathHTTPPathModifier
				mod.ReplaceFullPath = ptr.To(proxy.RewritePath)
			} else {
				mod.Type = gatewayv1.PrefixMatchHTTPPathModifier
				mod.ReplacePrefixMatch = ptr.To(proxy.RewritePath)
			}
			filters = append(filters, gatewayv1.HTTPRouteFilter{
				Type:       gatewayv1.HTTPRouteFilterURLRewrite,
				URLRewrite: &gatewayv1.HTTPURLRewriteFilter{Path: mod},
			})
		}
	}

	if proxy.RequestHeaders != nil {
		if proxy.RequestHeaders.Pass != nil && !*proxy.RequestHeaders.Pass {
			notify(notifications.WarningNotification, "Action proxy.requestHeaders.pass=false has no Gateway API equivalent", owner)
		}
		var setHdrs []gatewayv1.HTTPHeader
		for _, h := range proxy.RequestHeaders.Set {
			if strings.Contains(h.Value, "$") {
				notify(notifications.WarningNotification, fmt.Sprintf("Action proxy.requestHeaders.set %q uses NGINX variables unsupported by Gateway API", h.Name), owner)
				continue
			}
			if h.Name != "" {
				setHdrs = append(setHdrs, gatewayv1.HTTPHeader{
					Name:  gatewayv1.HTTPHeaderName(h.Name),
					Value: h.Value,
				})
			}
		}
		if len(setHdrs) > 0 {
			filters = append(filters, gatewayv1.HTTPRouteFilter{
				Type:                  gatewayv1.HTTPRouteFilterRequestHeaderModifier,
				RequestHeaderModifier: &gatewayv1.HTTPHeaderFilter{Set: setHdrs},
			})
		}
	}

	if proxy.ResponseHeaders != nil {
		if len(proxy.ResponseHeaders.Pass) > 0 || len(proxy.ResponseHeaders.Ignore) > 0 {
			notify(notifications.WarningNotification, "Action proxy.responseHeaders pass/ignore fields have no Gateway API equivalent", owner)
		}
		var addHdrs []gatewayv1.HTTPHeader
		for _, h := range proxy.ResponseHeaders.Add {
			if strings.Contains(h.Value, "$") {
				notify(notifications.WarningNotification, fmt.Sprintf("Action proxy.responseHeaders.add %q uses NGINX variables unsupported by Gateway API", h.Name), owner)
				continue
			}
			if h.Name != "" {
				addHdrs = append(addHdrs, gatewayv1.HTTPHeader{
					Name:  gatewayv1.HTTPHeaderName(h.Name),
					Value: h.Value,
				})
			}
		}
		if len(addHdrs) > 0 || len(proxy.ResponseHeaders.Hide) > 0 {
			filters = append(filters, gatewayv1.HTTPRouteFilter{
				Type: gatewayv1.HTTPRouteFilterResponseHeaderModifier,
				ResponseHeaderModifier: &gatewayv1.HTTPHeaderFilter{
					Add:    addHdrs,
					Remove: append([]string(nil), proxy.ResponseHeaders.Hide...),
				},
			})
		}
	}

	return filters
}

func buildActionRedirectFilter(
	notify notifications.NotifyFunc,
	owner client.Object,
	red *crds.ActionRedirect,
) *gatewayv1.HTTPRouteFilter {
	if strings.Contains(red.URL, "$") {
		notify(notifications.WarningNotification, fmt.Sprintf("Action redirect.url %q contains NGINX variables unsupported by Gateway API RequestRedirect", red.URL), owner)
		return nil
	}

	rf := &gatewayv1.HTTPRequestRedirectFilter{}
	code := 301
	if red.Code == 301 || red.Code == 302 {
		code = red.Code
	} else if red.Code != 0 {
		notify(notifications.WarningNotification, fmt.Sprintf("Action redirect.code=%d is not supported by standard Gateway API RequestRedirect (only 301 and 302); using 301", red.Code), owner)
	}
	rf.StatusCode = ptr.To(code)

	if strings.HasPrefix(red.URL, "http://") || strings.HasPrefix(red.URL, "https://") {
		u, err := url.Parse(red.URL)
		if err != nil {
			notify(notifications.ErrorNotification, fmt.Sprintf("Invalid action redirect.url %q: %v", red.URL, err), owner)
			return nil
		}
		if u.Scheme != "" {
			rf.Scheme = ptr.To(u.Scheme)
		}
		if hn := u.Hostname(); hn != "" {
			ph := gatewayv1.PreciseHostname(hn)
			rf.Hostname = &ph
		}
		if portStr := u.Port(); portStr != "" {
			if p, err := strconv.Atoi(portStr); err == nil {
				pn := gatewayv1.PortNumber(p)
				rf.Port = &pn
			}
		}
		if u.Path != "" {
			rf.Path = &gatewayv1.HTTPPathModifier{
				Type:            gatewayv1.FullPathHTTPPathModifier,
				ReplaceFullPath: ptr.To(u.Path),
			}
		}
	} else if strings.HasPrefix(red.URL, "/") {
		rf.Path = &gatewayv1.HTTPPathModifier{
			Type:            gatewayv1.FullPathHTTPPathModifier,
			ReplaceFullPath: ptr.To(red.URL),
		}
	} else {
		notify(notifications.WarningNotification, fmt.Sprintf("Action redirect.url %q could not be parsed as an absolute URL or path", red.URL), owner)
		return nil
	}

	return &gatewayv1.HTTPRouteFilter{
		Type:            gatewayv1.HTTPRouteFilterRequestRedirect,
		RequestRedirect: rf,
	}
}

func computeRoutePartitionKey(bs *emitterir.BodySize, ip *emitterir.IPRangeControl) string {
	var b strings.Builder
	if bs != nil {
		b.WriteString("bs:")
		if bs.MaxSize != nil {
			b.WriteString(bs.MaxSize.String())
		}
		b.WriteByte('/')
		if bs.BufferSize != nil {
			b.WriteString(bs.BufferSize.String())
		}
	}
	b.WriteByte('|')
	if ip != nil {
		b.WriteString("allow:")
		b.WriteString(strings.Join(ip.AllowList, ","))
		b.WriteString(";deny:")
		b.WriteString(strings.Join(ip.DenyList, ","))
	}
	return b.String()
}

// emitPartitionedHTTPRoutes groups rules that share the same route-scoped NGF policy signature
// into distinct HTTPRoute objects so route-targeted policies (ClientSettingsPolicy, AccessPolicy)
// never conflict or leak onto sibling routes.
func emitPartitionedHTTPRoutes(
	ns, baseName, host string,
	parentRefs []gatewayv1.ParentReference,
	rules []builtHTTPRule,
	pIR *providerir.ProviderIR,
	extByRoute map[types.NamespacedName]*routeExtensions,
) {
	if len(rules) == 0 {
		return
	}

	type ruleGroup struct {
		key   string
		items []builtHTTPRule
	}
	var groups []ruleGroup
	groupIdxByKey := make(map[string]int)

	for _, r := range rules {
		if idx, exists := groupIdxByKey[r.partKey]; exists {
			groups[idx].items = append(groups[idx].items, r)
		} else {
			groupIdxByKey[r.partKey] = len(groups)
			groups = append(groups, ruleGroup{key: r.partKey, items: []builtHTTPRule{r}})
		}
	}

	var hostnames []gatewayv1.Hostname
	if host != "" {
		hostnames = []gatewayv1.Hostname{gatewayv1.Hostname(host)}
	}

	for gIdx, g := range groups {
		routeName := baseName
		if gIdx > 0 {
			routeName = fmt.Sprintf("%s-route-%d", baseName, gIdx)
		}
		routeKey := types.NamespacedName{Namespace: ns, Name: routeName}
		if _, collision := pIR.HTTPRoutes[routeKey]; collision {
			routeName = fmt.Sprintf("%s-vs-%d", baseName, gIdx)
			routeKey = types.NamespacedName{Namespace: ns, Name: routeName}
		}

		specRules := make([]gatewayv1.HTTPRouteRule, 0, len(g.items))
		var bodySizes map[int]*emitterir.BodySize

		for rIdx, item := range g.items {
			specRules = append(specRules, item.rule)
			if item.bodySize != nil {
				if bodySizes == nil {
					bodySizes = make(map[int]*emitterir.BodySize)
				}
				bodySizes[rIdx] = item.bodySize
			}
			if item.cors != nil {
				ext := ensureRouteExtensions(extByRoute, routeKey)
				ext.corsByRuleIdx[rIdx] = item.cors
			}
			if item.ipRange != nil {
				ext := ensureRouteExtensions(extByRoute, routeKey)
				ext.ipRangeByRuleIdx[rIdx] = item.ipRange
			}
		}

		hr := gatewayv1.HTTPRoute{
			ObjectMeta: metav1.ObjectMeta{
				Name:      routeName,
				Namespace: ns,
			},
			Spec: gatewayv1.HTTPRouteSpec{
				CommonRouteSpec: gatewayv1.CommonRouteSpec{
					ParentRefs: append([]gatewayv1.ParentReference(nil), parentRefs...),
				},
				Hostnames: hostnames,
				Rules:     specRules,
			},
		}
		hr.SetGroupVersionKind(common.HTTPRouteGVK)

		pIR.HTTPRoutes[routeKey] = providerir.HTTPRouteContext{
			HTTPRoute: hr,
			ProviderSpecificIR: providerir.ProviderSpecificHTTPRouteIR{
				BodySizeByRuleIdx: bodySizes,
			},
		}
	}
}

func emitGRPCRoute(
	ns, baseName, host string,
	parentRefs []gatewayv1.ParentReference,
	rules []gatewayv1.GRPCRouteRule,
	pIR *providerir.ProviderIR,
) {
	if len(rules) == 0 {
		return
	}
	var hostnames []gatewayv1.Hostname
	if host != "" {
		hostnames = []gatewayv1.Hostname{gatewayv1.Hostname(host)}
	}
	routeName := fmt.Sprintf("%s-grpc", baseName)
	key := types.NamespacedName{Namespace: ns, Name: routeName}
	gr := gatewayv1.GRPCRoute{
		TypeMeta: metav1.TypeMeta{
			APIVersion: gatewayv1.GroupVersion.String(),
			Kind:       "GRPCRoute",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      routeName,
			Namespace: ns,
		},
		Spec: gatewayv1.GRPCRouteSpec{
			CommonRouteSpec: gatewayv1.CommonRouteSpec{
				ParentRefs: append([]gatewayv1.ParentReference(nil), parentRefs...),
			},
			Hostnames: hostnames,
			Rules:     rules,
		},
	}
	pIR.GRPCRoutes[key] = providerir.GRPCRouteContext{GRPCRoute: gr}
}

func sortedKeys[V any](m map[types.NamespacedName]V) []types.NamespacedName {
	keys := make([]types.NamespacedName, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Namespace == keys[j].Namespace {
			return keys[i].Name < keys[j].Name
		}
		return keys[i].Namespace < keys[j].Namespace
	})
	return keys
}
