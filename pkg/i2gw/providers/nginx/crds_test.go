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

package nginx_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw"
	_ "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/emitters/nginx"
	_ "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/emitters/standard"
	_ "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/nginx"
)

func TestVirtualServerAndVSRAndPoliciesEndToEnd(t *testing.T) {
	t.Parallel()

	manifest := `
apiVersion: k8s.nginx.org/v1
kind: GlobalConfiguration
metadata:
  name: nginx-configuration
  namespace: nginx-ingress
spec:
  listeners:
  - name: custom-http
    port: 8080
    protocol: HTTP
  - name: custom-https
    port: 8443
    protocol: HTTPS
    ssl: true
---
apiVersion: k8s.nginx.org/v1
kind: Policy
metadata:
  name: allow-internal
  namespace: default
spec:
  accessControl:
    allow:
    - 10.0.0.0/8
---
apiVersion: k8s.nginx.org/v1
kind: Policy
metadata:
  name: cors-pol
  namespace: default
spec:
  cors:
    allowOrigin:
    - https://app.example.com
    allowMethods:
    - GET
    - POST
    allowCredentials: true
    maxAge: 3600
---
apiVersion: k8s.nginx.org/v1
kind: Policy
metadata:
  name: hsts-pol
  namespace: default
spec:
  hsts:
    maxAge: 31536000
    includeSubDomains: true
    preload: true
---
apiVersion: k8s.nginx.org/v1
kind: Policy
metadata:
  name: ingress-mtls
  namespace: default
spec:
  ingressMTLS:
    clientCertSecret: client-ca
    verifyClient: "on"
---
apiVersion: k8s.nginx.org/v1
kind: Policy
metadata:
  name: egress-mtls
  namespace: default
spec:
  egressMTLS:
    tlsSecret: backend-client-cert
    trustedCertSecret: backend-ca
    sslName: backend.internal
---
apiVersion: k8s.nginx.org/v1
kind: Policy
metadata:
  name: ext-auth
  namespace: default
spec:
  externalAuth:
    authURI: /authz
    authServiceName: auth-ns/auth-svc
    authServicePorts:
    - 9000
    authResponseHeaders:
    - X-Auth-User
---
apiVersion: k8s.nginx.org/v1
kind: Policy
metadata:
  name: rate-limit-unsupported
  namespace: default
spec:
  rateLimit:
    rate: 10r/s
    key: ${binary_remote_addr}
    zoneSize: 10m
---
apiVersion: k8s.nginx.org/v1
kind: VirtualServer
metadata:
  name: cafe
  namespace: default
spec:
  host: cafe.example.com
  listener:
    http: custom-http
    https: custom-https
  tls:
    secret: cafe-tls
    redirect:
      enable: true
      code: 302
  policies:
  - name: ingress-mtls
  - name: hsts-pol
  - name: rate-limit-unsupported
  upstreams:
  - name: tea
    service: tea-svc
    port: 80
    client-max-body-size: 16m
    client-body-buffer-size: 32k
    sessionCookie:
      enable: true
      name: srv_id
      expires: 1h
  - name: tea-v2
    service: tea-v2-svc
    port: 80
    client-max-body-size: 16m
    client-body-buffer-size: 32k
  - name: admin
    service: admin-svc
    port: 8443
    tls:
      enable: true
  - name: grpc-greeter
    service: greeter-svc
    port: 50051
    type: grpc
  routes:
  - path: /tea
    policies:
    - name: cors-pol
    matches:
    - conditions:
      - header: X-Version
        value: v2
      - argument: debug
        value: "1"
      - cookie: user
        value: tester
      - variable: $request_method
        value: POST
      action:
        pass: tea-v2
    splits:
    - weight: 80
      action:
        pass: tea
    - weight: 20
      action:
        pass: tea-v2
  - path: /admin
    policies:
    - name: allow-internal
    - name: egress-mtls
    - name: ext-auth
    action:
      proxy:
        upstream: admin
        rewritePath: /v1/admin
        requestHeaders:
          set:
          - name: X-Env
            value: prod
        responseHeaders:
          hide:
          - X-Internal
          add:
          - name: X-Served-By
            value: nic
  - path: = /legacy
    action:
      redirect:
        url: https://new.example.com:8443/modern
        code: 301
  - path: /helloworld.Greeter/SayHello
    action:
      pass: grpc-greeter
  - path: /coffee
    route: coffee-ns/coffee-vsr
---
apiVersion: k8s.nginx.org/v1
kind: VirtualServerRoute
metadata:
  name: coffee-vsr
  namespace: coffee-ns
spec:
  host: cafe.example.com
  upstreams:
  - name: coffee
    service: coffee-svc
    port: 8080
  subroutes:
  - path: /coffee/latte
    action:
      pass: coffee
`

	res, report, err := i2gw.ToGatewayAPIResources(
		context.Background(),
		"",
		strings.NewReader(manifest),
		[]string{"nginx"},
		"nginx",
		nil,
		true,
		true,
	)
	require.NoError(t, err)
	require.Len(t, res, 1)
	gwRes := res[0]

	// 1. Gateway with custom ports, TLS secret, Frontend mTLS (PerPort 8443), Backend TLS client cert, and cross-NS AllowedRoutes.
	gw, ok := gwRes.Gateways[types.NamespacedName{Namespace: "default", Name: "nginx"}]
	require.True(t, ok, "expected Gateway default/nginx")
	assert.Equal(t, gatewayv1.ObjectName("nginx"), gw.Spec.GatewayClassName)
	require.Len(t, gw.Spec.Listeners, 2)
	assert.Equal(t, gatewayv1.PortNumber(8080), gw.Spec.Listeners[0].Port)
	assert.Equal(t, gatewayv1.PortNumber(8443), gw.Spec.Listeners[1].Port)
	require.NotNil(t, gw.Spec.Listeners[1].AllowedRoutes)
	assert.Equal(t, gatewayv1.NamespacesFromAll, *gw.Spec.Listeners[1].AllowedRoutes.Namespaces.From)

	require.NotNil(t, gw.Spec.TLS)
	require.NotNil(t, gw.Spec.TLS.Frontend)
	require.Len(t, gw.Spec.TLS.Frontend.PerPort, 1)
	assert.Equal(t, gatewayv1.PortNumber(8443), gw.Spec.TLS.Frontend.PerPort[0].Port)
	assert.Equal(t, gatewayv1.ObjectName("client-ca"), gw.Spec.TLS.Frontend.PerPort[0].TLS.Validation.CACertificateRefs[0].Name)
	require.NotNil(t, gw.Spec.TLS.Backend)
	assert.Equal(t, gatewayv1.ObjectName("backend-client-cert"), gw.Spec.TLS.Backend.ClientCertificateRef.Name)

	// 2. Dedicated SSL redirect HTTPRoute on HTTP listener.
	redRoute, ok := gwRes.HTTPRoutes[types.NamespacedName{Namespace: "default", Name: "cafe-ssl-redirect"}]
	require.True(t, ok, "expected SSL redirect HTTPRoute")
	assert.Equal(t, 302, *redRoute.Spec.Rules[0].Filters[0].RequestRedirect.StatusCode)

	// 3. Route partitioning:
	//    - "cafe": /tea rules (with 16m/32k bodySize)
	//    - "cafe-route-1": /admin rule (with allow-internal AccessPolicy)
	//    - "cafe-route-2": = /legacy redirect rule (no bodySize or AccessPolicy)
	teaRoute, ok := gwRes.HTTPRoutes[types.NamespacedName{Namespace: "default", Name: "cafe"}]
	require.True(t, ok, "expected primary HTTPRoute default/cafe")
	require.Len(t, teaRoute.Spec.Rules, 2, "expected content match rule + weighted split rule")
	assert.Nil(t, teaRoute.Spec.Rules[0].Name, "rule name should not be populated for NGF")
	assert.Equal(t, gatewayv1.HTTPMethod("POST"), *teaRoute.Spec.Rules[0].Matches[0].Method)
	require.Len(t, teaRoute.Spec.Rules[1].BackendRefs, 2)
	assert.Equal(t, int32(80), *teaRoute.Spec.Rules[1].BackendRefs[0].Weight)
	assert.Equal(t, int32(20), *teaRoute.Spec.Rules[1].BackendRefs[1].Weight)
	require.NotNil(t, teaRoute.Spec.Rules[1].SessionPersistence)

	adminRoute, ok := gwRes.HTTPRoutes[types.NamespacedName{Namespace: "default", Name: "cafe-route-1"}]
	require.True(t, ok, "expected partitioned HTTPRoute default/cafe-route-1 for /admin")
	require.Len(t, adminRoute.Spec.Rules, 1)

	legacyRoute, ok := gwRes.HTTPRoutes[types.NamespacedName{Namespace: "default", Name: "cafe-route-2"}]
	require.True(t, ok, "expected partitioned HTTPRoute default/cafe-route-2 for /legacy")
	require.Len(t, legacyRoute.Spec.Rules, 1)

	// 4. Delegated cross-namespace VirtualServerRoute -> HTTPRoute in coffee-ns.
	coffeeRoute, ok := gwRes.HTTPRoutes[types.NamespacedName{Namespace: "coffee-ns", Name: "coffee-vsr"}]
	require.True(t, ok, "expected delegated VSR HTTPRoute in coffee-ns")
	require.NotNil(t, coffeeRoute.Spec.ParentRefs[0].Namespace)
	assert.Equal(t, gatewayv1.Namespace("default"), *coffeeRoute.Spec.ParentRefs[0].Namespace)

	// 5. GRPCRoute from upstream type: grpc.
	grpcRoute, ok := gwRes.GRPCRoutes[types.NamespacedName{Namespace: "default", Name: "cafe-grpc"}]
	require.True(t, ok, "expected GRPCRoute default/cafe-grpc")
	assert.Equal(t, "helloworld.Greeter", *grpcRoute.Spec.Rules[0].Matches[0].Method.Service)
	assert.Equal(t, "SayHello", *grpcRoute.Spec.Rules[0].Matches[0].Method.Method)

	// 6. BackendTLSPolicy from EgressMTLS + ReferenceGrant for cross-NS ExternalAuth service.
	btls, ok := gwRes.BackendTLSPolicies[types.NamespacedName{Namespace: "default", Name: "admin-svc-backend-tls"}]
	require.True(t, ok, "expected BackendTLSPolicy for admin-svc")
	assert.Equal(t, gatewayv1.PreciseHostname("backend.internal"), btls.Spec.Validation.Hostname)
	_, hasRefGrant := gwRes.ReferenceGrants[types.NamespacedName{Namespace: "auth-ns", Name: "allow-httproute-default-to-service"}]
	assert.True(t, hasRefGrant, "expected cross-namespace ReferenceGrant in auth-ns")

	// 7. NGINX GatewayExtensions: ClientSettingsPolicy targeting "cafe" + AccessPolicy targeting "cafe-route-1".
	require.Len(t, gwRes.GatewayExtensions, 2)
	var gotCSP, gotAP bool
	for _, ext := range gwRes.GatewayExtensions {
		switch ext.GetKind() {
		case "ClientSettingsPolicy":
			gotCSP = true
			target, _, _ := unstructured.NestedString(ext.Object, "spec", "targetRef", "name")
			maxS, _, _ := unstructured.NestedString(ext.Object, "spec", "body", "maxSize")
			bufS, _, _ := unstructured.NestedString(ext.Object, "spec", "body", "bufferSize")
			assert.Equal(t, "cafe", target)
			assert.Equal(t, "16m", maxS)
			assert.Equal(t, "32k", bufS)
		case "AccessPolicy":
			gotAP = true
			action, _, _ := unstructured.NestedString(ext.Object, "spec", "action")
			assert.Equal(t, "Allow", action)
		}
	}
	assert.True(t, gotCSP, "expected ClientSettingsPolicy extension")
	assert.True(t, gotAP, "expected AccessPolicy extension")

	// 8. Unsupported RateLimit policy produced a notification.
	notifs := report.Notifications()
	var foundRateLimitWarn bool
	for _, list := range notifs {
		for _, n := range list {
			if strings.Contains(n.Message, "Policy spec.rateLimit") {
				foundRateLimitWarn = true
			}
		}
	}
	assert.True(t, foundRateLimitWarn, "expected warning notification for unsupported Policy spec.rateLimit")
}

func TestTransportServersAndBufferedFileServicePorts(t *testing.T) {
	t.Parallel()

	manifest := `
apiVersion: v1
kind: Service
metadata:
  name: web-svc
  namespace: default
spec:
  ports:
  - name: http-web
    port: 8081
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: web-ing
  namespace: default
spec:
  ingressClassName: nginx
  rules:
  - host: web.example.com
    http:
      paths:
      - path: /
        pathType: Prefix
        backend:
          service:
            name: web-svc
            port:
              name: http-web
---
apiVersion: k8s.nginx.org/v1
kind: GlobalConfiguration
metadata:
  name: nginx-configuration
  namespace: default
spec:
  listeners:
  - name: tcp-db
    port: 5432
    protocol: TCP
  - name: tls-term
    port: 6443
    protocol: TCP
    ssl: true
  - name: dns-udp
    port: 5353
    protocol: UDP
---
apiVersion: k8s.nginx.org/v1
kind: TransportServer
metadata:
  name: passthrough-ts
  namespace: default
spec:
  listener:
    name: tls-passthrough
    protocol: TLS_PASSTHROUGH
  host: secure.example.com
  upstreams:
  - name: app
    service: secure-svc
    port: 8443
  action:
    pass: app
---
apiVersion: k8s.nginx.org/v1
kind: TransportServer
metadata:
  name: tls-term-ts
  namespace: default
spec:
  listener:
    name: tls-term
    protocol: TCP
  host: db-tls.example.com
  tls:
    secret: db-tls-secret
  upstreams:
  - name: db
    service: db-svc
    port: 5432
  action:
    pass: db
---
apiVersion: k8s.nginx.org/v1
kind: TransportServer
metadata:
  name: postgres-ts
  namespace: default
spec:
  listener:
    name: tcp-db
    protocol: TCP
  upstreams:
  - name: db
    service: db-svc
    port: 5432
  action:
    pass: db
---
apiVersion: k8s.nginx.org/v1
kind: TransportServer
metadata:
  name: dns-ts
  namespace: default
spec:
  listener:
    name: dns-udp
    protocol: UDP
  upstreams:
  - name: dns
    service: dns-svc
    port: 53
  action:
    pass: dns
`

	res, _, err := i2gw.ToGatewayAPIResources(
		context.Background(),
		"",
		strings.NewReader(manifest),
		[]string{"nginx"},
		"nginx",
		nil,
		true,
		true,
	)
	require.NoError(t, err)
	require.Len(t, res, 1)
	gwRes := res[0]

	// Named Service port resolved from buffered file stream!
	ingRoute, ok := gwRes.HTTPRoutes[types.NamespacedName{Namespace: "default", Name: "web-ing-web-example-com"}]
	require.True(t, ok)
	require.NotNil(t, ingRoute.Spec.Rules[0].BackendRefs[0].Port)
	assert.Equal(t, gatewayv1.PortNumber(8081), *ingRoute.Spec.Rules[0].BackendRefs[0].Port)

	// Passthrough TLSRoute, Terminate TLSRoute, TCPRoute, and UDPRoute all emitted!
	require.Contains(t, gwRes.TLSRoutes, types.NamespacedName{Namespace: "default", Name: "passthrough-ts"})
	require.Contains(t, gwRes.TLSRoutes, types.NamespacedName{Namespace: "default", Name: "tls-term-ts"})
	require.Contains(t, gwRes.TCPRoutes, types.NamespacedName{Namespace: "default", Name: "postgres-ts"})
	require.Contains(t, gwRes.UDPRoutes, types.NamespacedName{Namespace: "default", Name: "dns-ts"})
}

func TestVirtualServerPolicySecurityEdgeCases(t *testing.T) {
	t.Parallel()

	manifest := `
apiVersion: k8s.nginx.org/v1
kind: Policy
metadata: {name: deny-a, namespace: default}
spec:
  accessControl: {deny: [1.1.1.1]}
---
apiVersion: k8s.nginx.org/v1
kind: Policy
metadata: {name: deny-b, namespace: default}
spec:
  accessControl: {deny: [2.2.2.2]}
---
apiVersion: k8s.nginx.org/v1
kind: Policy
metadata: {name: allow-internal, namespace: default}
spec:
  accessControl: {allow: [10.0.0.0/8]}
---
apiVersion: k8s.nginx.org/v1
kind: Policy
metadata: {name: egress, namespace: default}
spec:
  egressMTLS: {tlsSecret: client-cert}
---
apiVersion: k8s.nginx.org/v1
kind: Policy
metadata: {name: mtls, namespace: default}
spec:
  ingressMTLS: {clientCertSecret: client-ca}
---
apiVersion: k8s.nginx.org/v1
kind: VirtualServer
metadata: {name: cafe, namespace: default}
spec:
  host: cafe.example.com
  tls: {secret: cafe-tls}
  policies: [{name: deny-a}, {name: deny-b}, {name: mtls}]
  upstreams:
  - {name: tea, service: tea, port: 80}
  - {name: greeter, service: greeter, port: 50051, type: grpc}
  routes:
  - path: /tea
    action: {pass: tea}
  - path: /admin
    policies: [{name: allow-internal}]
    action: {pass: tea}
  - path: /helloworld.Greeter
    matches:
    - conditions: [{header: x-version, value: v2}]
      action: {pass: greeter}
    action: {pass: greeter}
  - path: /coffee
    policies: [{name: egress}]
    route: coffee
---
apiVersion: k8s.nginx.org/v1
kind: VirtualServerRoute
metadata: {name: coffee, namespace: default}
spec:
  host: cafe.example.com
  upstreams:
  - {name: coffee, service: coffee, port: 443, tls: {enable: true}}
  subroutes:
  - path: /coffee
    action: {pass: coffee}
---
apiVersion: k8s.nginx.org/v1
kind: VirtualServer
metadata: {name: other, namespace: default}
spec:
  host: other.example.com
  tls: {secret: other-tls}
  upstreams:
  - {name: web, service: web, port: 80}
  routes:
  - path: /
    action: {pass: web}
`

	res, report, err := i2gw.ToGatewayAPIResources(context.Background(), "", strings.NewReader(manifest), []string{"nginx"}, "nginx", nil, true, true)
	require.NoError(t, err)
	require.Len(t, res, 1)
	gwRes := res[0]

	// accessControl entries in one list add up; a route-level accessControl replaces the spec-level one.
	accessPolicies := map[string][]string{}
	for _, ext := range gwRes.GatewayExtensions {
		if ext.GetKind() != "AccessPolicy" {
			continue
		}
		action, _, _ := unstructured.NestedString(ext.Object, "spec", "action")
		rules, _, _ := unstructured.NestedSlice(ext.Object, "spec", "rules")
		var addrs []string
		for _, r := range rules {
			addr, _, _ := unstructured.NestedString(r.(map[string]interface{}), "source", "ipAddress", "address")
			addrs = append(addrs, addr)
		}
		accessPolicies[ext.GetName()+"/"+action] = addrs
	}
	assert.Equal(t, map[string][]string{
		"cafe-access/Deny":          {"1.1.1.1", "2.2.2.2"},
		"cafe-route-1-access/Allow": {"10.0.0.0/8"},
		"coffee-access/Deny":        {"1.1.1.1", "2.2.2.2"},
	}, accessPolicies)

	// Egress client certificate from a policy inherited by a VirtualServerRoute reaches the Gateway.
	gw := gwRes.Gateways[types.NamespacedName{Namespace: "default", Name: "nginx"}]
	require.NotNil(t, gw.Spec.TLS)
	require.NotNil(t, gw.Spec.TLS.Backend)
	assert.Equal(t, gatewayv1.ObjectName("client-cert"), gw.Spec.TLS.Backend.ClientCertificateRef.Name)

	// gRPC keeps header match conditions.
	grpcRoute, ok := gwRes.GRPCRoutes[types.NamespacedName{Namespace: "default", Name: "cafe-grpc"}]
	require.True(t, ok)
	require.Len(t, grpcRoute.Spec.Rules, 2)
	require.Len(t, grpcRoute.Spec.Rules[0].Matches[0].Headers, 1)
	assert.Equal(t, "v2", grpcRoute.Spec.Rules[0].Matches[0].Headers[0].Value)
	assert.Empty(t, grpcRoute.Spec.Rules[1].Matches[0].Headers)

	var messages []string
	for _, list := range report.Notifications() {
		for _, n := range list {
			messages = append(messages, n.Message)
		}
	}
	all := strings.Join(messages, "\n")
	assert.Contains(t, all, "not converted for gRPC upstreams")
	assert.Contains(t, all, "applies to every TLS listener on port 443")
}
