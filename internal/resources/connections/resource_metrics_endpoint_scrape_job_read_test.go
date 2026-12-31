package connections

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/stretchr/testify/require"

	"github.com/grafana/terraform-provider-grafana/v5/internal/common/connectionsapi"
)

func TestUnitMetricsEndpointScrapeJobRead(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusUnauthorized} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
			}))
			defer server.Close()
			client, err := connectionsapi.NewClient("token", server.URL, server.Client(), "test", nil)
			require.NoError(t, err)
			r := &resourceMetricsEndpointScrapeJob{client: client}
			ctx := t.Context()
			var schema resource.SchemaResponse
			r.Schema(ctx, resource.SchemaRequest{}, &schema)
			var req resource.ReadRequest
			req.State.Schema = schema.Schema
			req.State.RemoveResource(ctx)
			require.Empty(t, req.State.SetAttribute(ctx, path.Root("stack_id"), "1"))
			require.Empty(t, req.State.SetAttribute(ctx, path.Root("name"), "test"))
			resp := resource.ReadResponse{State: req.State}
			r.Read(ctx, req, &resp)
			require.Equal(t, status != http.StatusNotFound, resp.Diagnostics.HasError(), resp.Diagnostics)
			require.Equal(t, status == http.StatusNotFound, resp.State.Raw.IsNull())
		})
	}
}
