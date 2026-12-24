package cloudprovider

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/stretchr/testify/require"

	"github.com/grafana/terraform-provider-grafana/v5/internal/common/cloudproviderapi"
)

func TestUnitAWSReadMissingResource(t *testing.T) {
	const missing = `{"error":{"code":"not_found","message":"Resource not found"}}`
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		removed bool
	}{
		{"missing", 404, missing, true},
		{"invalid route", 404, "404 page not found", false},
		{"forbidden", 403, missing, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, tc.body, tc.status)
			}))
			defer server.Close()
			client, err := cloudproviderapi.NewClient("token", server.URL, server.Client(), nil)
			require.NoError(t, err)

			for key, r := range map[string]resource.Resource{
				"resource_id": &resourceAWSAccount{client: client},
				"name":        &resourceAWSCloudWatchScrapeJob{client: client},
			} {
				t.Run(key, func(t *testing.T) {
					ctx := t.Context()
					var schema resource.SchemaResponse
					r.Schema(ctx, resource.SchemaRequest{}, &schema)
					var req resource.ReadRequest
					req.State.Schema = schema.Schema
					req.State.RemoveResource(ctx)
					require.Empty(t, req.State.SetAttribute(ctx, path.Root("stack_id"), "1"))
					require.Empty(t, req.State.SetAttribute(ctx, path.Root(key), "test"))
					resp := resource.ReadResponse{State: req.State}
					r.Read(ctx, req, &resp)
					require.Equal(t, !tc.removed, resp.Diagnostics.HasError(), resp.Diagnostics)
					require.Equal(t, tc.removed, resp.State.Raw.IsNull())
				})
			}
		})
	}
}
