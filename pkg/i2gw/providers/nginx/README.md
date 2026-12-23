# NGINX Ingress Controller Provider

This provider converts [NGINX Ingress Controller](https://github.com/nginx/kubernetes-ingress) resources to Gateway API resources.

**Note**: This provider is specifically for NGINX Ingress Controller, not the community [ingress-nginx](https://github.com/kubernetes/ingress-nginx) controller. If you're using the community ingress-nginx controller, please use the `ingress-nginx` provider instead.

To specify the name of the Ingress class to select, use `--nginx-ingress-class=nginx-ic` (defaults to `nginx`).

## Supported Resources

* **Ingress** - Core Kubernetes Ingress resources with NGINX-specific annotations
* **Service** - Kubernetes Services referenced by Ingress backend configurations
* **Policy** (`k8s.nginx.org/v1`) - Currently only `spec.cors`, attached to an Ingress with the `nginx.org/policies` annotation

## Supported Annotations

* `nginx.org/ssl-services` - SSL/TLS backend connections
* `nginx.org/grpc-services` - gRPC backend connections  
* `nginx.org/websocket-services` - WebSocket backend connections
* `nginx.org/proxy-hide-headers` - Hide headers from responses
* `nginx.org/proxy-set-headers` - Set custom headers
* `nginx.org/listen-ports` - Custom HTTP ports
* `nginx.org/listen-ports-ssl` - Custom HTTPS ports
* `nginx.org/path-regex` - Regex path matching
* `nginx.org/rewrites` - URL rewriting per service (prefix rewrite)
* `nginx.org/rewrite-target` - URL rewriting of the full request path
* `nginx.org/redirect-to-https` - SSL/HTTPS redirects
* `ingress.kubernetes.io/ssl-redirect` - Legacy SSL redirect (for compatibility)
* `nginx.org/hsts` - HTTP Strict Transport Security headers
* `nginx.org/hsts-max-age` - HSTS max-age directive
* `nginx.org/hsts-include-subdomains` - HSTS includeSubDomains directive
* `nginx.org/client-max-body-size` - Set maximum request body size
* `nginx.org/location-snippets` - Custom NGINX configuration in the location context
* `nginx.org/server-snippets` - Custom NGINX configuration in the server context
* `nginx.org/policies` - Attach Policy resources to an Ingress (only `spec.cors` is converted)

### Unsupported Annotations

Any `nginx.org/*` annotation that is not listed above is ignored during conversion, and a warning is printed for it, for example:

    nginx.org/foo: annotation is not supported by ingress2gateway and will be ignored

The warning does not affect the generated resources or the exit status. Annotations from other prefixes (for example `nginx.ingress.kubernetes.io/*` or `kubernetes.io/ingress.class`) are not checked by this provider.

## Usage

```bash
# Convert NGINX Ingress Controller resources from cluster
ingress2gateway print --providers=nginx

# Convert from file
ingress2gateway print --providers=nginx --input-file=nginx-ingress.yaml

# Use the emitter when converting 
```

## Gateway API Mapping

| NGINX Annotation                    | Gateway API Resource              |
|--------------------------------------|-----------------------------------|
| `nginx.org/ssl-services`             | BackendTLSPolicy                  |
| `nginx.org/grpc-services`            | GRPCRoute                         |
| `nginx.org/websocket-services`       | Informational notification only  |
| `nginx.org/proxy-hide-headers`       | HTTPRoute ResponseHeaderModifier  |
| `nginx.org/proxy-set-headers`        | HTTPRoute RequestHeaderModifier   |
| `nginx.org/rewrites`                 | HTTPRoute URLRewrite filter       |
| `nginx.org/rewrite-target`           | HTTPRoute URLRewrite filter (`ReplaceFullPath`) |
| `nginx.org/listen-ports*`            | Gateway custom listeners          |
| `nginx.org/path-regex`               | HTTPRoute RegularExpression paths |
| `nginx.org/redirect-to-https`        | HTTPRoute RequestRedirect filter  |
| `ingress.kubernetes.io/ssl-redirect` | HTTPRoute RequestRedirect filter  |
| `nginx.org/hsts*`                    | HTTPRoute ResponseHeaderModifier  |
| `nginx.org/client-max-body-size`     | ClientSettingsPolicy (NGINX Gateway Fabric)  |
| `nginx.org/location-snippets`        | SnippetsFilter via route ExtensionRef (NGINX Gateway Fabric)  |
| `nginx.org/server-snippets`          | SnippetsFilter via route ExtensionRef (NGINX Gateway Fabric)  |
| `Policy` (`spec.cors`)               | HTTPRoute CORS filter             |

## SSL Redirect Behavior

The provider supports two SSL redirect annotations with identical behavior:

* **`nginx.org/redirect-to-https`** - Redirects all HTTP traffic to HTTPS with a 301 status code
* **`ingress.kubernetes.io/ssl-redirect`** - Redirects all HTTP traffic to HTTPS with a 301 status code (legacy compatibility)

## CORS Policy Behavior

`Policy` resources with `spec.cors` are converted to an HTTPRoute `CORS` filter on every rule of the Ingress that references them through `nginx.org/policies`. References may be `name` or `namespace/name`, separated by commas.

* `maxAge` defaults to `86400` when omitted. Gateway API's own default of 5 seconds would otherwise apply.
* Origins and methods that Gateway API cannot express are dropped with a warning. `*` mixed with other values collapses to `*`.
* `allowOrigin: "*"` together with `allowCredentials: true` is skipped with a warning, as NGINX Ingress Controller rejects it too.
* If several CORS policies are referenced, only the first is used.
* Policies in other namespaces are not found when `-n` limits the input. A warning is printed.

## Contributing

When adding support for new NGINX Ingress Controller annotations:

1. Add the annotation constant to `annotations/constants.go` and register it in `supportedAnnotations`
2. Implement the conversion logic in the appropriate `annotations/*.go` file
3. Add comprehensive tests in `annotations/*_test.go`
4. Update this README with the new annotation details

For more information on the provider architecture, see [PROVIDER.md](../../PROVIDER.md).

## References

* [NGINX Ingress Controller](https://github.com/nginx/kubernetes-ingress)
* [NGINX Ingress Controller Annotations](https://docs.nginx.com/nginx-ingress-controller/configuration/ingress-resources/advanced-configuration-with-annotations/)
* [NGINX Gateway Fabric](https://docs.nginx.com/nginx-gateway-fabric/)
* [Gateway API Documentation](https://gateway-api.sigs.k8s.io/)