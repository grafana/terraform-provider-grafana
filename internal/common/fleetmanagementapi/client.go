package fleetmanagementapi

import (
	"encoding/base64"
	"net/http"

	"github.com/grafana/fleet-management-api/api/gen/proto/go/collector/v2/collectorv2connect"
	"github.com/grafana/fleet-management-api/api/gen/proto/go/pipeline/v2/pipelinev2connect"
)

type Client struct {
	CollectorServiceClient collectorv2connect.CollectorServiceClient
	PipelineServiceClient  pipelinev2connect.PipelineServiceClient
}

func NewClient(auth string, url string, client *http.Client, userAgent string, headers map[string]string) *Client {
	httpClient := newHTTPClient(client, auth, userAgent, headers)

	collectorClient := collectorv2connect.NewCollectorServiceClient(httpClient, url)
	pipelineClient := pipelinev2connect.NewPipelineServiceClient(httpClient, url)

	return &Client{
		CollectorServiceClient: collectorClient,
		PipelineServiceClient:  pipelineClient,
	}
}

func newHTTPClient(client *http.Client, auth string, userAgent string, headers map[string]string) *http.Client {
	baseTransport := client.Transport
	if baseTransport == nil {
		baseTransport = http.DefaultTransport
	}

	return &http.Client{
		Transport: &transport{
			auth:          auth,
			userAgent:     userAgent,
			headers:       headers,
			baseTransport: baseTransport,
		},
		CheckRedirect: client.CheckRedirect,
		Jar:           client.Jar,
		Timeout:       client.Timeout,
	}
}

type transport struct {
	auth          string
	userAgent     string
	headers       map[string]string
	baseTransport http.RoundTripper
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	encoded := base64.StdEncoding.EncodeToString([]byte(t.auth))
	clone.Header.Set("Authorization", "Basic "+encoded)

	if t.userAgent != "" {
		clone.Header.Set("User-Agent", t.userAgent)
	}

	for key, value := range t.headers {
		clone.Header.Set(key, value)
	}

	return t.baseTransport.RoundTrip(clone)
}
