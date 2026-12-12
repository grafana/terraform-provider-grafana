package provider

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"mime"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	onCallAPI "github.com/grafana/amixr-api-go-client"
	assertsapi "github.com/grafana/grafana-asserts-public-clients/go/gcom"
	"github.com/grafana/grafana-com-public-clients/go/gcom"
	goapi "github.com/grafana/grafana-openapi-client-go/client"
	"github.com/grafana/grafana-openapi-client-go/pkg/transport"
	"github.com/grafana/incident-go"
	"github.com/grafana/k6-cloud-openapi-client-go/k6"
	"github.com/grafana/machine-learning-go-client/mlapi"
	"github.com/grafana/slo-openapi-client/go/slo"
	SMAPI "github.com/grafana/synthetic-monitoring-api-go-client"
	appplatformclient "github.com/grafana/terraform-provider-grafana/v5/internal/resources/appplatform/client"
	"github.com/hashicorp/go-cleanhttp"
	"golang.org/x/net/publicsuffix"

	"k8s.io/client-go/rest"

	"github.com/go-openapi/strfmt"
	"github.com/hashicorp/go-retryablehttp"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/grafana/terraform-provider-grafana/v5/internal/common"

	"github.com/grafana/terraform-provider-grafana/v5/internal/common/adaptivetracesapi"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common/agento11yapi"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common/assistantapi"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common/cloudintegrationsapi"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common/cloudproviderapi"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common/connectionsapi"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common/fleetmanagementapi"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common/frontendo11yapi"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common/k6providerapi"
	"github.com/grafana/terraform-provider-grafana/v5/internal/resources/appplatform"
	"github.com/grafana/terraform-provider-grafana/v5/internal/resources/grafana"
)

func CreateClients(providerConfig ProviderConfig) (*common.Client, error) {
	var err error
	c := &common.Client{}
	if !providerConfig.Auth.IsNull() && !providerConfig.URL.IsNull() {
		if err = createGrafanaURLClients(c, providerConfig); err != nil {
			return nil, err
		}
	}
	if !providerConfig.CloudAccessPolicyToken.IsNull() {
		if err := createCloudClient(c, providerConfig); err != nil {
			return nil, err
		}
	}
	if !providerConfig.SMAccessToken.IsNull() {
		versionString := providerConfig.Version.ValueString()
		if versionString == "" {
			versionString = "unknown"
		}

		c.SMAPI = SMAPI.NewClient(providerConfig.SMURL.ValueString(), providerConfig.SMAccessToken.ValueString(), getRetryClient(providerConfig))
		c.SMAPI.SetCustomClientID("terraform")
		c.SMAPI.SetCustomClientVersion(versionString)
	}
	// Create the OnCall client when url+auth or a dedicated OnCall token is set.
	// The OnCall backend URL is resolved lazily by the client on first use (see
	// amixr NewWithGrafanaAutodiscovery / EnsureBaseURL), so no network call is
	// made here.
	if (!providerConfig.Auth.IsNull() && !providerConfig.URL.IsNull()) || !providerConfig.OncallAccessToken.IsNull() {
		var onCallClient *onCallAPI.Client
		onCallClient, err = createOnCallClient(providerConfig)
		if err != nil {
			return nil, err
		}
		onCallClient.UserAgent = providerConfig.UserAgent.ValueString()
		c.OnCallClient = onCallClient
	}
	if !providerConfig.CloudProviderAccessToken.IsNull() {
		if err := createCloudProviderClient(c, providerConfig); err != nil {
			return nil, err
		}
	}
	if !providerConfig.ConnectionsAPIAccessToken.IsNull() {
		if err := createConnectionsClient(c, providerConfig); err != nil {
			return nil, err
		}
	}
	if !providerConfig.FleetManagementAuth.IsNull() {
		if err := createFleetManagementClient(c, providerConfig); err != nil {
			return nil, err
		}
	}

	if !providerConfig.AdaptiveTracesAuth.IsNull() {
		if err := createAdaptiveTracesClient(c, providerConfig); err != nil {
			return nil, err
		}
	}

	if !providerConfig.FrontendO11yAPIAccessToken.IsNull() || !providerConfig.CloudAccessPolicyToken.IsNull() {
		if err := createFrontendO11yClient(c, providerConfig); err != nil {
			return nil, err
		}
	}

	// Create Asserts client if we have Grafana authentication
	if err := createAssertsClientIfConfigured(c, providerConfig); err != nil {
		return nil, err
	}

	if !providerConfig.K6AccessToken.IsNull() && !providerConfig.StackID.IsNull() {
		if err := createK6Client(c, providerConfig); err != nil {
			return nil, err
		}
	}

	grafana.StoreDashboardSHA256 = providerConfig.StoreDashboardSha256.ValueBool()

	return c, nil
}

func createGrafanaURLClients(client *common.Client, providerConfig ProviderConfig) error {
	// With an auth proxy session, the clients that talk to the Grafana URL share
	// one cookie jar, so the session established below serves all of them.
	var jar http.CookieJar
	if providerConfig.AuthProxySession.ValueBool() {
		var err error
		if jar, err = cookiejar.New(&cookiejar.Options{PublicSuffixList: publicsuffix.List}); err != nil {
			return err
		}
	}

	if err := createGrafanaAPIClient(client, providerConfig, jar); err != nil {
		return err
	}
	if err := createCloudIntegrationsClient(client, providerConfig); err != nil {
		return err
	}
	if err := createGrafanaAppPlatformClient(client, providerConfig, jar); err != nil {
		return err
	}
	if err := createMLClient(client, providerConfig); err != nil {
		return err
	}
	if err := createSLOClient(client, providerConfig); err != nil {
		return err
	}
	createIncidentClient(client)
	if err := createAssistantClient(client, providerConfig); err != nil {
		return err
	}
	if err := createAgento11yClient(client, providerConfig); err != nil {
		return err
	}

	if jar != nil {
		return warmUpAuthProxySession(client)
	}
	return nil
}

// warmUpAuthProxySession establishes the auth proxy session with a GET, so that
// no create or update is the request that gets redirected to the identity provider.
func warmUpAuthProxySession(client *common.Client) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, client.GrafanaSubpath("/api/user"), nil)
	if err != nil {
		return err
	}
	resp, err := client.GrafanaHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("auth proxy session: GET /api/user failed: %w", err)
	}
	defer resp.Body.Close()

	if mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mediaType != "application/json" {
		return fmt.Errorf("auth proxy session: GET /api/user returned status %d with content type %q instead of JSON from Grafana: the auth proxy login did not complete", resp.StatusCode, mediaType)
	}
	return nil
}

func createGrafanaAPIClient(client *common.Client, providerConfig ProviderConfig, jar http.CookieJar) error {
	tlsClientConfig, err := parseTLSconfig(providerConfig)
	if err != nil {
		return err
	}

	tlsConfig, err := tlsClientConfig.TLSConfig()
	if err != nil {
		return err
	}

	client.GrafanaAPIURL = providerConfig.URL.ValueString()
	client.GrafanaAPIURLParsed, err = url.Parse(providerConfig.URL.ValueString())
	if err != nil {
		return fmt.Errorf("failed to parse API url: %v", err.Error())
	}

	if client.GrafanaAPIURLParsed.Scheme == "http" && strings.Contains(client.GrafanaAPIURLParsed.Host, "grafana.net") {
		return fmt.Errorf("http not supported in Grafana Cloud. Use the https scheme")
	}

	apiPath, err := url.JoinPath(client.GrafanaAPIURLParsed.Path, "api")
	if err != nil {
		return fmt.Errorf("failed to join API path: %v", err.Error())
	}

	userInfo, orgID, apiKey, err := parseAuth(providerConfig)
	if err != nil {
		return err
	}

	if orgID > 1 && apiKey != "" {
		return fmt.Errorf("org_id is only supported with basic auth. API keys are already org-scoped")
	}

	cfg := goapi.TransportConfig{
		Host:             client.GrafanaAPIURLParsed.Host,
		BasePath:         apiPath,
		Schemes:          []string{client.GrafanaAPIURLParsed.Scheme},
		NumRetries:       int(providerConfig.Retries.ValueInt64()),
		RetryTimeout:     time.Second * time.Duration(providerConfig.RetryWait.ValueInt64()),
		RetryStatusCodes: setToStringArray(providerConfig.RetryStatusCodes.Elements()),
		TLSConfig:        tlsConfig,
		BasicAuth:        userInfo,
		OrgID:            orgID,
		APIKey:           apiKey,
	}

	if cfg.HTTPHeaders, err = getHTTPHeadersMap(providerConfig); err != nil {
		return err
	}
	cfg.HTTPHeaders["User-Agent"] = providerConfig.UserAgent.ValueString()
	if jar != nil {
		cfg.Client = newAuthProxyOpenAPIHTTPClient(&cfg, jar)
	}
	client.GrafanaAPI = goapi.NewHTTPClientWithConfig(strfmt.Default, &cfg)
	client.GrafanaAPIConfig = &cfg

	return nil
}

// newAuthProxyOpenAPIHTTPClient builds the OpenAPI client's http.Client with the jar.
// The OpenAPI runtime ignores its own transport when TransportConfig.Client is set,
// so the TLS settings, retries and headers are set up here instead.
func newAuthProxyOpenAPIHTTPClient(cfg *goapi.TransportConfig, jar http.CookieJar) *http.Client {
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.TLSClientConfig = cfg.TLSConfig
	return &http.Client{
		Jar: jar,
		Transport: &transport.RetryableTransport{
			Transport:        base,
			NumRetries:       cfg.NumRetries,
			RetryTimeout:     cfg.RetryTimeout,
			RetryStatusCodes: cfg.RetryStatusCodes,
			HTTPHeaders:      cfg.HTTPHeaders,
		},
	}
}

func createCloudIntegrationsClient(client *common.Client, providerConfig ProviderConfig) error {
	providerHeaders, err := getHTTPHeadersMap(providerConfig)
	if err != nil {
		return fmt.Errorf("failed to get provider default HTTP headers: %w", err)
	}

	apiClient, err := cloudintegrationsapi.NewClient(
		client.GrafanaAPIURL,
		client.GrafanaAPIConfig.APIKey,
		getRetryClient(providerConfig),
		providerConfig.UserAgent.ValueString(),
		providerHeaders,
	)
	if err != nil {
		return err
	}

	if client.GrafanaAPI != nil {
		apiClient.SetFoldersClient(client.GrafanaAPI.Folders)
		apiClient.SetDashboardsClient(client.GrafanaAPI.Dashboards)
	}

	client.CloudIntegrationsAPIClient = apiClient
	return nil
}

func createGrafanaAppPlatformClient(client *common.Client, cfg ProviderConfig, jar http.CookieJar) error {
	rcfg := rest.Config{
		UserAgent: cfg.UserAgent.ValueString(),
		Host:      cfg.URL.ValueString(),
		APIPath:   "/apis",
	}

	tlsClientConfig, err := parseTLSconfig(cfg)
	if err != nil {
		return err
	}

	// Kubernetes really is wonderful, huh.
	// tl;dr it has it's own TLSClientConfig,
	// and it's not compatible with the one from the "crypto/tls" package.
	rcfg.TLSClientConfig = rest.TLSClientConfig{
		Insecure: tlsClientConfig.InsecureSkipVerify,
	}

	if len(tlsClientConfig.CertData) > 0 {
		rcfg.CertData = tlsClientConfig.CertData
	}

	if len(tlsClientConfig.KeyData) > 0 {
		rcfg.KeyData = tlsClientConfig.KeyData
	}

	if len(tlsClientConfig.CAData) > 0 {
		rcfg.CAData = tlsClientConfig.CAData
	}

	userInfo, orgID, apiKey, err := parseAuth(cfg)
	if err != nil {
		return err
	}

	switch {
	case apiKey != "":
		if orgID > 1 {
			return fmt.Errorf("org_id is only supported with basic auth. API keys are already org-scoped")
		}

		rcfg.BearerToken = apiKey
	case userInfo != nil:
		rcfg.Username = userInfo.Username()
		if p, ok := userInfo.Password(); ok {
			rcfg.Password = p

			// Per-resource org_id overrides require basic auth AND a self-hosted instance:
			// org namespaces (org-<id>) only exist on self-hosted Grafana. A Grafana Cloud
			// stack is addressed by stack_id (stacks-<id>), so an override there would target
			// a non-existent namespace — disallow it even under basic auth.
			client.CanOverrideOrg = cfg.StackID.ValueInt64() == 0
		}
	}

	client.GrafanaOrgID = cfg.OrgID.ValueInt64()
	client.GrafanaStackID = cfg.StackID.ValueInt64()
	client.GrafanaAppPlatformAPIClientID = appplatform.DefaultManagerIdentity
	tlsConfig, _ := tlsClientConfig.TLSConfig()

	providerHeaders, err := getHTTPHeadersMap(cfg)
	if err != nil {
		return fmt.Errorf("failed to get provider default HTTP headers: %w", err)
	}

	// The round-tripper injects auth + common headers.
	roundTripper := newGrafanaHTTPRoundTripper(tlsConfig, userInfo, apiKey, client.GrafanaOrgID, providerHeaders)
	// we then wrap it with a retry-able client.
	client.GrafanaHTTPClient = getRetryClientFrom(cfg, &http.Client{Transport: roundTripper, Jar: jar})

	// Auth credentials are set in the `rest.Config` struct. Here, we're just
	// using the grafanaHTTPRoundTripper as a way to inject common headers to
	// k8s requests. client-go's http.Client has no jar, so the round-tripper
	// keeps the auth proxy cookies.
	rcfg.Wrap(func(rt http.RoundTripper) http.RoundTripper {
		return &grafanaHTTPRoundTripper{
			base:         rt,
			orgID:        client.GrafanaOrgID,
			extraHeaders: providerHeaders,
			jar:          jar,
		}
	})

	client.GrafanaAppPlatformAPI = appplatformclient.New(rcfg, client)

	return nil
}

func createMLClient(client *common.Client, providerConfig ProviderConfig) error {
	mlcfg := mlapi.Config{
		BasicAuth:   client.GrafanaAPIConfig.BasicAuth,
		BearerToken: client.GrafanaAPIConfig.APIKey,
		Client:      getRetryClient(providerConfig),
	}
	mlURL := client.GrafanaAPIURL
	if !strings.HasSuffix(mlURL, "/") {
		mlURL += "/"
	}
	mlURL += "api/plugins/grafana-ml-app/resources"
	var err error
	client.MLAPI, err = mlapi.New(mlURL, mlcfg)
	return err
}

func createSLOClient(client *common.Client, providerConfig ProviderConfig) error {
	var err error

	sloConfig := slo.NewConfiguration()
	sloConfig.Host = client.GrafanaAPIURLParsed.Host
	sloConfig.Scheme = client.GrafanaAPIURLParsed.Scheme
	sloConfig.DefaultHeader, err = getHTTPHeadersMap(providerConfig)
	sloConfig.DefaultHeader["Authorization"] = "Bearer " + providerConfig.Auth.ValueString()
	sloConfig.UserAgent = providerConfig.UserAgent.ValueString()
	sloConfig.HTTPClient = getRetryClient(providerConfig)
	client.SLOClient = slo.NewAPIClient(sloConfig)

	return err
}

func createIncidentClient(client *common.Client) {
	const incidentAPIPath = "/api/plugins/grafana-irm-app/resources/api/v1/"
	c := incident.NewClient(client.GrafanaSubpath(incidentAPIPath), "")

	c.BeforeRequest = nil
	// inject an authenticated + retry-aware HTTP client
	c.HTTPClient = client.GrafanaHTTPClient
	client.IncidentClient = c
}

func createCloudClient(client *common.Client, providerConfig ProviderConfig) error {
	openAPIConfig := gcom.NewConfiguration()
	parsedURL, err := url.Parse(providerConfig.CloudAPIURL.ValueString())
	if err != nil {
		return err
	}
	openAPIConfig.Host = parsedURL.Host
	openAPIConfig.Scheme = parsedURL.Scheme
	openAPIConfig.HTTPClient = getRetryClient(providerConfig)
	openAPIConfig.DefaultHeader["Authorization"] = "Bearer " + providerConfig.CloudAccessPolicyToken.ValueString()
	openAPIConfig.UserAgent = providerConfig.UserAgent.String()
	httpHeaders, err := getHTTPHeadersMap(providerConfig)
	if err != nil {
		return err
	}
	maps.Copy(openAPIConfig.DefaultHeader, httpHeaders)
	client.GrafanaCloudAPI = gcom.NewAPIClient(openAPIConfig)

	return nil
}

// createOnCallClient builds an OnCall client. An explicit oncall_url is used as
// is. Otherwise the backend URL is resolved lazily on first use from the
// grafana-irm-app plugin settings, looked up with the Grafana auth token. OnCall
// API calls use oncall_access_token when set (it takes precedence because a
// user who set it may have done so precisely because their Grafana auth token
// lacks OnCall permissions) and otherwise fall back to the Grafana auth token.
// Requests are retried according to the provider's retries and retry_wait.
func createOnCallClient(providerConfig ProviderConfig) (*onCallAPI.Client, error) {
	tlsClientConfig, err := parseTLSconfig(providerConfig)
	if err != nil {
		return nil, err
	}
	tlsConfig, err := tlsClientConfig.TLSConfig()
	if err != nil {
		return nil, err
	}

	var onCallClient *onCallAPI.Client
	if oncallURL := providerConfig.OncallURL.ValueString(); oncallURL != "" {
		token := providerConfig.OncallAccessToken.ValueString()
		if token == "" {
			token = providerConfig.Auth.ValueString()
		}
		onCallClient, err = onCallAPI.NewWithGrafanaURL(oncallURL, token, providerConfig.URL.ValueString())
	} else {
		onCallClient, err = onCallAPI.NewWithGrafanaAutodiscovery(
			providerConfig.URL.ValueString(),
			providerConfig.Auth.ValueString(),
			providerConfig.OncallAccessToken.ValueString(),
			"",
		)
	}
	if err != nil {
		return nil, err
	}

	// The OnCall client sets its own Authorization header, so it gets a plain
	// TLS transport rather than the Grafana round-tripper. With autodiscovery the
	// same client also reaches Grafana for the plugin settings lookup.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = tlsConfig
	onCallClient.SetHTTPClient(getOnCallRetryClient(providerConfig, &http.Client{Transport: transport}))
	// Retries happen in the HTTP client above, so the OnCall client's own retry
	// loop is disabled to avoid multiplying attempts.
	onCallClient.SetRetryPolicy(func(context.Context, *http.Response, error) (bool, error) {
		return false, nil
	})
	return onCallClient, nil
}

// getOnCallRetryClient is getRetryClientFrom with a backoff suited to the OnCall
// API rate limit. OnCall sends a Retry-After that only covers the next free slot
// of a shared per-minute budget, often 1s, so concurrent clients retrying after
// exactly that delay mostly get throttled again. The backoff waits at least
// Retry-After but keeps growing exponentially, with jitter to spread clients out.
func getOnCallRetryClient(providerConfig ProviderConfig, httpClient *http.Client) *http.Client {
	retryClient := newRetryClient(providerConfig, httpClient)
	retryClient.Backoff = onCallBackoff
	// Return the last response once retries run out, so the OnCall client
	// reports its status and message instead of a nested "giving up" error.
	retryClient.ErrorHandler = retryablehttp.PassthroughErrorHandler
	return retryClient.StandardClient()
}

func onCallBackoff(minWait, maxWait time.Duration, attemptNum int, resp *http.Response) time.Duration {
	// With zero bounds DefaultBackoff only returns the Retry-After delay, if any.
	retryAfter := retryablehttp.DefaultBackoff(0, 0, 0, resp)
	if minWait >= maxWait {
		// retry_wait sets a fixed wait.
		return max(maxWait, retryAfter)
	}
	exp := math.Min(math.Pow(2, float64(attemptNum))*float64(minWait), float64(maxWait))
	// Jitter between half and the full exponential delay.
	sleep := time.Duration(exp/2 + rand.Float64()*exp/2) //nolint:gosec // jitter does not need a secure source
	if retryAfter > 0 {
		// Retry-After is a floor. Jitter above it keeps clients that got the
		// same value from retrying at the same moment.
		sleep = max(sleep, retryAfter+time.Duration(rand.Float64()*exp/2)) //nolint:gosec // jitter does not need a secure source
	}
	return sleep
}

func createCloudProviderClient(client *common.Client, providerConfig ProviderConfig) error {
	providerHeaders, err := getHTTPHeadersMap(providerConfig)
	if err != nil {
		return fmt.Errorf("failed to get provider default HTTP headers: %w", err)
	}
	providerHeaders["User-Agent"] = providerConfig.UserAgent.ValueString()

	apiClient, err := cloudproviderapi.NewClient(
		providerConfig.CloudProviderAccessToken.ValueString(),
		providerConfig.CloudProviderURL.ValueString(),
		getRetryClient(providerConfig),
		providerHeaders,
	)
	if err != nil {
		return err
	}
	client.CloudProviderAPI = apiClient
	return nil
}

func createFrontendO11yClient(client *common.Client, providerConfig ProviderConfig) error {
	providerHeaders, err := getHTTPHeadersMap(providerConfig)
	if err != nil {
		return fmt.Errorf("failed to get provider default HTTP headers: %w", err)
	}

	var token string
	if providerConfig.FrontendO11yAPIAccessToken.IsNull() {
		token = providerConfig.CloudAccessPolicyToken.ValueString()
	} else {
		token = providerConfig.FrontendO11yAPIAccessToken.ValueString()
	}

	cURL, err := url.Parse(providerConfig.CloudAPIURL.ValueString())
	if err != nil {
		return err
	}

	cHostParts := strings.Split(cURL.Host, ".")
	if len(cHostParts) < 2 {
		return fmt.Errorf("invalid cloud url")
	}
	// https://grafana.com -> grafana.net
	cHost := fmt.Sprintf("%s.net", cHostParts[len(cHostParts)-2])

	apiClient, err := frontendo11yapi.NewClient(
		providerConfig.FrontendO11YAPIURL.ValueString(),
		cHost,
		token,
		getRetryClient(providerConfig),
		providerConfig.UserAgent.ValueString(),
		providerHeaders,
	)
	if err != nil {
		return err
	}
	client.FrontendO11yAPIClient = apiClient
	return nil
}

func createAssistantClient(client *common.Client, providerConfig ProviderConfig) error {
	providerHeaders, err := getHTTPHeadersMap(providerConfig)
	if err != nil {
		return fmt.Errorf("failed to get provider default HTTP headers: %w", err)
	}

	userInfo, _, apiKey, err := parseAuth(providerConfig)
	if err != nil {
		return err
	}

	apiClient, err := assistantapi.NewClient(
		client.GrafanaAPIURL,
		userInfo,
		apiKey,
		getRetryClient(providerConfig),
		providerConfig.UserAgent.ValueString(),
		providerHeaders,
	)
	if err != nil {
		return err
	}
	client.AssistantAPIClient = apiClient
	return nil
}

func createAgento11yClient(client *common.Client, providerConfig ProviderConfig) error {
	providerHeaders, err := getHTTPHeadersMap(providerConfig)
	if err != nil {
		return fmt.Errorf("failed to get provider default HTTP headers: %w", err)
	}

	userInfo, _, apiKey, err := parseAuth(providerConfig)
	if err != nil {
		return err
	}

	apiClient, err := agento11yapi.NewClient(
		client.GrafanaAPIURL,
		userInfo,
		apiKey,
		getRetryClient(providerConfig),
		providerConfig.UserAgent.ValueString(),
		providerHeaders,
	)
	if err != nil {
		return err
	}
	client.Agento11yAPIClient = apiClient
	return nil
}

func createConnectionsClient(client *common.Client, providerConfig ProviderConfig) error {
	providerHeaders, err := getHTTPHeadersMap(providerConfig)
	if err != nil {
		return fmt.Errorf("failed to get provider default HTTP headers: %w", err)
	}

	apiClient, err := connectionsapi.NewClient(
		providerConfig.ConnectionsAPIAccessToken.ValueString(),
		providerConfig.ConnectionsAPIURL.ValueString(),
		getRetryClient(providerConfig),
		providerConfig.UserAgent.ValueString(),
		providerHeaders,
	)
	if err != nil {
		return err
	}
	client.ConnectionsAPIClient = apiClient
	return nil
}

func createK6Client(client *common.Client, providerConfig ProviderConfig) error {
	k6Cfg := k6.NewConfiguration()
	if !providerConfig.K6URL.IsNull() {
		k6Cfg.Servers = []k6.ServerConfiguration{
			{URL: providerConfig.K6URL.ValueString()},
		}
	}
	k6Cfg.UserAgent = providerConfig.UserAgent.ValueString()

	k6Cfg.HTTPClient = getRetryClient(providerConfig)

	httpHeaders, err := getHTTPHeadersMap(providerConfig)
	if err != nil {
		return err
	}
	maps.Copy(k6Cfg.DefaultHeader, httpHeaders)

	var stackID int32
	if stackID, err = common.ToInt32(providerConfig.StackID.ValueInt64()); err != nil {
		return fmt.Errorf("could not convert stack_id to int32: %s", err.Error())
	}

	client.K6APIClient = k6.NewAPIClient(k6Cfg)
	client.K6APIConfig = &k6providerapi.K6APIConfig{
		Token:   providerConfig.K6AccessToken.ValueString(),
		StackID: stackID,
	}
	return nil
}

func createFleetManagementClient(client *common.Client, providerConfig ProviderConfig) error {
	providerHeaders, err := getHTTPHeadersMap(providerConfig)
	if err != nil {
		return fmt.Errorf("failed to get provider default HTTP headers: %w", err)
	}

	client.FleetManagementClient = fleetmanagementapi.NewClient(
		providerConfig.FleetManagementAuth.ValueString(),
		providerConfig.FleetManagementURL.ValueString(),
		getRetryClient(providerConfig),
		providerConfig.UserAgent.ValueString(),
		providerHeaders,
	)

	return nil
}

func createAdaptiveTracesClient(client *common.Client, providerConfig ProviderConfig) error {
	providerHeaders, err := getHTTPHeadersMap(providerConfig)
	if err != nil {
		return fmt.Errorf("failed to get provider default HTTP headers: %w", err)
	}

	client.AdaptiveTracesClient = adaptivetracesapi.NewClient(
		providerConfig.AdaptiveTracesAuth.ValueString(),
		providerConfig.AdaptiveTracesURL.ValueString(),
		getRetryClient(providerConfig),
		providerConfig.UserAgent.ValueString(),
		providerHeaders,
	)

	return nil
}

// Sets a custom HTTP Header on all requests coming from the Grafana Terraform Provider to Grafana-Terraform-Provider: true
// in addition to any headers set within the `http_headers` field or the `GRAFANA_HTTP_HEADERS` environment variable
func getHTTPHeadersMap(providerConfig ProviderConfig) (map[string]string, error) {
	headers := map[string]string{
		"Grafana-Terraform-Provider":         "true",
		"Grafana-Terraform-Provider-Version": providerConfig.Version.ValueString(),
	}
	for k, v := range providerConfig.HTTPHeaders.Elements() {
		if vString, ok := v.(types.String); ok {
			headers[k] = vString.ValueString()
		} else {
			return nil, fmt.Errorf("invalid header value for %s: %v", k, v)
		}
	}

	return headers, nil
}

func createAssertsClientIfConfigured(client *common.Client, providerConfig ProviderConfig) error {
	if !providerConfig.Auth.IsNull() && !providerConfig.URL.IsNull() {
		return createAssertsClient(client, providerConfig)
	}
	return nil
}

func createAssertsClient(client *common.Client, providerConfig ProviderConfig) error {
	providerHeaders, err := getHTTPHeadersMap(providerConfig)
	if err != nil {
		return fmt.Errorf("failed to get provider default HTTP headers: %w", err)
	}

	// Create configuration for the generated Asserts client
	cfg := assertsapi.NewConfiguration()
	cfg.Host = client.GrafanaAPIURLParsed.Host
	cfg.Scheme = client.GrafanaAPIURLParsed.Scheme
	cfg.UserAgent = providerConfig.UserAgent.ValueString()
	cfg.HTTPClient = getRetryClient(providerConfig)

	// Override the server configuration to point to Grafana plugin API
	// The generated client expects /v1/config/... paths, so we set the base to the plugin resources path
	baseURL := fmt.Sprintf("%s://%s/api/plugins/grafana-asserts-app/resources/asserts/api-server", cfg.Scheme, cfg.Host)
	cfg.Servers = assertsapi.ServerConfigurations{
		{
			URL:         baseURL,
			Description: "Grafana Cloud API Gateway for Asserts",
		},
	}

	// Set default headers including authorization
	if cfg.DefaultHeader == nil {
		cfg.DefaultHeader = make(map[string]string)
	}

	// Add provider headers
	maps.Copy(cfg.DefaultHeader, providerHeaders)

	// Add authorization header - this will be overridden per request with stack-specific auth
	cfg.DefaultHeader["Authorization"] = "Bearer " + providerConfig.Auth.ValueString()

	// Create the API client
	apiClient := assertsapi.NewAPIClient(cfg)
	client.AssertsAPIClient = apiClient
	return nil
}

func createTempFileIfLiteral(value string) (path string, tempFile bool, err error) {
	if value == "" {
		return "", false, nil
	}

	if _, err := os.Stat(value); errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENAMETOOLONG) {
		// value is not a file path, assume it's a literal
		f, err := os.CreateTemp("", "grafana-provider-tls")
		if err != nil {
			return "", false, err
		}
		if _, err := f.WriteString(value); err != nil {
			return "", false, err
		}
		if err := f.Close(); err != nil {
			return "", false, err
		}
		return f.Name(), true, nil
	}

	return value, false, nil
}

func parseAuth(providerConfig ProviderConfig) (*url.Userinfo, int64, string, error) {
	auth := strings.SplitN(providerConfig.Auth.ValueString(), ":", 2)
	var orgID int64 = 1

	if len(auth) == 2 {
		user := strings.TrimSpace(auth[0])
		pass := strings.TrimSpace(auth[1])
		return url.UserPassword(user, pass), orgID, "", nil
	} else if auth[0] != "anonymous" {
		apiKey := strings.TrimSpace(auth[0])
		return nil, 0, apiKey, nil
	}
	return nil, 0, "", nil
}

type TLSConfig struct {
	CAData             []byte
	CertData           []byte
	KeyData            []byte
	InsecureSkipVerify bool
}

func (t TLSConfig) TLSConfig() (*tls.Config, error) {
	pool, err := x509.SystemCertPool()
	if err != nil {
		return nil, fmt.Errorf("failed to get system certificate pool: %w", err)
	}

	res := &tls.Config{
		// gosec is stating the obvious here.
		// G402: TLS InsecureSkipVerify may be true. (gosec)
		// nolint: gosec
		InsecureSkipVerify: t.InsecureSkipVerify,
		RootCAs:            pool,
	}

	if len(t.CAData) > 0 {
		if !res.RootCAs.AppendCertsFromPEM(t.CAData) {
			return nil, fmt.Errorf("failed to append CA data")
		}
	}

	if len(t.CertData) > 0 && len(t.KeyData) > 0 {
		cert, err := tls.X509KeyPair(t.CertData, t.KeyData)
		if err != nil {
			return nil, err
		}

		res.Certificates = []tls.Certificate{cert}
	}

	return res, nil
}

func parseTLSconfig(providerConfig ProviderConfig) (*TLSConfig, error) {
	res := &TLSConfig{
		InsecureSkipVerify: providerConfig.InsecureSkipVerify.ValueBool(),
	}

	tlsKeyFile, tempFile, err := createTempFileIfLiteral(providerConfig.TLSKey.ValueString())
	if err != nil {
		return nil, err
	}
	if tempFile {
		defer os.Remove(tlsKeyFile)
	}
	tlsCertFile, tempFile, err := createTempFileIfLiteral(providerConfig.TLSCert.ValueString())
	if err != nil {
		return nil, err
	}
	if tempFile {
		defer os.Remove(tlsCertFile)
	}
	caCertFile, tempFile, err := createTempFileIfLiteral(providerConfig.CACert.ValueString())
	if err != nil {
		return nil, err
	}
	if tempFile {
		defer os.Remove(caCertFile)
	}

	if caCertFile != "" {
		ca, err := os.ReadFile(caCertFile)
		if err != nil {
			return nil, err
		}
		res.CAData = ca
	}

	if tlsCertFile != "" {
		certData, err := os.ReadFile(tlsCertFile)
		if err != nil {
			return nil, err
		}
		res.CertData = certData
	}

	if tlsKeyFile != "" {
		keyData, err := os.ReadFile(tlsKeyFile)
		if err != nil {
			return nil, err
		}
		res.KeyData = keyData
	}

	return res, nil
}

func setToStringArray(set []attr.Value) []string {
	var result []string
	for _, v := range set {
		result = append(result, v.(types.String).ValueString())
	}
	return result
}

// newGrafanaHTTPRoundTripper builds an http.RoundTripper with TLS, auth, and headers
// matching the provider configuration.
func newGrafanaHTTPRoundTripper(tlsConfig *tls.Config, userInfo *url.Userinfo, apiKey string, orgID int64, extraHeaders map[string]string) *grafanaHTTPRoundTripper {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if tlsConfig != nil {
		transport.TLSClientConfig = tlsConfig.Clone()
	}

	return &grafanaHTTPRoundTripper{
		base:         transport,
		userInfo:     userInfo,
		apiKey:       apiKey,
		orgID:        orgID,
		extraHeaders: extraHeaders,
	}
}

// grafanaHTTPRoundTripper injects auth and headers into every request,
// matching the provider's Grafana API configuration.
type grafanaHTTPRoundTripper struct {
	base         http.RoundTripper
	userInfo     *url.Userinfo
	apiKey       string
	extraHeaders map[string]string
	orgID        int64
	// jar, when set, keeps cookies for http.Clients without a jar of their own (client-go).
	jar http.CookieJar
}

func (rt *grafanaHTTPRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	for key, value := range rt.extraHeaders {
		req.Header.Set(key, value)
	}
	if rt.orgID > 0 {
		req.Header.Set("X-Grafana-Org-Id", strconv.FormatInt(rt.orgID, 10))
	}

	switch {
	case rt.apiKey != "":
		req.Header.Set("Authorization", "Bearer "+rt.apiKey)
	case rt.userInfo != nil:
		password, _ := rt.userInfo.Password()
		req.SetBasicAuth(rt.userInfo.Username(), password)
	}

	if rt.jar == nil {
		return rt.base.RoundTrip(req)
	}
	for _, cookie := range rt.jar.Cookies(req.URL) {
		req.AddCookie(cookie)
	}
	resp, err := rt.base.RoundTrip(req)
	if err == nil {
		rt.jar.SetCookies(req.URL, resp.Cookies())
	}
	return resp, err
}

func getRetryClient(providerConfig ProviderConfig) *http.Client {
	return getRetryClientFrom(providerConfig, cleanhttp.DefaultPooledClient())
}

func getRetryClientFrom(providerConfig ProviderConfig, httpClient *http.Client) *http.Client {
	return newRetryClient(providerConfig, httpClient).StandardClient()
}

func newRetryClient(providerConfig ProviderConfig, httpClient *http.Client) *retryablehttp.Client {
	retryClient := retryablehttp.NewClient()
	retryClient.HTTPClient = httpClient
	retryClient.RetryMax = int(providerConfig.Retries.ValueInt64())
	if wait := providerConfig.RetryWait.ValueInt64(); wait > 0 {
		retryClient.RetryWaitMin = time.Second * time.Duration(wait)
		retryClient.RetryWaitMax = time.Second * time.Duration(wait)
	}
	return retryClient
}
