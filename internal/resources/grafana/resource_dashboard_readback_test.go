package grafana

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-openapi/strfmt"
	goapi "github.com/grafana/grafana-openapi-client-go/client"
	"github.com/grafana/terraform-provider-grafana/v4/internal/common"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/stretchr/testify/require"
)

// Exercise the generated client's real response decoding without network I/O in the virtual clock.
type dashboardTestHandler http.HandlerFunc

func (h dashboardTestHandler) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	h(w, r)
	return w.Result(), nil
}

func TestUnitDashboardReadAfterCreate(t *testing.T) {
	const uid = "server-assigned"
	for _, tc := range []struct {
		name, operation string
		post, get       int // final HTTP statuses; zero means no such request is expected
		denyFirst       int // GETs returning 403 before the final status
		cancelAfter     time.Duration
		wantWait        time.Duration
	}{
		{"immediate success", "create", 200, 200, 0, 0, 0},
		{"read access catches up", "create", 200, 200, 2, 0, 10 * time.Second},
		{"read stays forbidden", "create", 200, 403, 0, 0, 2 * time.Minute},
		{"caller cancels", "create", 200, 403, 0, time.Second, time.Second},
		{"create forbidden", "create", 403, 0, 0, 0, 0},
		{"read unauthorized", "create", 200, 401, 0, 0, 0},
		{"refresh forbidden", "read", 0, 403, 0, 0, 0},
		{"update read forbidden", "update", 200, 403, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				posts, gets := 0, 0
				h := dashboardTestHandler(func(w http.ResponseWriter, r *http.Request) {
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
				base := &url.URL{Scheme: "https", Host: "grafana.invalid"}
				client := &common.Client{GrafanaAPIURLParsed: base, GrafanaAPI: goapi.NewHTTPClientWithConfig(strfmt.Default, &goapi.TransportConfig{
					Host: base.Host, BasePath: "/api", Schemes: []string{base.Scheme}, Client: &http.Client{Transport: h},
				})}
				d := schema.TestResourceDataRaw(t, resourceDashboard().Schema.Schema, map[string]any{"config_json": `{"title":"test"}`})
				run := CreateDashboard
				if tc.operation != "create" {
					d.SetId(MakeOrgResourceID(1, uid))
					if tc.operation == "read" {
						run = ReadDashboard
					} else {
						run = UpdateDashboard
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
