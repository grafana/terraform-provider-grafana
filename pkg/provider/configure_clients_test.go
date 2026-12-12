package provider

import (
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync/atomic"
	"testing"
	"time"

	onCallAPI "github.com/grafana/amixr-api-go-client"
	"github.com/grafana/grafana-app-sdk/resource"
	"github.com/grafana/grafana-openapi-client-go/models"
	v2 "github.com/grafana/grafana/apps/dashboard/pkg/apis/dashboard/v2"
	"github.com/grafana/incident-go"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/errors"
)

func TestCreateTempFileIfLiteral(t *testing.T) {
	t.Run("Test with empty string value returns empty and does not create temp file", func(t *testing.T) {
		path, tempFile, err := createTempFileIfLiteral("")
		require.NoError(t, err)
		require.False(t, tempFile, "Expected temp file to not be created")
		require.Empty(t, path)
	})
	t.Run("Test file path returns given path and does not create a temp file", func(t *testing.T) {
		// Create a temporary file to simulate an existing file
		tmp, err := os.CreateTemp(t.TempDir(), "existing-file")
		require.NoError(t, err)

		path, tempFile, err := createTempFileIfLiteral(tmp.Name())
		require.NoError(t, err)
		require.False(t, tempFile, "Expected temp file to not be created")
		require.Equal(t, tmp.Name(), path)
	})

	t.Run("Test with short literal creates temp file and path", func(t *testing.T) {
		caCert := "certTest"

		path, tempFile, err := createTempFileIfLiteral(caCert)
		require.NoError(t, err)
		require.True(t, tempFile, "Expected temp file to be created")
		require.NotEmpty(t, path)

		// Validate the file was created and has the correct content
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, caCert, string(content))

		// Clean up the temporary file
		require.NoError(t, os.Remove(path))
	})

	t.Run("Test with a certificate literal creates temp file and path", func(t *testing.T) {
		caCert := ` -----BEGIN CERTIFICATE-----
	MIIDXTCCAkWgAwIBAgIJAMW9UJtz1MoNMA0GCSqGSIb3DQEBCwUAMEUxCzAJBgNV
	BAYTAkFVMRMwEQYDVQQIDApxdWVlbnNsYW5kMRAwDgYDVQQHDAdicmlzYmFuZTEN
	MAsGA1UECgwEVGVzdDAeFw0xODA2MTAwNzU1NDJaFw0xOTA2MTAwNzU1NDJaMEUx
	CzAJBgNVBAYTAkFVMRMwEQYDVQQIDApxdWVlbnNsYW5kMRAwDgYDVQQHDAdicmlz
	YmFuZTENMAsGA1UECgwEVGVzdDCCASIwDQYJKoZIhvcNAQEBBQADggEPADCCAQoC
	ggEBAK1lpt+lPZJbG7yMYYWzjk8FwGbM3vlUJlC2aQHJ18T2aTtsOaZC1deKtwGR
	qBZMyel3hG0XayZmFQO2DAnOScgn4j+jPEFLWswg+U4MgH80+PA4wHzm+E0v68qD
	S+cA9If1D2I0gtT6jKPm3WYwZ/r0GUn8/JjgiIhCZGfXArH39V2D2KNhJ3W0b7T6
	isfbsHvSKWs/49q8w5J/yN8GOh/n/rThBfhM3FQ2eDdVR1QfvvX5KT69aXhtJlD9
	Z5H8z9DnD8BZxBrzE5hEO74KK13CvAFeKbVp7KvXf6NOy4W31lUd6lmzZ+lR+IxO
	NHElgJoaJ2F2y4XcFXY1cQFhKjkCAwEAAaNQME4wHQYDVR0OBBYEFLPkkSMxs/PR
	1E7VwDhRu5DTHwrNMB8GA1UdIwQYMBaAFLPkkSMxs/PR1E7VwDhRu5DTHwrNMAwG
	A1UdEwQFMAMBAf8wDQYJKoZIhvcNAQELBQADggEBAK1lpt+lPZJbG7yMYYWzjk8F
	wGbM3vlUJlC2aQHJ18T2aTtsOaZC1deKtwGRqBZMyel3hG0XayZmFQO2DAnOScgn
	4j+jPEFLWswg+U4MgH80+PA4wHzm+E0v68qDS+cA9If1D2I0gtT6jKPm3WYwZ/r0
	GUn8/JjgiIhCZGfXArH39V2D2KNhJ3W0b7T6isfbsHvSKWs/49q8w5J/yN8GOh/n
	/rThBfhM3FQ2eDdVR1QfvvX5KT69aXhtJlD9Z5H8z9DnD8BZxBrzE5hEO74KK13C
	vAFeKbVp7KvXf6NOy4W31lUd6lmzZ+lR+IxONHElgJoaJ2F2y4XcFXY1cQFhKjkC
	AwEAAaNQME4wHQYDVR0OBBYEFLPkkSMxs/PR1E7VwDhRu5DTHwrNMB8GA1UdIwQY
	MBaAFLPkkSMxs/PR1E7VwDhRu5DTHwrNMAwGA1UdEwQFMAMBAf8wDQYJKoZIhvcN
	AQELBQADggEBAK1lpt+lPZJbG7yMYYWzjk8FwGbM3vlUJlC2aQHJ18T2aTtsOaZC
	1deKtwGRqBZMyel3hG0XayZmFQO2DAnOScgn4j+jPEFLWswg+U4MgH80+PA4wHzm
	+E0v68qDS+cA9If1D2I0gtT6jKPm3WYwZ/r0GUn8/JjgiIhCZGfXArH39V2D2KNh
	J3W0b7T6isfbsHvSKWs/49q8w5J/yN8GOh/n/rThBfhM3FQ2eDdVR1QfvvX5KT69
	aXhtJlD9Z5H8z9DnD8BZxBrzE5hEO74KK13CvAFeKbVp7KvXf6NOy4W31lUd6lmz
	Z+lR+IxONHElgJoaJ2F2y4XcFXY1cQFhKjkCAwEAAaNQME4wHQYDVR0OBBYEFLPk
	kSMxs/PR1E7VwDhRu5DTHwrNMB8GA1UdIwQYMBaAFLPkkSMxs/PR1E7VwDhRu5DT
	HwrNMAwGA1UdEwQFMAMBAf8wDQYJKoZIhvcNAQELBQADggEBAK1lpt+lPZJbG7yM
	YYWzjk8FwGbM3vlUJl=
    -----END CERTIFICATE-----`

		path, tempFile, err := createTempFileIfLiteral(caCert)
		require.NoError(t, err)
		require.True(t, tempFile, "Expected temp file to be created")
		require.NotEmpty(t, path)

		// Check if the file exists and has the correct content
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, caCert, string(content))

		// Clean up the temporary file
		require.NoError(t, os.Remove(path))
	})
}

func TestGrafanaHTTPRoundTripperSendsBearerAuth(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer my-api-key", r.Header.Get("Authorization"))
		assert.Equal(t, "42", r.Header.Get("X-Grafana-Org-Id"))
		assert.Equal(t, "custom-value", r.Header.Get("X-Custom-Header"))
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := &http.Client{
		Transport: newGrafanaHTTPRoundTripper(nil, nil, "my-api-key", 42, map[string]string{"X-Custom-Header": "custom-value"}),
	}

	resp, err := client.Get(server.URL)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestGrafanaHTTPRoundTripperSendsBasicAuth(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		username, password, ok := r.BasicAuth()
		assert.True(t, ok, "expected basic auth")
		assert.Equal(t, "admin", username)
		assert.Equal(t, "secret", password)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	userInfo := url.UserPassword("admin", "secret")
	client := &http.Client{
		Transport: newGrafanaHTTPRoundTripper(nil, userInfo, "", 0, map[string]string{}),
	}

	resp, err := client.Get(server.URL)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestGrafanaHTTPRoundTripperNoAuthWhenNoneConfigured(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Empty(t, r.Header.Get("Authorization"))
		_, _, ok := r.BasicAuth()
		assert.False(t, ok, "expected no basic auth")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := &http.Client{
		Transport: newGrafanaHTTPRoundTripper(nil, nil, "", 0, map[string]string{}),
	}

	resp, err := client.Get(server.URL)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestCreateGrafanaAppPlatformClientCanOverrideOrg(t *testing.T) {
	testCases := []struct {
		name string
		auth string
		// stackID > 0 means a Grafana Cloud stack is configured.
		stackID int64
		want    bool
	}{
		{name: "basic auth, self-hosted", auth: "admin:admin", stackID: 0, want: true},
		{name: "basic auth, cloud stack", auth: "admin:admin", stackID: 7, want: false},
		{name: "api key, self-hosted", auth: "someapikey", stackID: 0, want: false},
		{name: "anonymous, self-hosted", auth: "anonymous", stackID: 0, want: false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			client := &common.Client{}
			cfg := ProviderConfig{
				URL:     types.StringValue("http://localhost:3000"),
				Auth:    types.StringValue(tc.auth),
				StackID: types.Int64Value(tc.stackID),
			}

			require.NoError(t, createGrafanaAppPlatformClient(client, cfg, nil))
			assert.Equal(t, tc.want, client.CanOverrideOrg)
		})
	}
}

func TestCreateClients(t *testing.T) {
	testCases := []struct {
		name     string
		config   ProviderConfig
		expected func(c *common.Client, err error)
	}{
		{
			name: "http with Grafana Cloud",
			config: ProviderConfig{
				URL:  types.StringValue("http://myinstance.grafana.net"),
				Auth: types.StringValue("myapikey"),
			},
			expected: func(c *common.Client, err error) {
				assert.EqualError(t, err, "http not supported in Grafana Cloud. Use the https scheme")
			},
		},
		{
			name: "https with Grafana Cloud",
			config: ProviderConfig{
				URL:  types.StringValue("https://myinstance.grafana.net"),
				Auth: types.StringValue("myapikey"),
			},
			expected: func(c *common.Client, err error) {
				assert.Nil(t, err)
				assert.NotNil(t, c.GrafanaAPI)
				assert.NotNil(t, c.MLAPI)
				assert.NotNil(t, c.SLOClient)
				assert.NotNil(t, c.IncidentClient)
				assert.NotNil(t, c.OnCallClient)
			},
		},
		{
			name: "http with Grafana OSS",
			config: ProviderConfig{
				URL:  types.StringValue("http://localhost:3000"),
				Auth: types.StringValue("admin:admin"),
			},
			expected: func(c *common.Client, err error) {
				assert.Nil(t, err)
				assert.NotNil(t, c.GrafanaAPI)
			},
		},
		{
			name: "Stack URL and auth set to empty strings, OnCall URL set",
			config: ProviderConfig{
				URL:       types.StringValue(""),
				Auth:      types.StringValue(""),
				OncallURL: types.StringValue("http://oncall.url"),
			},
			expected: func(c *common.Client, err error) {
				assert.Nil(t, err)
				assert.NotNil(t, c.GrafanaAPI)
			},
		},
		{
			name: "OnCall client using original config (not setting Grafana URL)",
			config: ProviderConfig{
				OncallAccessToken: types.StringValue("oncall-token"),
				OncallURL:         types.StringValue("http://oncall.url"),
			},
			expected: func(c *common.Client, err error) {
				assert.Nil(t, err)
				assert.NotNil(t, c.OnCallClient)
				assert.Nil(t, c.OnCallClient.GrafanaURL())
			},
		},
		{
			name: "OnCall client setting Grafana URL (using Grafana URL and auth)",
			config: ProviderConfig{
				URL:       types.StringValue("http://localhost:3000"),
				Auth:      types.StringValue("service-account-token"),
				OncallURL: types.StringValue("http://oncall.url"),
			},
			expected: func(c *common.Client, err error) {
				assert.Nil(t, err)
				assert.NotNil(t, c.OnCallClient)
				assert.Equal(t, "http://localhost:3000", c.OnCallClient.GrafanaURL().String())
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := CreateClients(tc.config)
			tc.expected(c, err)
		})
	}
}

func TestCreateClientsOnCallURL(t *testing.T) {
	const (
		euOnCallURL      = "https://oncall-prod-eu-west-0.grafana.net/oncall"
		usOnCallURL      = "https://oncall-prod-us-central-0.grafana.net/oncall"
		pluginSettingsOK = `{"jsonData":{"onCallApiUrl":"` + euOnCallURL + `"}}`
	)

	testCases := []struct {
		name             string
		pluginStatus     int
		oncallURL        string
		oncallToken      string
		expectedBaseURL  string
		expectedToken    string
		expectedLookups  int32
		expectedErrorMsg string
	}{
		{
			name:            "URL derived from plugin settings",
			pluginStatus:    http.StatusOK,
			expectedBaseURL: euOnCallURL + "/api/v1/",
			expectedToken:   "service-account-token",
			expectedLookups: 1,
		},
		{
			name:            "oncall_access_token is used for OnCall calls",
			pluginStatus:    http.StatusOK,
			oncallToken:     "oncall-token",
			expectedBaseURL: euOnCallURL + "/api/v1/",
			expectedToken:   "oncall-token",
			expectedLookups: 1,
		},
		{
			name:            "explicit oncall_url is used without a lookup",
			pluginStatus:    http.StatusOK,
			oncallURL:       usOnCallURL,
			expectedBaseURL: usOnCallURL + "/api/v1/",
			expectedToken:   "service-account-token",
			expectedLookups: 0,
		},
		{
			name:             "lookup fails without oncall_url",
			pluginStatus:     http.StatusForbidden,
			expectedLookups:  1,
			expectedErrorMsg: "status 403",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var lookups atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				lookups.Add(1)
				assert.Equal(t, "/api/plugins/grafana-irm-app/settings", r.URL.Path)
				assert.Equal(t, "Bearer service-account-token", r.Header.Get("Authorization"))
				w.WriteHeader(tc.pluginStatus)
				if tc.pluginStatus == http.StatusOK {
					_, _ = w.Write([]byte(pluginSettingsOK))
				}
			}))
			defer server.Close()

			config := ProviderConfig{
				URL:  types.StringValue(server.URL),
				Auth: types.StringValue("service-account-token"),
			}
			if tc.oncallURL != "" {
				config.OncallURL = types.StringValue(tc.oncallURL)
			}
			if tc.oncallToken != "" {
				config.OncallAccessToken = types.StringValue(tc.oncallToken)
			}

			c, err := CreateClients(config)
			require.NoError(t, err)
			require.NotNil(t, c.OnCallClient)

			err = c.OnCallClient.EnsureBaseURL(t.Context())
			assert.Equal(t, tc.expectedLookups, lookups.Load())
			if tc.expectedErrorMsg != "" {
				require.ErrorContains(t, err, tc.expectedErrorMsg)
				assert.Nil(t, c.OnCallClient.BaseURL())
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expectedBaseURL, c.OnCallClient.BaseURL().String())
			assert.Empty(t, c.OnCallClient.Warnings())

			req, err := c.OnCallClient.NewRequest(http.MethodGet, "users/", nil)
			require.NoError(t, err)
			assert.Equal(t, tc.expectedToken, req.Header.Get("Authorization"))
			assert.Equal(t, server.URL, req.Header.Get("X-Grafana-URL"))
		})
	}
}

func TestCreateClientsOnCallTLS(t *testing.T) {
	// The server answers both the plugin settings lookup and OnCall calls, so
	// the same TLS settings must cover Grafana and OnCall.
	var serverURL string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/plugins/grafana-irm-app/settings":
			_, _ = w.Write([]byte(`{"jsonData":{"onCallApiUrl":"` + serverURL + `/oncall"}}`))
		case "/oncall/api/v1/users/":
			_, _ = w.Write([]byte(`{"results":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	serverURL = server.URL
	caCert := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))

	testCases := []struct {
		name             string
		oncallURL        string
		insecure         bool
		caCert           string
		expectedErrorMsg string
	}{
		{
			name:             "untrusted certificate is rejected",
			oncallURL:        server.URL + "/oncall",
			expectedErrorMsg: "certificate",
		},
		{
			name:      "insecure_skip_verify with oncall_url",
			oncallURL: server.URL + "/oncall",
			insecure:  true,
		},
		{
			name:      "ca_cert with oncall_url",
			oncallURL: server.URL + "/oncall",
			caCert:    caCert,
		},
		{
			name:   "ca_cert with the URL derived from plugin settings",
			caCert: caCert,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			config := ProviderConfig{
				URL:                types.StringValue(server.URL),
				Auth:               types.StringValue("service-account-token"),
				InsecureSkipVerify: types.BoolValue(tc.insecure),
			}
			if tc.oncallURL != "" {
				config.OncallURL = types.StringValue(tc.oncallURL)
			}
			if tc.caCert != "" {
				config.CACert = types.StringValue(tc.caCert)
			}

			c, err := CreateClients(config)
			require.NoError(t, err)
			require.NotNil(t, c.OnCallClient)

			require.NoError(t, c.OnCallClient.EnsureBaseURL(t.Context()))
			req, err := c.OnCallClient.NewRequest(http.MethodGet, "users/", nil)
			require.NoError(t, err)
			_, err = c.OnCallClient.Do(req, nil)
			if tc.expectedErrorMsg != "" {
				require.ErrorContains(t, err, tc.expectedErrorMsg)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestCreateClientsOnCallRetries(t *testing.T) {
	testCases := []struct {
		name              string
		retries           int64
		rateLimited       int32
		expectedRequests  int32
		expectRateLimited bool
	}{
		{
			name:             "rate limited request is retried",
			retries:          1,
			rateLimited:      1,
			expectedRequests: 2,
		},
		{
			name:              "retries setting bounds the attempts",
			retries:           1,
			rateLimited:       5,
			expectedRequests:  2,
			expectRateLimited: true,
		},
		{
			name:              "no retries",
			retries:           0,
			rateLimited:       1,
			expectedRequests:  1,
			expectRateLimited: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if requests.Add(1) <= tc.rateLimited {
					w.Header().Set("Retry-After", "0")
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = w.Write([]byte(`{"detail":"Request was throttled."}`))
					return
				}
				_, _ = w.Write([]byte(`{"results":[]}`))
			}))
			defer server.Close()

			c, err := CreateClients(ProviderConfig{
				URL:       types.StringValue(server.URL),
				Auth:      types.StringValue("service-account-token"),
				OncallURL: types.StringValue(server.URL + "/oncall"),
				Retries:   types.Int64Value(tc.retries),
			})
			require.NoError(t, err)

			req, err := c.OnCallClient.NewRequest(http.MethodGet, "users/", nil)
			require.NoError(t, err)
			_, err = c.OnCallClient.Do(req, nil)
			assert.Equal(t, tc.expectedRequests, requests.Load())
			if tc.expectRateLimited {
				// The final 429 reaches the OnCall client instead of a nested
				// "giving up" error from the retry client.
				var errResp *onCallAPI.ErrorResponse
				require.ErrorAs(t, err, &errResp)
				assert.Equal(t, http.StatusTooManyRequests, errResp.Response.StatusCode)
				assert.Equal(t, server.URL+"/oncall/api/v1/users/", errResp.Response.Request.URL.String())
				assert.Contains(t, err.Error(), "429 {detail: Request was throttled.}")
				assert.NotContains(t, err.Error(), "giving up")
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestOnCallBackoff(t *testing.T) {
	const (
		minWait = time.Second
		maxWait = 30 * time.Second
	)
	rateLimited := func(retryAfter string) *http.Response {
		resp := &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{}}
		if retryAfter != "" {
			resp.Header.Set("Retry-After", retryAfter)
		}
		return resp
	}

	t.Run("exponential with jitter", func(t *testing.T) {
		for attempt := range 4 {
			exp := minWait << attempt
			for range 20 {
				sleep := onCallBackoff(minWait, maxWait, attempt, rateLimited(""))
				assert.GreaterOrEqual(t, sleep, exp/2, "attempt %d", attempt)
				assert.LessOrEqual(t, sleep, exp, "attempt %d", attempt)
			}
		}
	})

	t.Run("capped at the maximum wait", func(t *testing.T) {
		for range 20 {
			sleep := onCallBackoff(minWait, maxWait, 10, rateLimited(""))
			assert.GreaterOrEqual(t, sleep, maxWait/2)
			assert.LessOrEqual(t, sleep, maxWait)
		}
	})

	t.Run("Retry-After is a floor with jitter above it", func(t *testing.T) {
		seen := map[time.Duration]bool{}
		for range 50 {
			sleep := onCallBackoff(minWait, maxWait, 0, rateLimited("1"))
			assert.GreaterOrEqual(t, sleep, time.Second)
			assert.LessOrEqual(t, sleep, 1500*time.Millisecond)
			seen[sleep] = true
		}
		assert.Greater(t, len(seen), 1, "clients that get the same Retry-After should not all wait the same time")

		for range 20 {
			sleep := onCallBackoff(minWait, maxWait, 0, rateLimited("45"))
			assert.GreaterOrEqual(t, sleep, 45*time.Second)
			assert.LessOrEqual(t, sleep, 45500*time.Millisecond)
		}
	})

	t.Run("retry_wait gives a fixed wait", func(t *testing.T) {
		assert.Equal(t, 5*time.Second, onCallBackoff(5*time.Second, 5*time.Second, 3, rateLimited("1")))
		assert.Equal(t, 10*time.Second, onCallBackoff(5*time.Second, 5*time.Second, 3, rateLimited("10")), "a longer Retry-After wins")
	})
}

func TestCreateClientsOnCallTokenOnly(t *testing.T) {
	for _, envVar := range []string{"GRAFANA_URL", "GRAFANA_AUTH", "GRAFANA_ONCALL_URL"} {
		t.Setenv(envVar, "")
	}
	config := ProviderConfig{
		OncallAccessToken: types.StringValue("oncall-token"),
	}
	require.NoError(t, config.SetDefaults())
	assert.True(t, config.OncallURL.IsNull(), "oncall_url must not have a default")

	c, err := CreateClients(config)
	require.NoError(t, err)
	require.NotNil(t, c.OnCallClient)
	require.NoError(t, c.OnCallClient.EnsureBaseURL(t.Context()))
	assert.Equal(t, "https://oncall-prod-us-central-0.grafana.net/oncall/api/v1/", c.OnCallClient.BaseURL().String())
	assert.Nil(t, c.OnCallClient.GrafanaURL())
}

func TestCreateIncidentClientRemoteHost(t *testing.T) {
	testCases := []struct {
		name     string
		url      string
		expected string
	}{
		{
			name:     "plain host",
			url:      "https://myinstance.grafana.net",
			expected: "https://myinstance.grafana.net/api/plugins/grafana-irm-app/resources/api/v1/",
		},
		{
			name:     "host with trailing slash",
			url:      "https://myinstance.grafana.net/",
			expected: "https://myinstance.grafana.net/api/plugins/grafana-irm-app/resources/api/v1/",
		},
		{
			// Grafana hosted under a subpath must keep that prefix.
			name:     "host with subpath",
			url:      "https://example.com/grafana",
			expected: "https://example.com/grafana/api/plugins/grafana-irm-app/resources/api/v1/",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := CreateClients(ProviderConfig{
				URL:  types.StringValue(tc.url),
				Auth: types.StringValue("my-api-key"),
			})
			require.NoError(t, err)
			require.NotNil(t, c.IncidentClient)
			// The trailing slash matters: the generated client concatenates
			// RemoteHost with "<Service>.<Method>" without a separator.
			assert.Equal(t, tc.expected, c.IncidentClient.RemoteHost)
		})
	}
}

func TestIncidentClientRequest(t *testing.T) {
	var gotMethod, gotPath, gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotAuth = r.Method, r.URL.Path, r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Roles":[]}`))
	}))
	defer server.Close()

	c, err := CreateClients(ProviderConfig{
		URL:  types.StringValue(server.URL),
		Auth: types.StringValue("my-api-key"),
	})
	require.NoError(t, err)
	require.NotNil(t, c.IncidentClient)

	// Reaching a response at all also proves the client's Debug hook is
	// non-nil; the generated code calls it unconditionally on every request.
	resp, err := incident.NewRolesService(c.IncidentClient).GetRoles(context.Background(), incident.GetRolesRequest{})
	require.NoError(t, err)
	require.NotNil(t, resp)

	assert.Equal(t, http.MethodPost, gotMethod)
	assert.Equal(t, "/api/plugins/grafana-irm-app/resources/api/v1/RolesService.GetRoles", gotPath)
	assert.Equal(t, "Bearer my-api-key", gotAuth)
}

func TestAppPlatformClient_forwardsHeaders(t *testing.T) {
	req := require.New(t)

	var receivedHeaders http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedHeaders = r.Header.Clone()

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	c, err := CreateClients(ProviderConfig{
		URL:   types.StringValue(server.URL),
		Auth:  types.StringValue("my-api-key"),
		OrgID: types.Int64Value(42),
	})
	req.NoError(err)
	req.NotNil(c.GrafanaAppPlatformAPI)

	dashboardsCli, err := c.GrafanaAppPlatformAPI.ClientFor(v2.DashboardKind())
	req.NoError(err)

	_, err = dashboardsCli.Get(context.TODO(), resource.Identifier{Namespace: "default", Name: "identifier"})
	req.True(errors.IsNotFound(err))
	req.Equal("Bearer my-api-key", receivedHeaders.Get("Authorization"))
	req.Equal("true", receivedHeaders.Get("Grafana-Terraform-Provider"))
	req.Equal("42", receivedHeaders.Get("X-Grafana-Org-Id"))
}

// newFakeAuthProxy serves Grafana behind a fake auth proxy: a request without the
// session cookie is redirected to /login, which sets the cookie and redirects back.
// With loginPage, /login shows a login page instead. It counts the logins.
func newFakeAuthProxy(t *testing.T, loginPage bool) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var logins atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, noSession := r.Cookie("proxy_session")
		switch {
		case r.URL.Path == "/login":
			logins.Add(1)
			if loginPage {
				w.Header().Set("Content-Type", "text/html")
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "proxy_session", Value: "ok", Path: "/"})
			http.Redirect(w, r, r.URL.Query().Get("return"), http.StatusFound)
		case noSession != nil:
			http.Redirect(w, r, "/login?return="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
		case r.URL.Path == "/api/user", r.URL.Path == "/api/folders":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		default: // App Platform: not found
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &logins
}

func authProxySessionConfig(srv *httptest.Server, enabled bool) ProviderConfig {
	return ProviderConfig{
		URL:              types.StringValue(srv.URL),
		Auth:             types.StringValue("admin:secret"),
		AuthProxySession: types.BoolValue(enabled),
	}
}

func TestAuthProxySessionSharedByGrafanaClients(t *testing.T) {
	srv, logins := newFakeAuthProxy(t, false)

	c, err := CreateClients(authProxySessionConfig(srv, true))
	require.NoError(t, err)
	require.EqualValues(t, 1, logins.Load(), "the warm-up logs in")

	// Every Grafana client reuses the session instead of logging in again.
	_, err = c.GrafanaAPI.Folders.CreateFolder(&models.CreateFolderCommand{Title: "folder"})
	require.NoError(t, err)
	_, err = c.GrafanaAPI.WithOrgID(2).Folders.CreateFolder(&models.CreateFolderCommand{Title: "folder"})
	require.NoError(t, err)
	dashboards, err := c.GrafanaAppPlatformAPI.ClientFor(v2.DashboardKind())
	require.NoError(t, err)
	_, err = dashboards.Get(context.Background(), resource.Identifier{Namespace: "default", Name: "identifier"})
	require.True(t, errors.IsNotFound(err), "unexpected error: %v", err)

	assert.EqualValues(t, 1, logins.Load())
}

func TestAuthProxySessionFailedLogin(t *testing.T) {
	srv, _ := newFakeAuthProxy(t, true)

	_, err := CreateClients(authProxySessionConfig(srv, true))
	require.ErrorContains(t, err, "the auth proxy login did not complete")
}

func TestAuthProxySessionDisabled(t *testing.T) {
	srv, logins := newFakeAuthProxy(t, false)

	_, err := CreateClients(authProxySessionConfig(srv, false))
	require.NoError(t, err)
	assert.Zero(t, logins.Load())
}
