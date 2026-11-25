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

package crds

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	Group   = "k8s.nginx.org"
	Version = "v1"

	VirtualServerKind       = "VirtualServer"
	VirtualServerRouteKind  = "VirtualServerRoute"
	TransportServerKind     = "TransportServer"
	GlobalConfigurationKind = "GlobalConfiguration"
	PolicyKind              = "Policy"

	TLSPassthroughListenerName     = "tls-passthrough"
	TLSPassthroughListenerProtocol = "TLS_PASSTHROUGH"
)

var (
	SchemeGroupVersion = schema.GroupVersion{Group: Group, Version: Version}

	VirtualServerGVK       = SchemeGroupVersion.WithKind(VirtualServerKind)
	VirtualServerRouteGVK  = SchemeGroupVersion.WithKind(VirtualServerRouteKind)
	TransportServerGVK     = SchemeGroupVersion.WithKind(TransportServerKind)
	GlobalConfigurationGVK = SchemeGroupVersion.WithKind(GlobalConfigurationKind)
)

// VirtualServer represents a k8s.nginx.org/v1 VirtualServer custom resource.
type VirtualServer struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              VirtualServerSpec `json:"spec"`
}

func (in *VirtualServer) DeepCopyObject() runtime.Object {
	if in == nil {
		return nil
	}
	out := *in
	out.ObjectMeta = *in.ObjectMeta.DeepCopy()
	return &out
}

type VirtualServerSpec struct {
	IngressClass     string                 `json:"ingressClassName,omitempty"`
	Host             string                 `json:"host,omitempty"`
	Listener         *VirtualServerListener `json:"listener,omitempty"`
	TLS              *TLS                   `json:"tls,omitempty"`
	Gunzip           bool                   `json:"gunzip,omitempty"`
	HTTP2            *bool                  `json:"http2,omitempty"`
	Policies         []PolicyReference      `json:"policies,omitempty"`
	Upstreams        []Upstream             `json:"upstreams,omitempty"`
	Routes           []Route                `json:"routes,omitempty"`
	HTTPSnippets     string                 `json:"http-snippets,omitempty"`
	ServerSnippets   string                 `json:"server-snippets,omitempty"`
	AddHeaderInherit string                 `json:"add-header-inherit,omitempty"`
	Dos              string                 `json:"dos,omitempty"`
	ExternalDNS      ExternalDNS            `json:"externalDNS,omitempty"`
}

type VirtualServerListener struct {
	HTTP  string `json:"http,omitempty"`
	HTTPS string `json:"https,omitempty"`
}

type ExternalDNS struct {
	Enable bool `json:"enable,omitempty"`
}

type PolicyReference struct {
	Name      string `json:"name,omitempty"`
	Namespace string `json:"namespace,omitempty"`
}

type TLS struct {
	Secret      string       `json:"secret,omitempty"`
	Redirect    *TLSRedirect `json:"redirect,omitempty"`
	CertManager *CertManager `json:"cert-manager,omitempty"`
}

type TLSRedirect struct {
	Enable  bool   `json:"enable,omitempty"`
	Code    *int   `json:"code,omitempty"`
	BasedOn string `json:"basedOn,omitempty"`
}

type CertManager struct {
	ClusterIssuer string `json:"cluster-issuer,omitempty"`
	Issuer        string `json:"issuer,omitempty"`
	CommonName    string `json:"common-name,omitempty"`
}

type Upstream struct {
	Name                     string            `json:"name,omitempty"`
	Service                  string            `json:"service,omitempty"`
	Subselector              map[string]string `json:"subselector,omitempty"`
	Port                     uint16            `json:"port,omitempty"`
	LBMethod                 string            `json:"lb-method,omitempty"`
	FailTimeout              string            `json:"fail-timeout,omitempty"`
	MaxFails                 *int              `json:"max-fails,omitempty"`
	MaxConns                 *int              `json:"max-conns,omitempty"`
	Keepalive                *int              `json:"keepalive,omitempty"`
	ProxyHTTPVersion         string            `json:"proxy-http-version,omitempty"`
	ProxyConnectTimeout      string            `json:"connect-timeout,omitempty"`
	ProxyReadTimeout         string            `json:"read-timeout,omitempty"`
	ProxySendTimeout         string            `json:"send-timeout,omitempty"`
	ProxyNextUpstream        string            `json:"next-upstream,omitempty"`
	ProxyNextUpstreamTimeout string            `json:"next-upstream-timeout,omitempty"`
	ProxyNextUpstreamTries   int               `json:"next-upstream-tries,omitempty"`
	ProxyBuffering           *bool             `json:"buffering,omitempty"`
	ProxyBuffers             *UpstreamBuffers  `json:"buffers,omitempty"`
	ProxyBufferSize          string            `json:"buffer-size,omitempty"`
	ProxyBusyBuffersSize     string            `json:"busy-buffers-size,omitempty"`
	ClientMaxBodySize        string            `json:"client-max-body-size,omitempty"`
	ClientBodyBufferSize     string            `json:"client-body-buffer-size,omitempty"`
	TLS                      UpstreamTLS       `json:"tls,omitempty"`
	HealthCheck              *HealthCheck      `json:"healthCheck,omitempty"`
	SlowStart                string            `json:"slow-start,omitempty"`
	Queue                    *UpstreamQueue    `json:"queue,omitempty"`
	SessionCookie            *SessionCookie    `json:"sessionCookie,omitempty"`
	UseClusterIP             bool              `json:"use-cluster-ip,omitempty"`
	NTLM                     bool              `json:"ntlm,omitempty"`
	Type                     string            `json:"type,omitempty"`
	Backup                   string            `json:"backup,omitempty"`
	BackupPort               *uint16           `json:"backupPort,omitempty"`
}

type UpstreamBuffers struct {
	Number int    `json:"number,omitempty"`
	Size   string `json:"size,omitempty"`
}

type UpstreamTLS struct {
	Enable bool `json:"enable,omitempty"`
}

type HealthCheck struct {
	Enable bool `json:"enable,omitempty"`
}

type UpstreamQueue struct {
	Size    int    `json:"size,omitempty"`
	Timeout string `json:"timeout,omitempty"`
}

type SessionCookie struct {
	Enable   bool   `json:"enable,omitempty"`
	Name     string `json:"name,omitempty"`
	Path     string `json:"path,omitempty"`
	Expires  string `json:"expires,omitempty"`
	Domain   string `json:"domain,omitempty"`
	HTTPOnly bool   `json:"httpOnly,omitempty"`
	Secure   bool   `json:"secure,omitempty"`
	SameSite string `json:"samesite,omitempty"`
}

type Route struct {
	Path             string                `json:"path,omitempty"`
	Policies         []PolicyReference     `json:"policies,omitempty"`
	Route            string                `json:"route,omitempty"`
	RouteSelector    *metav1.LabelSelector `json:"routeSelector,omitempty"`
	Action           *Action               `json:"action,omitempty"`
	Splits           []Split               `json:"splits,omitempty"`
	Matches          []Match               `json:"matches,omitempty"`
	ErrorPages       []ErrorPage           `json:"errorPages,omitempty"`
	LocationSnippets string                `json:"location-snippets,omitempty"`
	Dos              string                `json:"dos,omitempty"`
}

type Action struct {
	Pass     string          `json:"pass,omitempty"`
	Redirect *ActionRedirect `json:"redirect,omitempty"`
	Return   *ActionReturn   `json:"return,omitempty"`
	Proxy    *ActionProxy    `json:"proxy,omitempty"`
}

type ActionRedirect struct {
	URL  string `json:"url,omitempty"`
	Code int    `json:"code,omitempty"`
}

type ActionReturn struct {
	Code    int      `json:"code,omitempty"`
	Type    string   `json:"type,omitempty"`
	Body    string   `json:"body,omitempty"`
	Headers []Header `json:"headers,omitempty"`
}

type ActionProxy struct {
	Upstream        string                `json:"upstream,omitempty"`
	RewritePath     string                `json:"rewritePath,omitempty"`
	RequestHeaders  *ProxyRequestHeaders  `json:"requestHeaders,omitempty"`
	ResponseHeaders *ProxyResponseHeaders `json:"responseHeaders,omitempty"`
}

type ProxyRequestHeaders struct {
	Pass *bool    `json:"pass,omitempty"`
	Set  []Header `json:"set,omitempty"`
}

type ProxyResponseHeaders struct {
	Hide   []string    `json:"hide,omitempty"`
	Pass   []string    `json:"pass,omitempty"`
	Ignore []string    `json:"ignore,omitempty"`
	Add    []AddHeader `json:"add,omitempty"`
}

type Header struct {
	Name  string `json:"name,omitempty"`
	Value string `json:"value,omitempty"`
}

type AddHeader struct {
	Header `json:",inline"`
	Always bool `json:"always,omitempty"`
}

type Split struct {
	Weight int     `json:"weight,omitempty"`
	Action *Action `json:"action,omitempty"`
}

type Condition struct {
	Header   string `json:"header,omitempty"`
	Cookie   string `json:"cookie,omitempty"`
	Argument string `json:"argument,omitempty"`
	Variable string `json:"variable,omitempty"`
	Value    string `json:"value,omitempty"`
}

type Match struct {
	Conditions []Condition `json:"conditions,omitempty"`
	Action     *Action     `json:"action,omitempty"`
	Splits     []Split     `json:"splits,omitempty"`
}

type ErrorPage struct {
	Codes []int `json:"codes,omitempty"`
}

// VirtualServerRoute represents a k8s.nginx.org/v1 VirtualServerRoute custom resource.
type VirtualServerRoute struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              VirtualServerRouteSpec `json:"spec"`
}

func (in *VirtualServerRoute) DeepCopyObject() runtime.Object {
	if in == nil {
		return nil
	}
	out := *in
	out.ObjectMeta = *in.ObjectMeta.DeepCopy()
	return &out
}

type VirtualServerRouteSpec struct {
	IngressClass string     `json:"ingressClassName,omitempty"`
	Host         string     `json:"host,omitempty"`
	Upstreams    []Upstream `json:"upstreams,omitempty"`
	Subroutes    []Route    `json:"subroutes,omitempty"`
}

// GlobalConfiguration represents a k8s.nginx.org/v1 GlobalConfiguration custom resource.
type GlobalConfiguration struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              GlobalConfigurationSpec `json:"spec"`
}

func (in *GlobalConfiguration) DeepCopyObject() runtime.Object {
	if in == nil {
		return nil
	}
	out := *in
	out.ObjectMeta = *in.ObjectMeta.DeepCopy()
	return &out
}

type GlobalConfigurationSpec struct {
	Listeners []GlobalListener `json:"listeners,omitempty"`
}

type GlobalListener struct {
	Name     string `json:"name,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	Port     int    `json:"port,omitempty"`
	IPv4     string `json:"ipv4,omitempty"`
	IPv6     string `json:"ipv6,omitempty"`
	Ssl      bool   `json:"ssl,omitempty"`
}

// TransportServer represents a k8s.nginx.org/v1 TransportServer custom resource.
type TransportServer struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              TransportServerSpec `json:"spec"`
}

func (in *TransportServer) DeepCopyObject() runtime.Object {
	if in == nil {
		return nil
	}
	out := *in
	out.ObjectMeta = *in.ObjectMeta.DeepCopy()
	return &out
}

type TransportServerSpec struct {
	IngressClass       string                    `json:"ingressClassName,omitempty"`
	TLS                *TransportServerTLS       `json:"tls,omitempty"`
	Listener           TransportServerListener   `json:"listener,omitempty"`
	ServerSnippets     string                    `json:"serverSnippets,omitempty"`
	StreamSnippets     string                    `json:"streamSnippets,omitempty"`
	Host               string                    `json:"host,omitempty"`
	Upstreams          []TransportServerUpstream `json:"upstreams,omitempty"`
	UpstreamParameters *UpstreamParameters       `json:"upstreamParameters,omitempty"`
	SessionParameters  *SessionParameters        `json:"sessionParameters,omitempty"`
	Action             *TransportServerAction    `json:"action,omitempty"`
}

type TransportServerTLS struct {
	Secret string `json:"secret,omitempty"`
}

type TransportServerListener struct {
	Name     string `json:"name,omitempty"`
	Protocol string `json:"protocol,omitempty"`
}

type TransportServerUpstream struct {
	Name                string                      `json:"name,omitempty"`
	Service             string                      `json:"service,omitempty"`
	Port                int                         `json:"port,omitempty"`
	FailTimeout         string                      `json:"failTimeout,omitempty"`
	MaxFails            *int                        `json:"maxFails,omitempty"`
	MaxConns            *int                        `json:"maxConns,omitempty"`
	HealthCheck         *TransportServerHealthCheck `json:"healthCheck,omitempty"`
	LoadBalancingMethod string                      `json:"loadBalancingMethod,omitempty"`
	Backup              string                      `json:"backup,omitempty"`
	BackupPort          *uint16                     `json:"backupPort,omitempty"`
}

type TransportServerHealthCheck struct {
	Enabled bool `json:"enable,omitempty"`
}

type UpstreamParameters struct {
	UDPRequests         *int   `json:"udpRequests,omitempty"`
	UDPResponses        *int   `json:"udpResponses,omitempty"`
	ConnectTimeout      string `json:"connectTimeout,omitempty"`
	NextUpstream        bool   `json:"nextUpstream,omitempty"`
	NextUpstreamTimeout string `json:"nextUpstreamTimeout,omitempty"`
	NextUpstreamTries   int    `json:"nextUpstreamTries,omitempty"`
}

type SessionParameters struct {
	Timeout string `json:"timeout,omitempty"`
}

type TransportServerAction struct {
	Pass string `json:"pass,omitempty"`
}
