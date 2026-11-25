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

// Package crds holds minimal mirrors of the F5 NGINX Ingress Controller CRDs.
// Only the fields needed for conversion are declared, to avoid importing
// github.com/nginx/kubernetes-ingress.

package crds

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// PolicyGVK identifies k8s.nginx.org/v1 Policy. Readers must match the full GVK.
var PolicyGVK = schema.GroupVersionKind{Group: Group, Version: Version, Kind: PolicyKind}

// Policy mirrors the k8s.nginx.org/v1 Policy resource.
type Policy struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              PolicySpec `json:"spec"`
}

func (in *Policy) DeepCopyObject() runtime.Object {
	if in == nil {
		return nil
	}
	out := *in
	out.ObjectMeta = *in.ObjectMeta.DeepCopy()
	return &out
}

// PolicySpec mirrors Policy.spec.
type PolicySpec struct {
	IngressClass    string           `json:"ingressClassName,omitempty"`
	AccessControl   *AccessControl   `json:"accessControl,omitempty"`
	RateLimit       *RateLimit       `json:"rateLimit,omitempty"`
	ConnectionLimit *ConnectionLimit `json:"connectionLimit,omitempty"`
	JWTAuth         *JWTAuth         `json:"jwt,omitempty"`
	BasicAuth       *BasicAuth       `json:"basicAuth,omitempty"`
	IngressMTLS     *IngressMTLS     `json:"ingressMTLS,omitempty"`
	EgressMTLS      *EgressMTLS      `json:"egressMTLS,omitempty"`
	OIDC            *OIDC            `json:"oidc,omitempty"`
	OIDCNative      *OIDCNative      `json:"oidcNative,omitempty"`
	WAF             *WAF             `json:"waf,omitempty"`
	APIKey          *APIKey          `json:"apiKey,omitempty"`
	Cache           *Cache           `json:"cache,omitempty"`
	CORS            *CORS            `json:"cors,omitempty"`
	ExternalAuth    *ExternalAuth    `json:"externalAuth,omitempty"`
	HSTS            *HSTS            `json:"hsts,omitempty"`
}

type RateLimit struct {
	Rate       string              `json:"rate,omitempty"`
	Key        string              `json:"key,omitempty"`
	Delay      *int                `json:"delay,omitempty"`
	NoDelay    *bool               `json:"noDelay,omitempty"`
	Burst      *int                `json:"burst,omitempty"`
	ZoneSize   string              `json:"zoneSize,omitempty"`
	DryRun     *bool               `json:"dryRun,omitempty"`
	LogLevel   string              `json:"logLevel,omitempty"`
	RejectCode *int                `json:"rejectCode,omitempty"`
	Scale      bool                `json:"scale,omitempty"`
	Condition  *RateLimitCondition `json:"condition,omitempty"`
}

type RateLimitCondition struct {
	Default bool `json:"default,omitempty"`
}

type ConnectionLimit struct {
	Connections int    `json:"connections,omitempty"`
	Key         string `json:"key,omitempty"`
	ZoneSize    string `json:"zoneSize,omitempty"`
	RejectCode  *int   `json:"rejectCode,omitempty"`
	LogLevel    string `json:"logLevel,omitempty"`
	DryRun      bool   `json:"dryRun,omitempty"`
	Scale       bool   `json:"scale,omitempty"`
}

type JWTAuth struct {
	Realm             string `json:"realm,omitempty"`
	Secret            string `json:"secret,omitempty"`
	Token             string `json:"token,omitempty"`
	JwksURI           string `json:"jwksURI,omitempty"`
	KeyCache          string `json:"keyCache,omitempty"`
	SNIEnabled        bool   `json:"sniEnabled,omitempty"`
	SNIName           string `json:"sniName,omitempty"`
	SSLVerify         bool   `json:"sslVerify,omitempty"`
	TrustedCertSecret string `json:"trustedCertSecret,omitempty"`
	SSLVerifyDepth    *int   `json:"sslVerifyDepth,omitempty"`
}

type BasicAuth struct {
	Realm  string `json:"realm,omitempty"`
	Secret string `json:"secret,omitempty"`
}

type OIDC struct {
	AuthEndpoint          string   `json:"authEndpoint,omitempty"`
	TokenEndpoint         string   `json:"tokenEndpoint,omitempty"`
	JWKSURI               string   `json:"jwksURI,omitempty"`
	ClientID              string   `json:"clientID,omitempty"`
	ClientSecret          string   `json:"clientSecret,omitempty"` //nolint:gosec // K8s Secret name reference
	Scope                 string   `json:"scope,omitempty"`
	RedirectURI           string   `json:"redirectURI,omitempty"`
	EndSessionEndpoint    string   `json:"endSessionEndpoint,omitempty"`
	PostLogoutRedirectURI string   `json:"postLogoutRedirectURI,omitempty"`
	AuthExtraArgs         []string `json:"authExtraArgs,omitempty"`
	AccessTokenEnable     bool     `json:"accessTokenEnable,omitempty"`
	PKCEEnable            bool     `json:"pkceEnable,omitempty"`
	SSLVerify             bool     `json:"sslVerify,omitempty"`
	TrustedCertSecret     string   `json:"trustedCertSecret,omitempty"`
}

type OIDCNative struct {
	Issuer                string `json:"issuer,omitempty"`
	ClientID              string `json:"clientID,omitempty"`
	ClientSecret          string `json:"clientSecret,omitempty"` //nolint:gosec // K8s Secret name reference
	ConfigURL             string `json:"configURL,omitempty"`
	Scope                 string `json:"scope,omitempty"`
	RedirectURI           string `json:"redirectURI,omitempty"`
	CookieName            string `json:"cookieName,omitempty"`
	ExtraAuthArgs         string `json:"extraAuthArgs,omitempty"`
	FrontChannelLogoutURI string `json:"frontChannelLogoutURI,omitempty"`
	PKCE                  *bool  `json:"pkce,omitempty"`
	LogoutURI             string `json:"logoutURI,omitempty"`
	PostLogoutURI         string `json:"postLogoutURI,omitempty"`
	LogoutTokenHint       *bool  `json:"logoutTokenHint,omitempty"`
	SessionTimeout        string `json:"sessionTimeout,omitempty"`
	SSLVerify             *bool  `json:"sslVerify,omitempty"`
	TrustedCertSecret     string `json:"trustedCertSecret,omitempty"`
}

type WAF struct {
	Enable       bool             `json:"enable,omitempty"`
	ApPolicy     string           `json:"apPolicy,omitempty"`
	ApBundle     string           `json:"apBundle,omitempty"`
	SecurityLog  *WAFSecurityLog  `json:"securityLog,omitempty"`
	SecurityLogs []WAFSecurityLog `json:"securityLogs,omitempty"`
}

type WAFSecurityLog struct {
	Enable    bool   `json:"enable,omitempty"`
	ApLogConf string `json:"apLogConf,omitempty"`
	LogDest   string `json:"logDest,omitempty"`
}

type APIKey struct {
	SuppliedIn   *SuppliedIn `json:"suppliedIn,omitempty"`
	ClientSecret string      `json:"clientSecret,omitempty"` //nolint:gosec // K8s Secret name reference
}

type SuppliedIn struct {
	Header []string `json:"header,omitempty"`
	Query  []string `json:"query,omitempty"`
}

type Cache struct {
	CacheZoneName string `json:"cacheZoneName,omitempty"`
	CacheZoneSize string `json:"cacheZoneSize,omitempty"`
	Time          string `json:"time,omitempty"`
}

type AccessControl struct {
	Allow []string `json:"allow,omitempty"`
	Deny  []string `json:"deny,omitempty"`
}

type IngressMTLS struct {
	ClientCertSecret string `json:"clientCertSecret,omitempty"`
	CrlFileName      string `json:"crlFileName,omitempty"`
	VerifyClient     string `json:"verifyClient,omitempty"`
	VerifyDepth      *int   `json:"verifyDepth,omitempty"`
}

type EgressMTLS struct {
	TLSSecret         string `json:"tlsSecret,omitempty"`
	VerifyServer      bool   `json:"verifyServer,omitempty"`
	VerifyDepth       *int   `json:"verifyDepth,omitempty"`
	Protocols         string `json:"protocols,omitempty"`
	SessionReuse      *bool  `json:"sessionReuse,omitempty"`
	Ciphers           string `json:"ciphers,omitempty"`
	TrustedCertSecret string `json:"trustedCertSecret,omitempty"`
	ServerName        bool   `json:"serverName,omitempty"`
	SSLName           string `json:"sslName,omitempty"`
}

// CORS mirrors Policy.spec.cors.
type CORS struct {
	AllowOrigin      []string `json:"allowOrigin"`
	AllowMethods     []string `json:"allowMethods,omitempty"`
	AllowHeaders     []string `json:"allowHeaders,omitempty"`
	AllowCredentials *bool    `json:"allowCredentials,omitempty"`
	ExposeHeaders    []string `json:"exposeHeaders,omitempty"`
	MaxAge           *int32   `json:"maxAge,omitempty"`
}

type ExternalAuth struct {
	AuthURI                    string   `json:"authURI,omitempty"`
	AuthServiceName            string   `json:"authServiceName,omitempty"`
	AuthServicePorts           []int    `json:"authServicePorts,omitempty"`
	AuthSigninURI              string   `json:"authSigninURI,omitempty"`
	AuthSnippets               string   `json:"authSnippets,omitempty"`
	AuthSigninRedirectBasePath string   `json:"authSigninRedirectBasePath,omitempty"`
	SSLEnabled                 bool     `json:"sslEnabled,omitempty"`
	SSLVerify                  bool     `json:"sslVerify,omitempty"`
	SSLVerifyDepth             *int     `json:"sslVerifyDepth,omitempty"`
	TrustedCertSecret          string   `json:"trustedCertSecret,omitempty"`
	SNIName                    string   `json:"sniName,omitempty"`
	AuthResponseHeaders        []string `json:"authResponseHeaders,omitempty"`
}

type HSTS struct {
	MaxAge            *int `json:"maxAge,omitempty"`
	IncludeSubDomains bool `json:"includeSubDomains,omitempty"`
	BehindProxy       bool `json:"behindProxy,omitempty"`
	Preload           bool `json:"preload,omitempty"`
}
