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

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
	gatewayv1alpha2 "sigs.k8s.io/gateway-api/apis/v1alpha2"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/notifications"
	providerir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/provider_intermediate"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/common"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/nginx/crds"
)

func convertTransportServers(
	notify notifications.NotifyFunc,
	st *storage,
	defaultClass string,
	pIR *providerir.ProviderIR,
) {
	globalListeners := indexGlobalListeners(st)

	tsKeys := sortedKeys(st.TransportServers)
	for _, tsKey := range tsKeys {
		ts := st.TransportServers[tsKey]
		if ts == nil {
			continue
		}

		warnUnsupportedTSFields(notify, ts)

		if ts.Spec.Action == nil || ts.Spec.Action.Pass == "" {
			continue
		}

		var targetUpstream *crds.TransportServerUpstream
		for i := range ts.Spec.Upstreams {
			u := &ts.Spec.Upstreams[i]
			warnUnsupportedTSUpstreamFields(notify, ts, *u)
			if u.Name == ts.Spec.Action.Pass {
				targetUpstream = u
			}
		}
		if targetUpstream == nil {
			notify(notifications.ErrorNotification, fmt.Sprintf("TransportServer %s/%s references undefined upstream %q", ts.Namespace, ts.Name, ts.Spec.Action.Pass), ts)
			continue
		}

		gwName := ts.Spec.IngressClass
		if gwName == "" {
			gwName = defaultClass
		}
		gwCtx := ensureGatewayForNamespace(pIR, ts.Namespace, gwName)

		port, proto, ok := resolveTSListener(notify, ts, globalListeners)
		if !ok {
			continue
		}

		var bPort *gatewayv1.PortNumber
		if targetUpstream.Port > 0 {
			p := gatewayv1.PortNumber(targetUpstream.Port)
			bPort = &p
		}
		backendRef := gatewayv1.BackendRef{
			BackendObjectReference: gatewayv1.BackendObjectReference{
				Name: gatewayv1.ObjectName(targetUpstream.Service),
				Port: bPort,
			},
		}

		listenerName := buildTSListenerName(ts, proto, port)
		parentRef := gatewayv1.ParentReference{
			Name:        gatewayv1.ObjectName(gwName),
			SectionName: ptr.To(listenerName),
		}

		switch proto {
		case crds.TLSPassthroughListenerProtocol:
			var hostPtr *gatewayv1.Hostname
			var hostnames []gatewayv1.Hostname
			if ts.Spec.Host != "" {
				h := gatewayv1.Hostname(ts.Spec.Host)
				hostPtr = &h
				hostnames = []gatewayv1.Hostname{h}
			}
			upsertGatewayListener(&gwCtx.Gateway, gatewayv1.Listener{
				Name:     listenerName,
				Hostname: hostPtr,
				Port:     port,
				Protocol: gatewayv1.TLSProtocolType,
				TLS: &gatewayv1.ListenerTLSConfig{
					Mode: ptr.To(gatewayv1.TLSModePassthrough),
				},
			})

			tlsRoute := gatewayv1.TLSRoute{
				ObjectMeta: metav1.ObjectMeta{
					Name:      ts.Name,
					Namespace: ts.Namespace,
				},
				Spec: gatewayv1.TLSRouteSpec{
					CommonRouteSpec: gatewayv1.CommonRouteSpec{
						ParentRefs: []gatewayv1.ParentReference{parentRef},
					},
					Hostnames: hostnames,
					Rules: []gatewayv1.TLSRouteRule{
						{
							BackendRefs: []gatewayv1.BackendRef{backendRef},
						},
					},
				},
			}
			tlsRoute.SetGroupVersionKind(common.TLSRouteGVK)
			pIR.TLSRoutes[tsKey] = tlsRoute

		case "TCP":
			if ts.Spec.TLS != nil && ts.Spec.TLS.Secret != "" {
				var hostPtr *gatewayv1.Hostname
				var hostnames []gatewayv1.Hostname
				if ts.Spec.Host != "" {
					h := gatewayv1.Hostname(ts.Spec.Host)
					hostPtr = &h
					hostnames = []gatewayv1.Hostname{h}
				}
				upsertGatewayListener(&gwCtx.Gateway, gatewayv1.Listener{
					Name:     listenerName,
					Hostname: hostPtr,
					Port:     port,
					Protocol: gatewayv1.TLSProtocolType,
					TLS: &gatewayv1.ListenerTLSConfig{
						Mode: ptr.To(gatewayv1.TLSModeTerminate),
						CertificateRefs: []gatewayv1.SecretObjectReference{
							{
								Group: ptr.To(gatewayv1.Group("")),
								Kind:  ptr.To(gatewayv1.Kind("Secret")),
								Name:  gatewayv1.ObjectName(ts.Spec.TLS.Secret),
							},
						},
					},
				})

				tlsRoute := gatewayv1.TLSRoute{
					ObjectMeta: metav1.ObjectMeta{
						Name:      ts.Name,
						Namespace: ts.Namespace,
					},
					Spec: gatewayv1.TLSRouteSpec{
						CommonRouteSpec: gatewayv1.CommonRouteSpec{
							ParentRefs: []gatewayv1.ParentReference{parentRef},
						},
						Hostnames: hostnames,
						Rules: []gatewayv1.TLSRouteRule{
							{
								BackendRefs: []gatewayv1.BackendRef{backendRef},
							},
						},
					},
				}
				tlsRoute.SetGroupVersionKind(common.TLSRouteGVK)
				pIR.TLSRoutes[tsKey] = tlsRoute
			} else {
				upsertGatewayListener(&gwCtx.Gateway, gatewayv1.Listener{
					Name:     listenerName,
					Port:     port,
					Protocol: gatewayv1.TCPProtocolType,
				})

				tcpRoute := gatewayv1alpha2.TCPRoute{
					TypeMeta: metav1.TypeMeta{
						APIVersion: gatewayv1alpha2.GroupVersion.String(),
						Kind:       "TCPRoute",
					},
					ObjectMeta: metav1.ObjectMeta{
						Name:      ts.Name,
						Namespace: ts.Namespace,
					},
					Spec: gatewayv1alpha2.TCPRouteSpec{
						CommonRouteSpec: gatewayv1.CommonRouteSpec{
							ParentRefs: []gatewayv1.ParentReference{parentRef},
						},
						Rules: []gatewayv1alpha2.TCPRouteRule{
							{
								BackendRefs: []gatewayv1.BackendRef{backendRef},
							},
						},
					},
				}
				pIR.TCPRoutes[tsKey] = tcpRoute
			}

		case "UDP":
			upsertGatewayListener(&gwCtx.Gateway, gatewayv1.Listener{
				Name:     listenerName,
				Port:     port,
				Protocol: gatewayv1.UDPProtocolType,
			})

			udpRoute := gatewayv1alpha2.UDPRoute{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1alpha2.GroupVersion.String(),
					Kind:       "UDPRoute",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      ts.Name,
					Namespace: ts.Namespace,
				},
				Spec: gatewayv1alpha2.UDPRouteSpec{
					CommonRouteSpec: gatewayv1.CommonRouteSpec{
						ParentRefs: []gatewayv1.ParentReference{parentRef},
					},
					Rules: []gatewayv1alpha2.UDPRouteRule{
						{
							BackendRefs: []gatewayv1.BackendRef{backendRef},
						},
					},
				},
			}
			pIR.UDPRoutes[tsKey] = udpRoute

		default:
			notify(notifications.WarningNotification, fmt.Sprintf("TransportServer listener protocol %q is not supported", proto), ts)
		}

		pIR.Gateways[types.NamespacedName{Namespace: ts.Namespace, Name: gwName}] = *gwCtx
	}
}

func resolveTSListener(
	notify notifications.NotifyFunc,
	ts *crds.TransportServer,
	globalListeners map[string]crds.GlobalListener,
) (gatewayv1.PortNumber, string, bool) {
	proto := strings.ToUpper(strings.TrimSpace(ts.Spec.Listener.Protocol))
	name := strings.TrimSpace(ts.Spec.Listener.Name)

	if name == crds.TLSPassthroughListenerName && (proto == "" || proto == crds.TLSPassthroughListenerProtocol) {
		if gl, ok := globalListeners[name]; ok && gl.Port > 0 {
			return gatewayv1.PortNumber(gl.Port), crds.TLSPassthroughListenerProtocol, true
		}
		return 443, crds.TLSPassthroughListenerProtocol, true
	}

	gl, ok := globalListeners[name]
	if !ok || gl.Port <= 0 {
		notify(
			notifications.ErrorNotification,
			fmt.Sprintf("TransportServer %s/%s listener %q was not found in GlobalConfiguration; skipping", ts.Namespace, ts.Name, name),
			ts,
		)
		return 0, "", false
	}

	if proto == "" {
		proto = strings.ToUpper(strings.TrimSpace(gl.Protocol))
	}
	return gatewayv1.PortNumber(gl.Port), proto, true
}

func buildTSListenerName(ts *crds.TransportServer, proto string, port gatewayv1.PortNumber) gatewayv1.SectionName {
	base := ts.Spec.Listener.Name
	if base == "" {
		base = fmt.Sprintf("%s-%d", strings.ToLower(proto), port)
	}
	base = strings.ToLower(strings.ReplaceAll(base, "_", "-"))
	if ts.Spec.Host != "" && (proto == crds.TLSPassthroughListenerProtocol || (ts.Spec.TLS != nil && ts.Spec.TLS.Secret != "")) {
		return gatewayv1.SectionName(fmt.Sprintf("%s-%s", common.NameFromHost(ts.Spec.Host), base))
	}
	return gatewayv1.SectionName(base)
}

func warnUnsupportedTSFields(notify notifications.NotifyFunc, ts *crds.TransportServer) {
	if ts.Spec.ServerSnippets != "" || ts.Spec.StreamSnippets != "" {
		notify(notifications.WarningNotification, "TransportServer snippets (serverSnippets / streamSnippets) are outside Gateway API scope and were omitted", ts)
	}
	if ts.Spec.UpstreamParameters != nil {
		notify(notifications.WarningNotification, "TransportServer spec.upstreamParameters has no Gateway API equivalent", ts)
	}
	if ts.Spec.SessionParameters != nil {
		notify(notifications.WarningNotification, "TransportServer spec.sessionParameters has no Gateway API equivalent", ts)
	}
}

func warnUnsupportedTSUpstreamFields(notify notifications.NotifyFunc, ts *crds.TransportServer, u crds.TransportServerUpstream) {
	var unsupported []string
	if u.LoadBalancingMethod != "" {
		unsupported = append(unsupported, "loadBalancingMethod")
	}
	if u.MaxFails != nil || u.FailTimeout != "" {
		unsupported = append(unsupported, "maxFails/failTimeout")
	}
	if u.MaxConns != nil {
		unsupported = append(unsupported, "maxConns")
	}
	if u.HealthCheck != nil && u.HealthCheck.Enabled {
		unsupported = append(unsupported, "healthCheck")
	}
	if u.Backup != "" {
		unsupported = append(unsupported, "backup")
	}
	if len(unsupported) > 0 {
		notify(
			notifications.WarningNotification,
			fmt.Sprintf("TransportServer upstream %q fields [%s] have no Gateway API equivalent", u.Name, strings.Join(unsupported, ", ")),
			ts,
		)
	}
}
