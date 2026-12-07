package generic

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/grafana/terraform-provider-grafana/v4/internal/common"
)

func TestUnitPluginSettingsReadSettings(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apis/my-app/v0alpha1/namespaces/stacks-1/app/instance":
			_, _ = w.Write([]byte(`{
				"metadata": {"annotations": {
					"grafana.app/managedBy": "plugin",
					"grafana.app/managerId": "stack-state-service",
					"settings.grafana.app/managed-keys": "[\"region\"]"
				}},
				"spec": {"enabled": true, "jsonData": {"region": "eu", "theme": "dark"}},
				"secure": {"apiKey": {"name": "inline-abc"}}
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	d := &pluginSettingsDataSource{client: &common.Client{GrafanaAPIURLParsed: u, GrafanaHTTPClient: srv.Client()}}

	item, found, err := d.readSettings(context.Background(), "stacks-1", "my-app")
	if err != nil || !found {
		t.Fatalf("readSettings: found=%v err=%v", found, err)
	}
	if got := item["unmanaged_json_data"].(types.String).ValueString(); got != `{"theme":"dark"}` {
		t.Errorf("unmanaged_json_data = %s", got)
	}
	if got := item["manager_id"].(types.String).ValueString(); got != "stack-state-service" {
		t.Errorf("manager_id = %s", got)
	}
	if got := item["secure_keys"].(types.List).Elements(); len(got) != 1 || got[0].(types.String).ValueString() != "apiKey" {
		t.Errorf("secure_keys = %v", got)
	}

	_, found, err = d.readSettings(context.Background(), "stacks-1", "missing-app")
	if err != nil || found {
		t.Fatalf("missing plugin: found=%v err=%v", found, err)
	}
}
