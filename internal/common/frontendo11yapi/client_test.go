package frontendo11yapi_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grafana/terraform-provider-grafana/v5/internal/common/frontendo11yapi"
)

func Test_NewClient(t *testing.T) {
	defaultHeaders := map[string]string{}

	t.Run("successfully creates a new client", func(t *testing.T) {
		client, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", &http.Client{}, "some-user-agent", defaultHeaders)

		assert.NotNil(t, client)
		assert.NoError(t, err)
	})
}

func TestClient_CreateApp(t *testing.T) {
	defaultHeaders := map[string]string{"Grafana-Terraform-Provider": "True"}
	t.Run("successfully sends request and receives response", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, "True", r.Header.Get("Grafana-Terraform-Provider"))
			assert.Equal(t, "/api/v1/app", r.URL.Path)
			requestBody, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			assert.JSONEq(t, `
			{
				"name": "Test App",
    			"corsOrigins": [{
    			    "url": "*"
    			}],
				"settings": {
					"geolcation.enabled": "1"
				}
			}`, string(requestBody))

			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`
			{
				"id": 1,
				"name": "Test App",
    			"appKey": "foobar",
    			"corsOrigins": [{
    			    "id": 1,
    			    "url": "*"
    			}],
				"settings": {
					"geolcation.enabled": "1"
				},
				"allowedRate": 0
			}`))
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		acutalApp, err := c.CreateApp(context.Background(), svr.URL, 1, frontendo11yapi.App{
			Name: "Test App",
			CORSAllowedOrigins: []frontendo11yapi.AllowedOrigin{
				{
					URL: "*",
				},
			},
			Settings: map[string]string{
				"geolcation.enabled": "1",
			},
		})
		assert.NoError(t, err)

		assert.Equal(t, frontendo11yapi.App{
			ID:   1,
			Name: "Test App",
			Key:  "foobar",
			CORSAllowedOrigins: []frontendo11yapi.AllowedOrigin{
				{
					ID:  1,
					URL: "*",
				},
			},
			Settings: map[string]string{
				"geolcation.enabled": "1",
			},
			AllowedRate: 0,
		}, acutalApp)
	})

	t.Run("sets auth token, content type, user agent", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "Bearer 1:some token", r.Header.Get("Authorization"))
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
			assert.Equal(t, "some-user-agent", r.Header.Get("User-Agent"))
			_, _ = fmt.Fprintf(w, `{}`)
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		_, err = c.CreateApp(context.Background(), svr.URL, 1, frontendo11yapi.App{})
		require.NoError(t, err)
	})

	t.Run("returns error when API responds 500", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"some error"}`))
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		_, err = c.CreateApp(context.Background(), svr.URL, 1, frontendo11yapi.App{Name: "test app"})

		assert.Error(t, err)
		assert.Equal(t, `failed to create faro app "test app": status: 500`, err.Error())
	})

	t.Run("returns ErrUnauthorized when API responds 401", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"some error"}`))
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		_, err = c.CreateApp(context.Background(), svr.URL, 1, frontendo11yapi.App{Name: "test app"})

		assert.Error(t, err)
		assert.Equal(t, `failed to create faro app "test app": request not authorized for stack`, err.Error())
		assert.True(t, errors.Is(err, frontendo11yapi.ErrUnauthorized))
	})
}

func TestClient_GetApp(t *testing.T) {
	defaultHeaders := map[string]string{"Grafana-Terraform-Provider": "True"}
	t.Run("successfully sends request and receives response", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, "True", r.Header.Get("Grafana-Terraform-Provider"))
			assert.Equal(t, "/api/v1/app/1", r.URL.Path)

			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`
			{
				"id": 1,
				"name": "Test App",
    			"appKey": "foobar",
    			"corsOrigins": [{
    			    "id": 1,
    			    "url": "*"
    			}],
				"allowedRate": 0,
				"datasource": "pinot"
			}`))
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		acutalApp, err := c.GetApp(context.Background(), svr.URL, 1, 1)
		assert.NoError(t, err)

		assert.Equal(t, frontendo11yapi.App{
			ID:   1,
			Name: "Test App",
			Key:  "foobar",
			CORSAllowedOrigins: []frontendo11yapi.AllowedOrigin{
				{
					ID:  1,
					URL: "*",
				},
			},
			AllowedRate: 0,
			Datasource:  "pinot",
		}, acutalApp)
	})

	t.Run("sets auth token, content type, user agent", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "Bearer 1:some token", r.Header.Get("Authorization"))
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
			assert.Equal(t, "some-user-agent", r.Header.Get("User-Agent"))
			_, _ = fmt.Fprintf(w, `{}`)
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		_, err = c.GetApp(context.Background(), svr.URL, 1, 1)
		require.NoError(t, err)
	})

	t.Run("returns ErrUnauthorized when frontend o11y API responds 401", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(401)
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		_, err = c.GetApp(context.Background(), svr.URL, 1, 1)

		assert.Error(t, err)
		assert.Equal(t, `failed to get faro app: request not authorized for stack`, err.Error())
		assert.True(t, errors.Is(err, frontendo11yapi.ErrUnauthorized))
	})

	t.Run("returns error when frontend o11y API responds 500", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"some error"}`))
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		_, err = c.GetApp(context.Background(), svr.URL, 1, 1)

		assert.Error(t, err)
		assert.Equal(t, `failed to get faro app: status: 500`, err.Error())
	})
}

func TestClient_GetApps(t *testing.T) {
	defaultHeaders := map[string]string{"Grafana-Terraform-Provider": "True"}
	t.Run("successfully sends request and receives response", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, "True", r.Header.Get("Grafana-Terraform-Provider"))
			assert.Equal(t, "/api/v1/app", r.URL.Path)

			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`
			[
				{
					"id": 1,
					"name": "Test App",
    				"appKey": "foobar",
    				"corsOrigins": [{
    				    "id": 1,
    				    "url": "*"
    				}],
					"allowedRate": 0
				},
				{
					"id": 2,
					"name": "Test App 2",
    				"appKey": "foobar2",
    				"corsOrigins": [{
    				    "id": 1,
    				    "url": "*"
    				}],
					"allowedRate": 0
				}
			]`))
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		acutalApps, err := c.GetApps(context.Background(), svr.URL, 1)
		assert.NoError(t, err)

		assert.Equal(t, []frontendo11yapi.App{
			{
				ID:   1,
				Name: "Test App",
				Key:  "foobar",
				CORSAllowedOrigins: []frontendo11yapi.AllowedOrigin{
					{
						ID:  1,
						URL: "*",
					},
				},
				AllowedRate: 0,
			},
			{
				ID:   2,
				Name: "Test App 2",
				Key:  "foobar2",
				CORSAllowedOrigins: []frontendo11yapi.AllowedOrigin{
					{
						ID:  1,
						URL: "*",
					},
				},
				AllowedRate: 0,
			},
		}, acutalApps)
	})

	t.Run("sets auth token, content type, user agent", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "Bearer 1:some token", r.Header.Get("Authorization"))
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
			assert.Equal(t, "some-user-agent", r.Header.Get("User-Agent"))
			_, _ = fmt.Fprintf(w, `[]`)
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		_, err = c.GetApps(context.Background(), svr.URL, 1)
		require.NoError(t, err)
	})

	t.Run("returns ErrUnauthorized when frontend o11y API responds 401", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(401)
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		_, err = c.GetApps(context.Background(), svr.URL, 1)

		assert.Error(t, err)
		assert.Equal(t, `failed to get faro apps: request not authorized for stack`, err.Error())
		assert.True(t, errors.Is(err, frontendo11yapi.ErrUnauthorized))
	})

	t.Run("returns error when frontend o11y API responds 500", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"some error"}`))
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		_, err = c.GetApps(context.Background(), svr.URL, 1)

		assert.Error(t, err)
		assert.Equal(t, `failed to get faro apps: status: 500`, err.Error())
	})
}

func TestClient_UpdateApp(t *testing.T) {
	defaultHeaders := map[string]string{"Grafana-Terraform-Provider": "True"}
	t.Run("successfully sends request and receives response", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPut, r.Method)
			assert.Equal(t, "True", r.Header.Get("Grafana-Terraform-Provider"))
			assert.Equal(t, "/api/v1/app/1", r.URL.Path)
			requestBody, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			assert.JSONEq(t, `
			{
				"name": "New Name",
    			"corsOrigins": [{
					"url": "https://grafana.com"
    			}],
				"settings": {
					"geolcation.enabled": "0"
				}
			}`, string(requestBody))

			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`
			{
				"id": 1,
				"name": "New Name",
    			"appKey": "foobar",
    			"corsOrigins": [{
    			    "id": 2,
					"url": "https://grafana.com"
    			}],
				"settings": {
					"geolcation.enabled": "0"
				},
				"allowedRate": 0
			}`))
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		acutalApp, err := c.UpdateApp(context.Background(), svr.URL, 1, 1, frontendo11yapi.App{
			Name: "New Name",
			CORSAllowedOrigins: []frontendo11yapi.AllowedOrigin{
				{
					URL: "https://grafana.com",
				},
			},
			Settings: map[string]string{
				"geolcation.enabled": "0",
			},
		})
		assert.NoError(t, err)

		assert.Equal(t, frontendo11yapi.App{
			ID:   1,
			Name: "New Name",
			Key:  "foobar",
			CORSAllowedOrigins: []frontendo11yapi.AllowedOrigin{
				{
					ID:  2,
					URL: "https://grafana.com",
				},
			},
			AllowedRate: 0,
			Settings: map[string]string{
				"geolcation.enabled": "0",
			},
		}, acutalApp)
	})

	t.Run("sets auth token, content type, user agent", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "Bearer 1:some token", r.Header.Get("Authorization"))
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
			assert.Equal(t, "some-user-agent", r.Header.Get("User-Agent"))
			_, _ = fmt.Fprintf(w, `{}`)
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		_, err = c.UpdateApp(context.Background(), svr.URL, 1, 1, frontendo11yapi.App{})
		require.NoError(t, err)
	})

	t.Run("returns ErrorNotFound when frontend o11y API responds 404", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"some error"}`))
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		_, err = c.UpdateApp(context.Background(), svr.URL, 1, 1, frontendo11yapi.App{Name: "Test App"})

		assert.Error(t, err)
		assert.ErrorIs(t, err, frontendo11yapi.ErrNotFound)
		assert.Equal(t, `failed to update faro app "Test App": not found`, err.Error())
	})

	t.Run("returns Unauthorized when frontend o11y API responds 401", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"some error"}`))
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		_, err = c.UpdateApp(context.Background(), svr.URL, 1, 1, frontendo11yapi.App{Name: "Test App"})

		assert.Error(t, err)
		assert.Equal(t, `failed to update faro app "Test App": request not authorized for stack`, err.Error())
		assert.True(t, errors.Is(err, frontendo11yapi.ErrUnauthorized))
	})

	t.Run("returns error when frontend o11y API responds 500", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"some error"}`))
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		_, err = c.UpdateApp(context.Background(), svr.URL, 1, 1, frontendo11yapi.App{Name: "Test App"})

		assert.Error(t, err)
		assert.Equal(t, `failed to update faro app "Test App": status: 500`, err.Error())
	})
}

func TestClient_DeleteApp(t *testing.T) {
	defaultHeaders := map[string]string{"Grafana-Terraform-Provider": "True"}
	t.Run("successfully sends request and receives response", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodDelete, r.Method)
			assert.Equal(t, "/api/v1/app/1", r.URL.Path)

			assert.Equal(t, "True", r.Header.Get("Grafana-Terraform-Provider"))

			w.WriteHeader(http.StatusOK)
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		err = c.DeleteApp(context.Background(), svr.URL, 1, 1)

		assert.NoError(t, err)
	})

	t.Run("sets auth token, content type, user agent", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "Bearer 1:some token", r.Header.Get("Authorization"))
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
			assert.Equal(t, "some-user-agent", r.Header.Get("User-Agent"))
			_, _ = fmt.Fprintf(w, `{}`)
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		err = c.DeleteApp(context.Background(), svr.URL, 1, 1)
		require.NoError(t, err)
	})

	t.Run("returns ErrorNotFound when frontend o11y API responds 404", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(404)
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		err = c.DeleteApp(context.Background(), svr.URL, 1, 1)

		assert.Error(t, err)
		assert.ErrorIs(t, err, frontendo11yapi.ErrNotFound)
		assert.Equal(t, `failed to delete faro app id=1: not found`, err.Error())
	})

	t.Run("returns ErrUnauthorized when frontend o11y API responds 401", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(401)
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		err = c.DeleteApp(context.Background(), svr.URL, 1, 1)

		assert.Error(t, err)
		assert.Equal(t, `failed to delete faro app id=1: request not authorized for stack`, err.Error())
		assert.True(t, errors.Is(err, frontendo11yapi.ErrUnauthorized))
	})

	t.Run("returns error when frontend o11y API responds 500", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"some error"}`))
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		err = c.DeleteApp(context.Background(), svr.URL, 1, 1)

		assert.Error(t, err)
		assert.Equal(t, `failed to delete faro app id=1: status: 500`, err.Error())
	})
}

func TestClient_FaroEndpointURL(t *testing.T) {
	defaultHeaders := map[string]string{}

	t.Run("returns exception URL for 'au' region", func(t *testing.T) {
		c, err := frontendo11yapi.NewClient("", "grafana.net", "token", &http.Client{}, "ua", defaultHeaders)
		require.NoError(t, err)

		url := c.FaroEndpointURL("au", time.Now())
		assert.Equal(t, "https://faro-api-prod-au-southeast-0.grafana.net/faro", url)
	})

	t.Run("returns exception URL for 'eu' region", func(t *testing.T) {
		c, err := frontendo11yapi.NewClient("", "grafana.net", "token", &http.Client{}, "ua", defaultHeaders)
		require.NoError(t, err)

		url := c.FaroEndpointURL("eu", time.Now())
		assert.Equal(t, "https://faro-api-prod-eu-west-0.grafana.net/faro", url)
	})

	t.Run("returns exception URL for 'us' region", func(t *testing.T) {
		c, err := frontendo11yapi.NewClient("", "grafana.net", "token", &http.Client{}, "ua", defaultHeaders)
		require.NoError(t, err)

		url := c.FaroEndpointURL("us", time.Now())
		assert.Equal(t, "https://faro-api-prod-us-central-0.grafana.net/faro", url)
	})

	t.Run("returns exception URL for 'us-azure' region", func(t *testing.T) {
		c, err := frontendo11yapi.NewClient("", "grafana.net", "token", &http.Client{}, "ua", defaultHeaders)
		require.NoError(t, err)

		url := c.FaroEndpointURL("us-azure", time.Now())
		assert.Equal(t, "https://faro-api-prod-us-central-7.grafana.net/faro", url)
	})

	t.Run("returns exception URL for 'aws-ap-northeast-2-0' region", func(t *testing.T) {
		c, err := frontendo11yapi.NewClient("", "grafana.net", "token", &http.Client{}, "ua", defaultHeaders)
		require.NoError(t, err)

		url := c.FaroEndpointURL("aws-ap-northeast-2-0", time.Now())
		assert.Equal(t, "https://faro-api-prod-ap-northeast-1.aws-ap-northeast-2-0.grafana.net/faro", url)
	})

	t.Run("returns exception URL for 'aws-eu-west-3-0' region", func(t *testing.T) {
		c, err := frontendo11yapi.NewClient("", "grafana.net", "token", &http.Client{}, "ua", defaultHeaders)
		require.NoError(t, err)

		url := c.FaroEndpointURL("aws-eu-west-3-0", time.Now())
		assert.Equal(t, "https://faro-api-prod-eu-west-8.aws-eu-west-3-0.grafana.net/faro", url)
	})

	t.Run("returns exception URL for 'aws-eu-central-1-1' region", func(t *testing.T) {
		c, err := frontendo11yapi.NewClient("", "grafana.net", "token", &http.Client{}, "ua", defaultHeaders)
		require.NoError(t, err)

		url := c.FaroEndpointURL("aws-eu-central-1-1", time.Now())
		assert.Equal(t, "https://faro-api-prod-eu-west-7.aws-eu-central-1-1.grafana.net/faro", url)
	})

	t.Run("returns exception URL for 'aws-us-east-1-1' region", func(t *testing.T) {
		c, err := frontendo11yapi.NewClient("", "grafana.net", "token", &http.Client{}, "ua", defaultHeaders)
		require.NoError(t, err)

		url := c.FaroEndpointURL("aws-us-east-1-1", time.Now())
		assert.Equal(t, "https://faro-api-prod-us-east-4.aws-us-east-1-1.grafana.net/faro", url)
	})

	t.Run("returns exception URL for 'aws-us-east-1-2' region", func(t *testing.T) {
		c, err := frontendo11yapi.NewClient("", "grafana.net", "token", &http.Client{}, "ua", defaultHeaders)
		require.NoError(t, err)

		url := c.FaroEndpointURL("aws-us-east-1-2", time.Now())
		assert.Equal(t, "https://faro-api-prod-us-east-5.aws-us-east-1-2.grafana.net/faro", url)
	})

	t.Run("returns exception URL for 'aws-us-west-2-1' region", func(t *testing.T) {
		c, err := frontendo11yapi.NewClient("", "grafana.net", "token", &http.Client{}, "ua", defaultHeaders)
		require.NoError(t, err)

		url := c.FaroEndpointURL("aws-us-west-2-1", time.Now())
		assert.Equal(t, "https://faro-api-prod-us-west-1.aws-us-west-2-1.grafana.net/faro", url)
	})

	t.Run("returns exception URL for 'azure-malaysiawest-0' region", func(t *testing.T) {
		c, err := frontendo11yapi.NewClient("", "grafana.net", "token", &http.Client{}, "ua", defaultHeaders)
		require.NoError(t, err)

		url := c.FaroEndpointURL("azure-malaysiawest-0", time.Now())
		assert.Equal(t, "https://faro-api-prod-ap-southeast-3.azure-malaysiawest-0.grafana.net/faro", url)
	})

	t.Run("returns cutoff URL for 'prod-us-east-0' region when created after cutoff date", func(t *testing.T) {
		c, err := frontendo11yapi.NewClient("", "grafana.net", "token", &http.Client{}, "ua", defaultHeaders)
		require.NoError(t, err)

		// Created after cutoff date (2024-12-18)
		createdAt := time.Date(2024, 12, 19, 0, 0, 0, 0, time.UTC)
		url := c.FaroEndpointURL("prod-us-east-0", createdAt)
		assert.Equal(t, "https://faro-api-prod-us-east-2.grafana.net/faro", url)
	})

	t.Run("returns default URL for 'prod-us-east-0' region when created before cutoff date", func(t *testing.T) {
		c, err := frontendo11yapi.NewClient("", "grafana.net", "token", &http.Client{}, "ua", defaultHeaders)
		require.NoError(t, err)

		// Created before cutoff date (2024-12-18)
		createdAt := time.Date(2024, 12, 17, 0, 0, 0, 0, time.UTC)
		url := c.FaroEndpointURL("prod-us-east-0", createdAt)
		assert.Equal(t, "https://faro-api-prod-us-east-0.grafana.net/faro", url)
	})

	t.Run("returns cutoff URL for 'prod-eu-west-2' region when created after cutoff", func(t *testing.T) {
		c, err := frontendo11yapi.NewClient("", "grafana.net", "token", &http.Client{}, "ua", defaultHeaders)
		require.NoError(t, err)

		// First stack on the new cluster.
		url := c.FaroEndpointURL("prod-eu-west-2", time.Date(2026, 11, 5, 16, 29, 0, 0, time.UTC))
		assert.Equal(t, "https://faro-api-prod-eu-west-4.grafana.net/faro", url)
	})

	t.Run("returns default URL for 'prod-eu-west-2' region when created at or before cutoff", func(t *testing.T) {
		c, err := frontendo11yapi.NewClient("", "grafana.net", "token", &http.Client{}, "ua", defaultHeaders)
		require.NoError(t, err)

		// Last stack on the old cluster, created exactly at the cutoff.
		url := c.FaroEndpointURL("prod-eu-west-2", time.Date(2026, 11, 5, 16, 19, 59, 0, time.UTC))
		assert.Equal(t, "https://faro-api-prod-eu-west-2.grafana.net/faro", url)

		url = c.FaroEndpointURL("prod-eu-west-2", time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC))
		assert.Equal(t, "https://faro-api-prod-eu-west-2.grafana.net/faro", url)
	})

	t.Run("returns cutoff URL for 'prod-us-east-3' region when created after cutoff", func(t *testing.T) {
		c, err := frontendo11yapi.NewClient("", "grafana.net", "token", &http.Client{}, "ua", defaultHeaders)
		require.NoError(t, err)

		// First stack on the new cluster.
		url := c.FaroEndpointURL("prod-us-east-3", time.Date(2026, 11, 13, 19, 1, 52, 0, time.UTC))
		assert.Equal(t, "https://faro-api-prod-us-east-6.grafana.net/faro", url)
	})

	t.Run("returns default URL for 'prod-us-east-3' region when created at or before cutoff", func(t *testing.T) {
		c, err := frontendo11yapi.NewClient("", "grafana.net", "token", &http.Client{}, "ua", defaultHeaders)
		require.NoError(t, err)

		// Last stack on the old cluster, created exactly at the cutoff.
		url := c.FaroEndpointURL("prod-us-east-3", time.Date(2026, 11, 13, 18, 41, 21, 0, time.UTC))
		assert.Equal(t, "https://faro-api-prod-us-east-3.grafana.net/faro", url)

		url = c.FaroEndpointURL("prod-us-east-3", time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC))
		assert.Equal(t, "https://faro-api-prod-us-east-3.grafana.net/faro", url)
	})

	t.Run("returns default URL with grafana.net for non-exception regions", func(t *testing.T) {
		c, err := frontendo11yapi.NewClient("", "grafana.net", "token", &http.Client{}, "ua", defaultHeaders)
		require.NoError(t, err)

		url := c.FaroEndpointURL("prod-some-region", time.Now())
		assert.Equal(t, "https://faro-api-prod-some-region.grafana.net/faro", url)
	})

	t.Run("returns default URL with grafana-dev.net for dev stacks", func(t *testing.T) {
		c, err := frontendo11yapi.NewClient("", "grafana-dev.net", "token", &http.Client{}, "ua", defaultHeaders)
		require.NoError(t, err)

		url := c.FaroEndpointURL("prod-some-region", time.Now())
		assert.Equal(t, "https://faro-api-prod-some-region.grafana-dev.net/faro", url)
	})

	t.Run("returns default URL with grafana-ops.net for ops stacks", func(t *testing.T) {
		c, err := frontendo11yapi.NewClient("", "grafana-ops.net", "token", &http.Client{}, "ua", defaultHeaders)
		require.NoError(t, err)

		url := c.FaroEndpointURL("prod-some-region", time.Now())
		assert.Equal(t, "https://faro-api-prod-some-region.grafana-ops.net/faro", url)
	})

	t.Run("returns manually supplied URL when feo11yAPIURL is set", func(t *testing.T) {
		customURL := "https://custom-faro-api.example.com/faro"
		c, err := frontendo11yapi.NewClient(customURL, "grafana.net", "token", &http.Client{}, "ua", defaultHeaders)
		require.NoError(t, err)

		// Should return the custom URL regardless of region or cloudAPIHost
		url := c.FaroEndpointURL("us", time.Now())
		assert.Equal(t, customURL, url)

		// Should also override exception regions like 'au'
		url = c.FaroEndpointURL("au", time.Now())
		assert.Equal(t, customURL, url)

		// Should also override cutoff-based URLs
		url = c.FaroEndpointURL("prod-us-east-0", time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
		assert.Equal(t, customURL, url)
	})
}

func TestClient_UpdateAppDatasource(t *testing.T) {
	defaultHeaders := map[string]string{"Grafana-Terraform-Provider": "True"}
	t.Run("successfully sends request and receives response", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPut, r.Method)
			assert.Equal(t, "True", r.Header.Get("Grafana-Terraform-Provider"))
			assert.Equal(t, "Bearer 1:some token", r.Header.Get("Authorization"))
			assert.Equal(t, "1", r.Header.Get("X-Scope-OrgID"))
			assert.Equal(t, "/api/v1/app/2/datasource", r.URL.Path)
			requestBody, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			assert.JSONEq(t, `{"datasource": "pinot"}`, string(requestBody))

			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"datasource": "pinot"}`))
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		datasource, err := c.UpdateAppDatasource(context.Background(), svr.URL, 1, 2, "pinot")
		require.NoError(t, err)
		assert.Equal(t, "pinot", datasource)
	})

	t.Run("returns ErrDatasourceUpdatesDisabled when the API has datasource updates switched off", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"app datasource updates are disabled"}`))
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		_, err = c.UpdateAppDatasource(context.Background(), svr.URL, 1, 2, "pinot")

		assert.Error(t, err)
		assert.ErrorIs(t, err, frontendo11yapi.ErrDatasourceUpdatesDisabled)
	})

	t.Run("returns ErrNotFound when the API responds 404", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"app not found"}`))
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		_, err = c.UpdateAppDatasource(context.Background(), svr.URL, 1, 2, "pinot")

		assert.ErrorIs(t, err, frontendo11yapi.ErrNotFound)
	})

	t.Run("returns ErrUnauthorized when the API responds 401", func(t *testing.T) {
		svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer svr.Close()

		c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", defaultHeaders)
		require.NoError(t, err)
		_, err = c.UpdateAppDatasource(context.Background(), svr.URL, 1, 2, "pinot")

		assert.ErrorIs(t, err, frontendo11yapi.ErrUnauthorized)
	})
}

func TestClient_APIErrorMessage(t *testing.T) {
	svr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"datasource must be either loki or pinot"}`))
	}))
	defer svr.Close()

	c, err := frontendo11yapi.NewClient("", "grafana-dev.com", "some token", svr.Client(), "some-user-agent", map[string]string{})
	require.NoError(t, err)
	_, err = c.UpdateAppDatasource(context.Background(), svr.URL, 1, 2, "clickhouse")

	assert.Equal(t, `failed to update faro app datasource id=2: status: 400: datasource must be either loki or pinot`, err.Error())
	assert.NotErrorIs(t, err, frontendo11yapi.ErrDatasourceUpdatesDisabled)
}
