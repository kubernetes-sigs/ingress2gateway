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

package framework

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/common"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/ingressnginx"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/kong"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/nginx"
	"github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/providers/traefik"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apiextensionsclientset "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	gwapiv1 "sigs.k8s.io/gateway-api/apis/v1"
	"sigs.k8s.io/gateway-api/apis/v1alpha2"
	"sigs.k8s.io/gateway-api/apis/v1beta1"
	gwclientset "sigs.k8s.io/gateway-api/pkg/client/clientset/versioned"
)

// E2EPrefix is the prefix for all namespaces used in the e2e tests.
const E2EPrefix = "i2gw"

// DummyAppName1 is the name of the first dummy app.
const DummyAppName1 = "dummy-app1"

// DummyAppName2 is the name of the second dummy app.
const DummyAppName2 = "dummy-app2"

// NginxIngressClass is the ingress class used by NGINX Ingress Controller in the e2e tests.
// ingress-nginx already owns the "nginx" ingress class in the test cluster and NGINX Ingress
// Controller refuses to start if its IngressClass is owned by another controller, so a distinct
// class is used. Pass it to the nginx provider via nginx.NginxIngressClassFlag.
const NginxIngressClass = "nginx-ic"

// NginxCRDIngressClass is the ingress class of the second NGINX Ingress Controller, which has custom resources (e.g. Policy) enabled.
const NginxCRDIngressClass = "nginx-ic-crd"

// DeployOptions carries per-test-case options that affect provider deployment.
type DeployOptions struct {
	NginxCustomResources bool
}

// Backend describes a backend application to deploy for a test case.
type Backend struct {
	// Name is the Kubernetes name for the deployment and service.
	Name string
	// ServerSecretName, when non-empty, deploys the app with TLS enabled,
	// mounting the named secret as the server certificate.
	ServerSecretName string
}

// TestCase defines the configuration for a single e2e test case.
type TestCase struct {
	// Backends to deploy. When nil, defaults to DummyAppName1 + DummyAppName2
	// (both plain HTTP).
	Backends               []Backend
	Ingresses              []*networkingv1.Ingress
	Secrets                []*corev1.Secret
	ConfigMaps             []*corev1.ConfigMap
	Providers              []string
	ProviderFlags          map[string]map[string]string
	GatewayImplementation  string
	AllowExperimentalGWAPI bool
	Emitter                string
	Verifiers              map[string][]Verifier
	// NginxCustomResources makes the nginx provider use the controller with custom resources enabled instead of the default one. (class NginxCRDIngressClass)
	NginxCustomResources bool
	// Resources are arbitrary objects (e.g. NGINX Policies) created in the app namespace before the ingresses
	Resources []unstructured.Unstructured
}

// TestEnv holds the runtime context created during test environment setup.
// Tests that need custom setup between environment creation and test execution
// can use the exported fields directly.
type TestEnv struct {
	Ctx         context.Context
	T           *testing.T
	K8sClient   *kubernetes.Clientset
	Namespace   string
	SkipCleanup bool

	kubeconfig string
	gwClient   *gwclientset.Clientset
	restConfig *rest.Config
	randPrefix string
}

// DeployProvidersFunc deploys ingress providers and returns their resources.
type DeployProvidersFunc func(
	ctx context.Context,
	t *testing.T,
	k8sClient *kubernetes.Clientset,
	gwClient *gwclientset.Clientset,
	kubeconfig string,
	providers []string,
	gwImpl string,
	opts DeployOptions,
	skipCleanup bool,
) []Resource

// DeployGatewayImplFunc deploys a gateway implementation and returns its resource.
type DeployGatewayImplFunc func(
	ctx context.Context,
	t *testing.T,
	k8sClient *kubernetes.Clientset,
	apiextClient *apiextensionsclientset.Clientset,
	gwClient *gwclientset.Clientset,
	kubeconfig string,
	gwImpl string,
	skipCleanup bool,
) Resource

// SetupTestEnv creates the test namespace and deploys CRDs, providers and the gateway
// implementation.
func SetupTestEnv(t *testing.T, providers []string, gatewayImplementation string, opts DeployOptions, deployProviders DeployProvidersFunc, deployGWImpl DeployGatewayImplFunc) *TestEnv {
	t.Parallel()

	if len(providers) == 0 {
		t.Fatal("At least one provider must be specified")
	}

	if gatewayImplementation == "" {
		t.Fatal("gatewayImplementation must be specified")
	}

	ctx := t.Context()

	// We deliberately avoid setting a default kubeconfig so that we don't accidentally create e2e
	// resources on a production cluster.
	kubeconfig := os.Getenv("KUBECONFIG")
	if kubeconfig == "" {
		t.Fatal("Environment variable KUBECONFIG must be set")
	}

	skipCleanup := os.Getenv("SKIP_CLEANUP") == "1"

	k8sClient, err := newClientFromKubeconfigPath(kubeconfig)
	require.NoError(t, err)

	gwClient, err := newGatewayClientFromKubeconfigPath(kubeconfig)
	require.NoError(t, err)

	apiextensionsClient, err := newAPIExtensionsClientFromKubeconfigPath(kubeconfig)
	require.NoError(t, err)

	restConfig, err := newRestConfigFromKubeconfigPath(kubeconfig)
	require.NoError(t, err)

	// Generate a random prefix to ensure unique namespaces and hostnames for each test case.
	randPrefix, err := RandString()
	require.NoError(t, err)
	nsPrefix := fmt.Sprintf("%s-%s", E2EPrefix, randPrefix)

	appNS := fmt.Sprintf("%s-app", nsPrefix)
	cleanupNS, err := CreateNamespace(ctx, t, k8sClient, appNS, skipCleanup)
	require.NoError(t, err)

	crdResource := GlobalResourceManager.Acquire("gateway-api-crds", func() (CleanupFunc, error) {
		return DeployCRDs(ctx, t, apiextensionsClient, gatewayAPIInstallURL, skipCleanup)
	})
	t.Cleanup(func() {
		<-crdResource.Cleanup()
	})
	require.NoError(t, crdResource.Wait(), "Gateway API CRDs installation failed")

	deployedProviders := deployProviders(ctx, t, k8sClient, gwClient, kubeconfig, providers, gatewayImplementation, opts, skipCleanup)
	gwImpl := deployGWImpl(ctx, t, k8sClient, apiextensionsClient, gwClient, kubeconfig, gatewayImplementation, skipCleanup)

	resources := append(deployedProviders, gwImpl)

	// Clean up all providers and the GWAPI implementation in parallel.
	t.Cleanup(func() {
		var doneChans []<-chan struct{}
		for _, r := range resources {
			doneChans = append(doneChans, r.Cleanup())
		}
		for _, ch := range doneChans {
			<-ch
		}
	})

	// Register namespace cleanup AFTER provider/implementation cleanup above.
	// t.Cleanup runs in LIFO order, so the namespace is deleted FIRST — while CRDs are
	// still registered and controllers are still running. This ensures the namespace
	// controller can discover all resource types and that controllers (e.g., Envoy Gateway)
	// can cleanly remove resources they created in the namespace (such as proxy deployments)
	// before they themselves are torn down.
	t.Cleanup(cleanupNS)

	for _, r := range resources {
		require.NoError(t, r.Wait(), "resource installation failed: %s", r.Name)
	}

	return &TestEnv{
		Ctx:         ctx,
		T:           t,
		K8sClient:   k8sClient,
		Namespace:   appNS,
		SkipCleanup: skipCleanup,
		kubeconfig:  kubeconfig,
		gwClient:    gwClient,
		restConfig:  restConfig,
		randPrefix:  randPrefix,
	}
}

// Run creates secrets, deploys backends, creates config maps and ingresses,
// verifies ingress traffic, runs ingress2gateway, creates gateway resources,
// and verifies gateway traffic.
func (env *TestEnv) Run(tc *TestCase) {
	t := env.T
	ctx := env.Ctx

	// Create secrets before deploying backends — TLS backends mount server
	// secrets that must already exist when the pod is created.
	if len(tc.Secrets) > 0 {
		cleanupSecrets, secretsErr := createSecrets(ctx, t, env.K8sClient, env.Namespace, tc.Secrets, env.SkipCleanup)
		require.NoError(t, secretsErr, "creating secrets")
		t.Cleanup(cleanupSecrets)
	}

	// Deploy backend apps. Default to one plain-HTTP dummy apps.
	backends := tc.Backends
	if backends == nil {
		backends = []Backend{
			{Name: DummyAppName1},
		}
	}
	for _, b := range backends {
		cleanup, err := deployDummyApp(ctx, t, env.K8sClient, b.Name, env.Namespace, env.SkipCleanup, b.ServerSecretName)
		require.NoError(t, err, "creating backend %s", b.Name)
		t.Cleanup(cleanup)
	}

	// Populate ingress Host field if not specified in the test case.
	for _, ing := range tc.Ingresses {
		for i := range ing.Spec.Rules {
			if ing.Spec.Rules[i].Host == "" {
				ing.Spec.Rules[i].Host = fmt.Sprintf("%s.%s.%s.test", ing.Name, env.randPrefix, E2EPrefix)
			}
		}
	}

	if len(tc.ConfigMaps) > 0 {
		cleanupConfigMaps, cmErr := createConfigMaps(ctx, t, env.K8sClient, env.Namespace, tc.ConfigMaps, env.SkipCleanup)
		require.NoError(t, cmErr, "creating configmaps")
		t.Cleanup(cleanupConfigMaps)
	}

	// Resources are arbitrary objects (e.g. NGINX Policies), created with the same dynamic-client
	// helper used for emitter-produced gateway extensions.
	if len(tc.Resources) > 0 {
		cleanupResources, resErr := createGatewayExtensions(ctx, t, env.restConfig, env.Namespace, tc.Resources, env.SkipCleanup)
		require.NoError(t, resErr, "creating resources")
		t.Cleanup(cleanupResources)
	}

	cleanupIngresses, err := createIngresses(ctx, t, env.K8sClient, env.Namespace, tc.Ingresses, env.SkipCleanup)
	require.NoError(t, err)
	t.Cleanup(cleanupIngresses)

	// Set up port forwarding to the ingress controllers for verification.
	ingressPortForwarders, ingressAddresses := setUpIngressPortForwarding(
		ctx,
		t,
		env.K8sClient,
		env.restConfig,
		tc.Providers,
		testCaseNeedsHTTPS(tc),
		tc.NginxCustomResources,
	)
	t.Cleanup(func() {
		for _, pf := range ingressPortForwarders {
			pf.stop()
		}
	})

	verifyIngresses(ctx, t, tc, ingressAddresses)

	// Run the ingress2gateway binary to convert ingresses to Gateway API resources.
	res := runI2GW(
		ctx,
		t,
		env.kubeconfig,
		env.Namespace,
		tc.Providers,
		tc.ProviderFlags,
		tc.AllowExperimentalGWAPI,
		tc.Emitter,
	)

	// TODO: Hack! Force correct gateway class since i2gw doesn't seem to infer that from the
	// ingress at the moment.
	for _, r := range res {
		for k, v := range r.Gateways {
			v.Spec.GatewayClassName = gwapiv1.ObjectName(tc.GatewayImplementation)
			r.Gateways[k] = v
		}
	}

	cleanupGatewayResources, err := createGatewayResources(ctx, t, env.gwClient, env.Namespace, res, env.SkipCleanup)
	require.NoError(t, err, "creating gateway resources")
	t.Cleanup(cleanupGatewayResources)

	// Create any implementation-specific resources (e.g. policies) produced by the emitter.
	for _, r := range res {
		cleanupExtensions, err := createGatewayExtensions(ctx, t, env.restConfig, env.Namespace, r.GatewayExtensions, env.SkipCleanup)
		require.NoError(t, err, "creating gateway extensions")
		t.Cleanup(cleanupExtensions)
	}

	// Set up port forwarding to each gateway for verification.
	gatewayPortForwarders, gwAddresses := setUpGatewayPortForwarding(
		ctx,
		t,
		env.K8sClient,
		env.restConfig,
		getGateways(res),
		env.Namespace,
		tc.GatewayImplementation,
		testCaseNeedsHTTPS(tc),
	)
	t.Cleanup(func() {
		for _, pf := range gatewayPortForwarders {
			pf.stop()
		}
	})

	verifyGatewayResources(ctx, t, tc, gwAddresses)
}

// Sets up port forwarders for all ingress providers. Returns the resulting portForwarders and a
// map of ingress class to address.
func setUpIngressPortForwarding(
	ctx context.Context,
	t *testing.T,
	k8sClient *kubernetes.Clientset,
	restConfig *rest.Config,
	providers []string,
	useHTTPS bool,
	nginxCRD bool,
) ([]*portForwarder, map[string]addresses) {
	var pfs []*portForwarder
	pfAddresses := make(map[string]addresses)

	for _, p := range providers {
		var ingressClass string
		var ingressNS string

		switch p {
		case ingressnginx.Name:
			ingressNS = fmt.Sprintf("%s-ingress-nginx", E2EPrefix)
			ingressClass = ingressnginx.NginxIngressClass
		case kong.Name:
			// Kong uses the same namespace for both ingress and gateway when both are enabled.
			ingressNS = fmt.Sprintf("%s-kong", E2EPrefix)
			ingressClass = kong.KongIngressClass
		case traefik.Name:
			ingressNS = fmt.Sprintf("%s-traefik", E2EPrefix)
			ingressClass = traefik.TraefikIngressClass
		case nginx.Name:
			if nginxCRD {
				ingressNS = fmt.Sprintf("%s-nginx-ingress-crd", E2EPrefix)
				ingressClass = NginxCRDIngressClass
			} else {
				ingressNS = fmt.Sprintf("%s-nginx-ingress", E2EPrefix)
				ingressClass = NginxIngressClass
			}
		default:
			t.Fatalf("Unknown ingress provider: %s", p)
		}

		svc, err := findIngressControllerService(ctx, k8sClient, ingressNS, p)
		require.NoError(t, err, "finding %s service", p)

		t.Logf("Waiting for ingress controller %s service %s/%s to have ready pods", p, svc.Namespace, svc.Name)
		err = WaitForServiceReady(ctx, k8sClient, svc.Namespace, svc.Name)
		require.NoError(t, err, "waiting for %s service to be ready", p)

		pf, addr, err := startPortForwardToService(ctx, k8sClient, restConfig, svc.Namespace, svc.Name, 80)
		require.NoError(t, err, "starting port forward to %s", p)
		pfs = append(pfs, pf)
		pfAddresses[ingressClass] = addresses{http: addr}
		if useHTTPS {
			httpsPf, httpsAddr, err := startPortForwardToService(ctx, k8sClient, restConfig, svc.Namespace, svc.Name, 443)
			require.NoError(t, err, "starting https port forward to %s", p)
			pfs = append(pfs, httpsPf)
			pfAddresses[ingressClass] = addresses{http: addr, https: httpsAddr}
		}
		t.Logf("Port forwarding ingress controller %s via %s", p, addr)
	}

	return pfs, pfAddresses
}

func setUpGatewayPortForwarding(
	ctx context.Context,
	t *testing.T,
	k8sClient *kubernetes.Clientset,
	restConfig *rest.Config,
	gateways map[types.NamespacedName]gwapiv1.Gateway,
	appNS string,
	gwImpl string,
	useHTTPS bool,
) ([]*portForwarder, map[string]addresses) {
	var pfs []*portForwarder
	pfAddresses := make(map[string]addresses)

	for gwName, gw := range gateways {
		ns := gw.Namespace
		if ns == "" {
			ns = appNS
		}

		// Find the service created by the gateway controller.
		// Kong in unmanaged mode doesn't create per-gateway services - all gateways share the same
		// proxy service in the Kong namespace.
		var svc *corev1.Service
		var err error
		if gwImpl == "kong" { // Avoiding const to prevent import cycle
			kongNS := fmt.Sprintf("%s-kong", E2EPrefix)
			svc, err = findIngressControllerService(ctx, k8sClient, kongNS, kong.Name)
		} else {
			svc, err = findGatewayService(ctx, t, k8sClient, ns, gw.Name)
		}
		require.NoError(t, err, "finding gateway service for %s", gwName)

		// Wait for at least one pod to be ready before port forwarding.
		t.Logf("Waiting for gateway %s service %s/%s to have ready pods", gwName, svc.Namespace, svc.Name)
		err = WaitForServiceReady(ctx, k8sClient, svc.Namespace, svc.Name)
		require.NoError(t, err, "waiting for gateway service %s/%s to be ready", svc.Namespace, svc.Name)

		// Start port forward to the gateway service.
		pf, addr, err := startPortForwardToService(ctx, k8sClient, restConfig, svc.Namespace, svc.Name, 80)
		require.NoError(t, err, "starting port forward for gateway %s", gwName)

		pfs = append(pfs, pf)
		pfAddresses[gwName.Name] = addresses{http: addr}
		if useHTTPS {
			httpsPf, httpsAddr, err := startPortForwardToService(ctx, k8sClient, restConfig, svc.Namespace, svc.Name, 443)
			require.NoError(t, err, "starting https port forward for gateway %s", gwName)
			pfs = append(pfs, httpsPf)
			pfAddresses[gwName.Name] = addresses{http: addr, https: httpsAddr}
		}
		t.Logf("Port forwarding gateway %s via %s", gwName, addr)
	}

	return pfs, pfAddresses
}

func verifyIngresses(ctx context.Context, t *testing.T, tc *TestCase, ingressAddresses map[string]addresses) {
	ingressByName := make(map[string]*networkingv1.Ingress, len(tc.Ingresses))
	for _, ing := range tc.Ingresses {
		ingressByName[ing.Name] = ing
	}

	for ingressName, verifiers := range tc.Verifiers {
		ingress, ok := ingressByName[ingressName]
		require.True(t, ok, "ingress %s not found in test case", ingressName)

		ingressClass := common.GetIngressClass(*ingress)
		require.NotEmpty(t, ingressClass, "ingress %s has no ingress class", ingressName)

		addr, ok := ingressAddresses[ingressClass]
		require.True(t, ok, "no address found for ingress class %s", ingressClass)

		var defaultHost string
		if len(ingress.Spec.Rules) > 0 {
			defaultHost = ingress.Spec.Rules[0].Host
		}

		for _, v := range verifiers {
			err := retry(ctx, t, retryConfig{maxAttempts: 60, delay: 1 * time.Second},
				func(attempt int, maxAttempts int, err error) string {
					return fmt.Sprintf("Verifying ingress %s (attempt %d/%d): %v", ingressName, attempt, maxAttempts, err)
				},
				func() error {
					return v.verify(ctx, t, addr, defaultHost)
				},
			)
			require.NoError(t, err, "ingress verification failed")
		}
	}
}

func verifyGatewayResources(ctx context.Context, t *testing.T, tc *TestCase, gwAddresses map[string]addresses) {
	for ingressName, verifiers := range tc.Verifiers {
		// Find the ingress to determine the expected gateway name.
		var ingress *networkingv1.Ingress
		for _, ing := range tc.Ingresses {
			if ing.Name == ingressName {
				ingress = ing
				break
			}
		}
		if ingress == nil {
			t.Fatalf("Ingress %s not found in test case", ingressName)
		}

		// Gateway name is derived from ingress class.
		gwName := common.GetIngressClass(*ingress)
		if gwName == "" {
			t.Fatalf("Ingress %s has no ingress class", ingressName)
		}

		addr, ok := gwAddresses[gwName]
		require.True(t, ok, "gateway %s not found in addresses", gwName)

		var defaultHost string
		if len(ingress.Spec.Rules) > 0 {
			defaultHost = ingress.Spec.Rules[0].Host
		}

		for _, v := range verifiers {
			err := retry(ctx, t, retryConfig{maxAttempts: 60, delay: 1 * time.Second},
				func(attempt int, maxAttempts int, err error) string {
					return fmt.Sprintf("Verifying gateway %s (attempt %d/%d): %v", gwName, attempt, maxAttempts, err)
				},
				func() error {
					return v.verify(ctx, t, addr, defaultHost)
				},
			)
			require.NoError(t, err, "gateway verification failed")
		}
	}
}

func testCaseNeedsHTTPS(tc *TestCase) bool {
	for _, verifiers := range tc.Verifiers {
		for _, v := range verifiers {
			if verifierNeedsHTTPS(v) {
				return true
			}
		}
	}
	return false
}

func verifierNeedsHTTPS(v Verifier) bool {
	switch t := v.(type) {
	case *HTTPRequestVerifier:
		return t.UseTLS
	case *HTTPSRedirectVerifier:
		return true
	case *CanaryVerifier:
		return verifierNeedsHTTPS(t.Verifier)
	}
	return false
}

// Executes the ingress2gateway binary and returns the parsed Gateway API resources.
func runI2GW(
	ctx context.Context,
	t *testing.T,
	kubeconfig string,
	namespace string,
	providers []string,
	providerFlags map[string]map[string]string,
	allowExperimental bool,
	emitter string,
) []i2gw.GatewayResources {
	binaryPath := os.Getenv("I2GW_BINARY_PATH")
	require.NotEmpty(t, binaryPath, "environment variable I2GW_BINARY_PATH not set")

	args := []string{
		"print",
		"--kubeconfig", kubeconfig,
		"--namespace", namespace,
		"--providers", strings.Join(providers, ","),
	}
	if allowExperimental {
		args = append(args, "--allow-experimental-gw-api")
	}

	if emitter != "" {
		args = append(args, "--emitter", emitter)
	}

	// Add provider-specific flags.
	for provider, flags := range providerFlags {
		for flagName, flagValue := range flags {
			args = append(args, fmt.Sprintf("--%s-%s", provider, flagName), flagValue)
		}
	}

	t.Logf("Running ingress2gateway: %s %v", binaryPath, args)

	// #nosec G204,G702 -- binaryPath is from trusted env var, args are constructed internally
	cmd := exec.CommandContext(ctx, binaryPath, args...)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	require.NoError(t, err, "ingress2gateway run failed\nstdout: %s\nstderr: %s", stdout.String(), stderr.String())

	// Log any notifications from stderr.
	if stderr.Len() > 0 {
		t.Logf("Got stderr from ingress2gateway:\n%s", strings.TrimRight(stderr.String(), "\n"))
	}

	return parseYAMLOutput(t, stdout.Bytes())
}

// Parses the YAML output from the ingress2gateway binary into Gateway API resources.
func parseYAMLOutput(t *testing.T, data []byte) []i2gw.GatewayResources {
	res := i2gw.GatewayResources{
		Gateways:           make(map[types.NamespacedName]gwapiv1.Gateway),
		GatewayClasses:     make(map[types.NamespacedName]gwapiv1.GatewayClass),
		HTTPRoutes:         make(map[types.NamespacedName]gwapiv1.HTTPRoute),
		GRPCRoutes:         make(map[types.NamespacedName]gwapiv1.GRPCRoute),
		TLSRoutes:          make(map[types.NamespacedName]gwapiv1.TLSRoute),
		TCPRoutes:          make(map[types.NamespacedName]v1alpha2.TCPRoute),
		UDPRoutes:          make(map[types.NamespacedName]v1alpha2.UDPRoute),
		BackendTLSPolicies: make(map[types.NamespacedName]gwapiv1.BackendTLSPolicy),
		ReferenceGrants:    make(map[types.NamespacedName]v1beta1.ReferenceGrant),
	}

	decoder := yaml.NewYAMLOrJSONDecoder(bufio.NewReader(bytes.NewReader(data)), 4096)

	for {
		var rawObj map[string]interface{}
		if err := decoder.Decode(&rawObj); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatalf("Failed to decode YAML: %v", err)
		}

		if rawObj == nil {
			continue
		}

		apiVersion, _ := rawObj["apiVersion"].(string)
		kind, _ := rawObj["kind"].(string)
		metadata, _ := rawObj["metadata"].(map[string]interface{})
		name, _ := metadata["name"].(string)
		namespace, _ := metadata["namespace"].(string)

		nn := types.NamespacedName{Namespace: namespace, Name: name}

		// Re-encode the object to JSON bytes for proper unmarshaling.
		objBytes, err := json.Marshal(rawObj)
		require.NoError(t, err, "failed to marshal object")

		switch {
		case apiVersion == "gateway.networking.k8s.io/v1" && kind == "Gateway":
			var gw gwapiv1.Gateway
			err := json.Unmarshal(objBytes, &gw)
			require.NoError(t, err, "failed to unmarshal Gateway")
			res.Gateways[nn] = gw
		case apiVersion == "gateway.networking.k8s.io/v1" && kind == "GatewayClass":
			var gc gwapiv1.GatewayClass
			err := json.Unmarshal(objBytes, &gc)
			require.NoError(t, err, "failed to unmarshal GatewayClass")
			res.GatewayClasses[nn] = gc
		case apiVersion == "gateway.networking.k8s.io/v1" && kind == "HTTPRoute":
			var hr gwapiv1.HTTPRoute
			err := json.Unmarshal(objBytes, &hr)
			require.NoError(t, err, "failed to unmarshal HTTPRoute")
			res.HTTPRoutes[nn] = hr
		case apiVersion == "gateway.networking.k8s.io/v1" && kind == "GRPCRoute":
			var gr gwapiv1.GRPCRoute
			err := json.Unmarshal(objBytes, &gr)
			require.NoError(t, err, "failed to unmarshal GRPCRoute")
			res.GRPCRoutes[nn] = gr
		case apiVersion == "gateway.networking.k8s.io/v1" && kind == "TLSRoute":
			var tr gwapiv1.TLSRoute
			err := json.Unmarshal(objBytes, &tr)
			require.NoError(t, err, "failed to unmarshal TLSRoute")
			res.TLSRoutes[nn] = tr
		case apiVersion == "gateway.networking.k8s.io/v1alpha2" && kind == "TCPRoute":
			var tcpr v1alpha2.TCPRoute
			err := json.Unmarshal(objBytes, &tcpr)
			require.NoError(t, err, "failed to unmarshal TCPRoute")
			res.TCPRoutes[nn] = tcpr
		case apiVersion == "gateway.networking.k8s.io/v1alpha2" && kind == "UDPRoute":
			var udpr v1alpha2.UDPRoute
			err := json.Unmarshal(objBytes, &udpr)
			require.NoError(t, err, "failed to unmarshal UDPRoute")
			res.UDPRoutes[nn] = udpr
		case apiVersion == "gateway.networking.k8s.io/v1" && kind == "BackendTLSPolicy":
			var btls gwapiv1.BackendTLSPolicy
			err := json.Unmarshal(objBytes, &btls)
			require.NoError(t, err, "failed to unmarshal BackendTLSPolicy")
			res.BackendTLSPolicies[nn] = btls
		case apiVersion == "gateway.networking.k8s.io/v1beta1" && kind == "ReferenceGrant":
			var rg v1beta1.ReferenceGrant
			err := json.Unmarshal(objBytes, &rg)
			require.NoError(t, err, "failed to unmarshal ReferenceGrant")
			res.ReferenceGrants[nn] = rg
		default:
			// Keep implementation-specific resources as extensions.
			var obj unstructured.Unstructured
			err := json.Unmarshal(objBytes, &obj.Object)
			require.NoError(t, err, "failed to unmarshal extension resource")
			res.GatewayExtensions = append(res.GatewayExtensions, obj)
		}
	}

	return []i2gw.GatewayResources{res}
}

// IngressBuilder provides a fluent interface for constructing Ingress resources in tests.
type IngressBuilder struct {
	*networkingv1.Ingress
}

// WithName sets the ingress name.
func (b *IngressBuilder) WithName(name string) *IngressBuilder {
	b.ObjectMeta.Name = name
	return b
}

// WithIngressClass sets the ingress class name.
func (b *IngressBuilder) WithIngressClass(className string) *IngressBuilder {
	b.Spec.IngressClassName = ptr.To(className)
	return b
}

// WithHost sets the Host field of the first rule in the ingress to the specified string. Does
// nothing if there are no rules.
func (b *IngressBuilder) WithHost(host string) *IngressBuilder {
	if len(b.Spec.Rules) > 0 {
		b.Spec.Rules[0].Host = host
	}
	return b
}

// WithPath sets the path for all rules in the ingress.
func (b *IngressBuilder) WithPath(path string) *IngressBuilder {
	for i := range b.Spec.Rules {
		rule := b.Spec.Rules[i]
		for j := range b.Spec.Rules[i].IngressRuleValue.HTTP.Paths {
			p := rule.IngressRuleValue.HTTP.Paths[j]
			p.Path = path
			rule.IngressRuleValue.HTTP.Paths[j] = p
		}
		b.Spec.Rules[i] = rule
	}
	return b
}

// WithBackend sets the backend service name for all rules in the ingress.
func (b *IngressBuilder) WithBackend(svc string) *IngressBuilder {
	for i := range b.Spec.Rules {
		rule := b.Spec.Rules[i]
		for j := range b.Spec.Rules[i].IngressRuleValue.HTTP.Paths {
			path := rule.IngressRuleValue.HTTP.Paths[j]
			path.Backend.Service.Name = svc
			rule.IngressRuleValue.HTTP.Paths[j] = path
		}
		b.Spec.Rules[i] = rule
	}
	return b
}

func (b *IngressBuilder) WithBackendPort(port int32) *IngressBuilder {
	for i := range b.Spec.Rules {
		rule := b.Spec.Rules[i]
		for j := range b.Spec.Rules[i].IngressRuleValue.HTTP.Paths {
			path := rule.IngressRuleValue.HTTP.Paths[j]
			path.Backend.Service.Port = networkingv1.ServiceBackendPort{Number: port}
			rule.IngressRuleValue.HTTP.Paths[j] = path
		}
		b.Spec.Rules[i] = rule
	}
	return b
}

// WithAnnotation adds an annotation to the ingress.
func (b *IngressBuilder) WithAnnotation(key, value string) *IngressBuilder {
	if b.ObjectMeta.Annotations == nil {
		b.ObjectMeta.Annotations = make(map[string]string)
	}
	b.ObjectMeta.Annotations[key] = value
	return b
}

// WithTLSSecret adds a TLS secret to the ingress.
func (b *IngressBuilder) WithTLSSecret(secretName string, hosts ...string) *IngressBuilder {
	b.Spec.TLS = append(b.Spec.TLS, networkingv1.IngressTLS{
		SecretName: secretName,
		Hosts:      hosts,
	})
	return b
}

// Build returns the constructed Ingress resource.
func (b *IngressBuilder) Build() *networkingv1.Ingress {
	return b.Ingress
}

// BasicIngress returns an IngressBuilder with a minimal ingress configuration.
func BasicIngress() *IngressBuilder {
	return &IngressBuilder{
		Ingress: &networkingv1.Ingress{
			ObjectMeta: metav1.ObjectMeta{Name: "foo"},
			Spec: networkingv1.IngressSpec{
				Rules: []networkingv1.IngressRule{
					{
						IngressRuleValue: networkingv1.IngressRuleValue{
							HTTP: &networkingv1.HTTPIngressRuleValue{
								Paths: []networkingv1.HTTPIngressPath{
									{
										Path:     "/",
										PathType: ptr.To(networkingv1.PathTypePrefix),
										Backend: networkingv1.IngressBackend{
											Service: &networkingv1.IngressServiceBackend{
												Name: DummyAppName1,
												Port: networkingv1.ServiceBackendPort{
													Number: 80,
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}
}

func createTLSSecret(ctx context.Context, k8sClient *kubernetes.Clientset, namespace, name, host string) error {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}

	template := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject: pkix.Name{
			Organization: []string{"Acme Co"},
		},
		NotBefore:             time.Now(),
		NotAfter:              time.Now().Add(time.Hour * 24 * 180),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{host},
	}

	derBytes, err := x509.CreateCertificate(rand.Reader, &template, &template, &priv.PublicKey, priv)
	if err != nil {
		return err
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: derBytes})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)})

	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
		},
		Type: corev1.SecretTypeTLS,
		Data: map[string][]byte{
			corev1.TLSCertKey:       certPEM,
			corev1.TLSPrivateKeyKey: keyPEM,
		},
	}
	_, err = k8sClient.CoreV1().Secrets(namespace).Create(ctx, sec, metav1.CreateOptions{})
	if k8serrors.IsAlreadyExists(err) {
		return nil
	}
	return err
}
