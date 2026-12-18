package grafana

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-openapi/runtime"
	"github.com/go-openapi/strfmt"
	goapi "github.com/grafana/grafana-openapi-client-go/client"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common"
	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"
)

func TestIsKubernetesStyleDashboard(t *testing.T) {
	t.Run("legacy dashboard", func(t *testing.T) {
		if isKubernetesStyleDashboard(map[string]any{"title": "legacy"}) {
			t.Fatal("expected legacy dashboard shape to be treated as non-kubernetes")
		}
	})

	t.Run("kubernetes style dashboard", func(t *testing.T) {
		if !isKubernetesStyleDashboard(map[string]any{
			"apiVersion": "dashboard.grafana.app/v2beta1",
			"kind":       "Dashboard",
			"metadata": map[string]any{
				"name": "test-dashboard",
			},
			"spec": map[string]any{
				"title": "test dashboard",
			},
		}) {
			t.Fatal("expected kubernetes dashboard shape to be detected")
		}
	})
}

func TestNormalizeDashboardConfigJSONForState(t *testing.T) {
	t.Run("preserves kubernetes dashboard shape when remote body matches local spec", func(t *testing.T) {
		configJSON := `{"apiVersion":"dashboard.grafana.app/v2beta1","kind":"Dashboard","metadata":{"name":"test-dashboard"},"spec":{"title":"test dashboard"}}`
		remoteDashJSON := map[string]any{
			"title":   "test dashboard",
			"id":      7,
			"uid":     "test-dashboard",
			"version": 3,
		}

		got, err := normalizeDashboardConfigJSONForState(configJSON, remoteDashJSON)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != NormalizeDashboardConfigJSON(configJSON) {
			t.Fatalf("expected kubernetes-shaped config to be preserved, got %s", got)
		}
	})

	t.Run("stores remote dashboard body under spec when kubernetes dashboard drifts", func(t *testing.T) {
		configJSON := `{"apiVersion":"dashboard.grafana.app/v2beta1","kind":"Dashboard","metadata":{"name":"test-dashboard"},"spec":{"title":"local dashboard"}}`
		remoteDashJSON := map[string]any{
			"title":   "remote dashboard",
			"id":      11,
			"uid":     "test-dashboard",
			"version": 5,
		}

		got, err := normalizeDashboardConfigJSONForState(configJSON, remoteDashJSON)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := `{"apiVersion":"dashboard.grafana.app/v2beta1","kind":"Dashboard","metadata":{"name":"test-dashboard"},"spec":{"title":"remote dashboard"}}`
		if got != want {
			t.Fatalf("expected remote dashboard body to be stored under spec, got %s", got)
		}
	})

	t.Run("drops generated uid for legacy dashboard config without uid", func(t *testing.T) {
		configJSON := `{"title":"legacy dashboard"}`
		remoteDashJSON := map[string]any{
			"title": "legacy dashboard",
			"uid":   "generated-uid",
		}

		got, err := normalizeDashboardConfigJSONForState(configJSON, remoteDashJSON)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != `{"title":"legacy dashboard"}` {
			t.Fatalf("expected generated uid to be removed, got %s", got)
		}
	})
}

func TestPreferredDashboardAPIVersion(t *testing.T) {
	t.Run("extracts version from kubernetes dashboard config", func(t *testing.T) {
		configJSON := `{"apiVersion":"dashboard.grafana.app/v2beta1","kind":"Dashboard","metadata":{"name":"test-dashboard"},"spec":{"title":"test dashboard"}}`

		got := preferredDashboardAPIVersion(configJSON)
		if got != "v2beta1" {
			t.Fatalf("expected v2beta1, got %q", got)
		}
	})

	t.Run("returns empty for legacy dashboard config", func(t *testing.T) {
		if got := preferredDashboardAPIVersion(`{"title":"legacy dashboard"}`); got != "" {
			t.Fatalf("expected empty version for legacy dashboard, got %q", got)
		}
	})

	t.Run("returns empty for sha256 config", func(t *testing.T) {
		if got := preferredDashboardAPIVersion("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); got != "" {
			t.Fatalf("expected empty version for sha256 state, got %q", got)
		}
	})
}

// Regression test for https://github.com/grafana/terraform-provider-grafana/issues/2967
func TestMakeDashboardUsesRawConfig(t *testing.T) {
	configuredJSON := `{"title":"test dashboard","uid":"test-dashboard","panels":[{"id":7,"type":"text"},{"id":42,"type":"text"}]}`
	stateJSON := NormalizeDashboardConfigJSON(configuredJSON)

	newResourceData := func(t *testing.T, stateConfigJSON string, rawConfigJSON cty.Value) *schema.ResourceData {
		t.Helper()
		rawConfig := cty.NullVal(cty.Object(map[string]cty.Type{"config_json": cty.String, "folder": cty.String}))
		if rawConfigJSON != cty.NilVal {
			rawConfig = cty.ObjectVal(map[string]cty.Value{
				"config_json": rawConfigJSON,
				"folder":      cty.StringVal("new-folder"),
			})
		}
		return resourceDashboard().Schema.Data(&terraform.InstanceState{
			ID: "1:test-dashboard",
			Attributes: map[string]string{
				"config_json": stateConfigJSON,
				"folder":      "new-folder",
			},
			RawConfig: rawConfig,
		})
	}

	panelIDs := func(t *testing.T, d *schema.ResourceData) []any {
		t.Helper()
		dashboard, err := makeDashboard(d)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if dashboard.FolderUID != "new-folder" {
			t.Fatalf("expected folder UID new-folder, got %q", dashboard.FolderUID)
		}
		panels := dashboard.Dashboard.(map[string]any)["panels"].([]any)
		ids := make([]any, 0, len(panels))
		for _, panel := range panels {
			ids = append(ids, panel.(map[string]any)["id"])
		}
		return ids
	}

	t.Run("sends configured panel ids when only another attribute changes", func(t *testing.T) {
		ids := panelIDs(t, newResourceData(t, stateJSON, cty.StringVal(configuredJSON)))
		if len(ids) != 2 || ids[0] != float64(7) || ids[1] != float64(42) {
			t.Fatalf("expected configured panel ids [7 42], got %v", ids)
		}
	})

	t.Run("sends configured panel ids when store_dashboard_sha256 is enabled", func(t *testing.T) {
		orig := StoreDashboardSHA256
		StoreDashboardSHA256 = true
		defer func() { StoreDashboardSHA256 = orig }()

		shaState := NormalizeDashboardConfigJSON(configuredJSON)
		ids := panelIDs(t, newResourceData(t, shaState, cty.StringVal(configuredJSON)))
		if len(ids) != 2 || ids[0] != float64(7) || ids[1] != float64(42) {
			t.Fatalf("expected configured panel ids [7 42], got %v", ids)
		}
	})

	t.Run("preserves state when raw config differs from state (ignore_changes)", func(t *testing.T) {
		editedStateJSON := NormalizeDashboardConfigJSON(`{"title":"edited in UI","uid":"test-dashboard","panels":[{"id":7,"type":"text"},{"id":42,"type":"text"}]}`)
		dashboard, err := makeDashboard(newResourceData(t, editedStateJSON, cty.StringVal(configuredJSON)))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		model := dashboard.Dashboard.(map[string]any)
		if got := model["title"]; got != "edited in UI" {
			t.Fatalf("expected state title %q to be preserved, got %v", "edited in UI", got)
		}
	})

	t.Run("falls back to state when raw config is null", func(t *testing.T) {
		ids := panelIDs(t, newResourceData(t, stateJSON, cty.NilVal))
		if len(ids) != 2 || ids[0] != nil || ids[1] != nil {
			t.Fatalf("expected normalized state without panel ids, got %v", ids)
		}
	})

	t.Run("falls back to state when config_json is unknown", func(t *testing.T) {
		ids := panelIDs(t, newResourceData(t, stateJSON, cty.UnknownVal(cty.String)))
		if len(ids) != 2 || ids[0] != nil || ids[1] != nil {
			t.Fatalf("expected normalized state without panel ids, got %v", ids)
		}
	})
}

func TestReadDashboardByUIDParamsWriteToRequest(t *testing.T) {
	req := &testClientRequest{
		queryParams: make(url.Values),
	}

	err := newReadDashboardByUIDParams(context.Background(), "test-dashboard", "v2beta1").WriteToRequest(req, strfmt.Default)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if req.pathParams["uid"] != "test-dashboard" {
		t.Fatalf("expected uid path param to be set, got %q", req.pathParams["uid"])
	}
	if got := req.queryParams.Get("apiVersion"); got != "v2beta1" {
		t.Fatalf("expected apiVersion query param to be set, got %q", got)
	}
	if req.timeout != 30*time.Second {
		t.Fatalf("expected default timeout to be set, got %s", req.timeout)
	}
}

func TestUnitDashboardReadAfterCreate(t *testing.T) {
	const uid = "server-assigned"
	for _, tc := range []struct {
		name, operation string
		post, get       int // final HTTP statuses; zero means no such request is expected
		denyFirst       int // GETs returning 403 before the final status
		firstReadDelay  time.Duration
		cancelAfter     time.Duration
		wantWait        time.Duration
	}{
		{"immediate success", "create", 200, 200, 0, 0, 0, 0},
		{"read access catches up", "create", 200, 200, 2, 0, 0, 10 * time.Second},
		{"read stays forbidden after a slow first GET", "create", 200, 403, 0, 3 * time.Second, 0, 2 * time.Minute},
		{"caller cancels", "create", 200, 403, 0, 0, time.Second, time.Second},
		{"create forbidden", "create", 403, 0, 0, 0, 0, 0},
		{"read unauthorized", "create", 200, 401, 0, 0, 0, 0},
		{"refresh forbidden", "read", 0, 403, 0, 0, 0, 0},
		{"update read forbidden", "update", 200, 403, 0, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				posts, gets := 0, 0
				client := newDashboardTestClient(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					switch r.Method + " " + r.URL.Path {
					case "POST /api/dashboards/db":
						posts++
						require.Equal(t, 1, posts, "must not repeat the dashboard POST")
						require.NotZero(t, tc.post)
						w.WriteHeader(tc.post)
						fmt.Fprintf(w, `{"uid":%q,"message":"write"}`, uid)
					case "GET /api/dashboards/uid/" + uid:
						gets++
						require.NotZero(t, tc.get)
						if gets == 1 {
							time.Sleep(tc.firstReadDelay)
						}
						status := tc.get
						if gets <= tc.denyFirst {
							status = http.StatusForbidden
						}
						w.WriteHeader(status)
						if status == http.StatusOK {
							fmt.Fprintf(w, `{"meta":{},"dashboard":{"id":42,"version":1,"uid":%q,"title":"test"}}`, uid)
						} else {
							fmt.Fprint(w, `{"message":"private-response-detail"}`)
						}
					default:
						t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
					}
				})
				res := resourceDashboard().Schema
				d := schema.TestResourceDataRaw(t, res.Schema, map[string]any{"config_json": `{"title":"test"}`})
				var run func(context.Context, *schema.ResourceData, any) diag.Diagnostics = res.CreateContext
				if tc.operation != "create" {
					d.SetId(MakeOrgResourceID(1, uid))
					if tc.operation == "read" {
						run = res.ReadContext
					} else {
						run = res.UpdateContext
					}
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.cancelAfter > 0 {
					time.AfterFunc(tc.cancelAfter, cancel)
				}
				start := time.Now()
				diags := run(ctx, d, client)
				require.Equal(t, tc.get != 200, diags.HasError(), "%v", diags)
				require.Equal(t, tc.wantWait, time.Since(start))
				require.Equal(t, tc.post != 0, posts == 1)
				require.Equal(t, tc.get != 0, gets > 0)
				if tc.get == 200 {
					require.Equal(t, tc.denyFirst+1, gets)
					require.Equal(t, uid, d.Get("uid"))
					require.Equal(t, 42, d.Get("dashboard_id"))
				}
				if tc.get == 403 && tc.operation == "create" {
					require.Contains(t, diags[0].Summary, "GET after dashboard creation returned HTTP 403")
					require.Contains(t, diags[0].Summary, uid)
					require.NotContains(t, diags[0].Summary, "private-response-detail")
				}
			})
		})
	}
}

func TestUnitDashboardReadAfterCreateDoesNotBlockOtherCreates(t *testing.T) {
	firstForbidden := make(chan struct{})
	var signalForbidden sync.Once
	client := newDashboardTestClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST /api/dashboards/db":
			var body struct {
				Dashboard struct{ UID string }
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode dashboard POST: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			fmt.Fprintf(w, `{"uid":%q}`, body.Dashboard.UID)
		case "GET /api/dashboards/uid/a":
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"message":"forbidden"}`)
			signalForbidden.Do(func() { close(firstForbidden) })
		case "GET /api/dashboards/uid/b":
			fmt.Fprint(w, `{"meta":{},"dashboard":{"id":42,"version":1,"uid":"b","title":"test"}}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	res := resourceDashboard().Schema
	a := schema.TestResourceDataRaw(t, res.Schema, map[string]any{"config_json": `{"title":"test","uid":"a"}`})
	b := schema.TestResourceDataRaw(t, res.Schema, map[string]any{"config_json": `{"title":"test","uid":"b"}`})

	// Use wall time for the failure bound: a goroutine waiting on a sync.Mutex
	// would prevent a synctest bubble's clock from advancing.
	deadline, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	ctx, cancel := context.WithCancel(t.Context())
	var creates sync.WaitGroup
	defer func() {
		cancel()
		creates.Wait()
	}()
	aDone := make(chan diag.Diagnostics, 1)
	creates.Go(func() { aDone <- res.CreateContext(ctx, a, client) })
	select {
	case <-firstForbidden:
	case diags := <-aDone:
		t.Fatalf("dashboard a finished before its first 403: %v", diags)
	case <-deadline.Done():
		t.Fatal("dashboard a did not reach its first 403")
	}

	bDone := make(chan diag.Diagnostics, 1)
	creates.Go(func() { bDone <- res.CreateContext(t.Context(), b, client) })
	select {
	case diags := <-bDone:
		require.False(t, diags.HasError(), "%v", diags)
		require.Equal(t, "b", b.Get("uid"))
	case <-deadline.Done():
		t.Fatal("dashboard b could not finish while dashboard a was retrying its GET")
	}

	cancel()
	diags := <-aDone
	require.True(t, diags.HasError(), "%v", diags)
	require.Contains(t, diags[0].Summary, "GET after dashboard creation returned HTTP 403: context canceled")
}

func newDashboardTestClient(h dashboardTestHandler) *common.Client {
	base := &url.URL{Scheme: "https", Host: "grafana.invalid"}
	return &common.Client{GrafanaAPIURLParsed: base, GrafanaAPI: goapi.NewHTTPClientWithConfig(strfmt.Default, &goapi.TransportConfig{
		Host: base.Host, BasePath: "/api", Schemes: []string{base.Scheme}, Client: &http.Client{Transport: h},
	})}
}

// Exercise the generated client's real response decoding without network I/O in the virtual clock.
type dashboardTestHandler http.HandlerFunc

func (h dashboardTestHandler) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	h(w, r)
	return w.Result(), nil
}

type testClientRequest struct {
	headers     http.Header
	queryParams url.Values
	pathParams  map[string]string
	timeout     time.Duration
}

func (r *testClientRequest) SetHeaderParam(name string, values ...string) error {
	if r.headers == nil {
		r.headers = make(http.Header)
	}
	r.headers.Set(name, values[0])
	return nil
}

func (r *testClientRequest) GetHeaderParams() http.Header {
	if r.headers == nil {
		r.headers = make(http.Header)
	}
	return r.headers
}

func (r *testClientRequest) SetQueryParam(name string, values ...string) error {
	if r.queryParams == nil {
		r.queryParams = make(url.Values)
	}
	r.queryParams.Set(name, values[0])
	return nil
}

func (r *testClientRequest) SetFormParam(string, ...string) error { return nil }

func (r *testClientRequest) SetPathParam(name, value string) error {
	if r.pathParams == nil {
		r.pathParams = make(map[string]string)
	}
	r.pathParams[name] = value
	return nil
}

func (r *testClientRequest) GetQueryParams() url.Values { return r.queryParams }

func (r *testClientRequest) SetFileParam(string, ...runtime.NamedReadCloser) error { return nil }

func (r *testClientRequest) SetBodyParam(interface{}) error { return nil }

func (r *testClientRequest) SetTimeout(timeout time.Duration) error {
	r.timeout = timeout
	return nil
}

func (r *testClientRequest) GetMethod() string { return "" }

func (r *testClientRequest) GetPath() string { return "" }

func (r *testClientRequest) GetBody() []byte { return nil }

func (r *testClientRequest) GetBodyParam() interface{} { return nil }

func (r *testClientRequest) GetFileParam() map[string][]runtime.NamedReadCloser { return nil }
