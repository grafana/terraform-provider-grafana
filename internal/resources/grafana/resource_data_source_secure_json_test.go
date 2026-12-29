package grafana

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/grafana/grafana-openapi-client-go/models"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"
)

func dataSourceSecretResources() map[string]*schema.Resource {
	return map[string]*schema.Resource{
		"grafana_data_source":        resourceDataSource().Schema,
		"grafana_data_source_config": resourceDataSourceConfig().Schema,
	}
}

// dataSourceSecretsClient records the secrets of the last write and answers it with the given status.
func dataSourceSecretsClient(t *testing.T, writeStatus int, sent *map[string]string) *common.Client {
	return newDashboardTestClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodGet {
			var body models.UpdateDataSourceCommand
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			*sent = body.SecureJSONData
			w.WriteHeader(writeStatus)
		}
		ds := `"uid":"ds","orgId":1,"name":"ds","type":"prometheus","jsonData":{}`
		fmt.Fprintf(w, `{%s,"datasource":{%s}}`, ds, ds)
	})
}

func applyDataSourceSecrets(t *testing.T, res *schema.Resource, client *common.Client, state *terraform.InstanceState, config map[string]any) (*terraform.InstanceState, bool) {
	t.Helper()
	raw := map[string]any{"uid": "ds"}
	if _, ok := res.Schema["name"]; ok {
		raw["name"], raw["type"] = "ds", "prometheus"
	}
	for key, value := range config {
		raw[key] = value
	}
	diff, err := res.Diff(t.Context(), state, terraform.NewResourceConfigRaw(raw), client)
	require.NoError(t, err)
	newState, diags := res.Apply(t.Context(), state, diff, client)
	return newState, diags.HasError()
}

func dataSourceSecretsState(attributes map[string]string) *terraform.InstanceState {
	state := &terraform.InstanceState{
		ID:         "1:ds",
		Attributes: map[string]string{"id": "1:ds", "org_id": "1", "uid": "ds", "name": "ds", "type": "prometheus"},
	}
	for key, value := range attributes {
		state.Attributes[key] = value
	}
	return state
}

func TestUnitDataSource_ClearRemovedSecrets(t *testing.T) {
	for resourceName, res := range dataSourceSecretResources() {
		for name, tc := range map[string]struct {
			state  map[string]string
			config map[string]any
			want   map[string]string
		}{
			"removed key": {
				state:  map[string]string{"secure_json_data_encoded": `{"basicAuthPassword":"old","tlsCACert":"ca"}`},
				config: map[string]any{"secure_json_data_encoded": `{"tlsCACert":"ca"}`},
				want:   map[string]string{"basicAuthPassword": "", "tlsCACert": "ca"},
			},
			"removed attribute": {
				state: map[string]string{"secure_json_data_encoded": `{"basicAuthPassword":"old"}`},
				want:  map[string]string{"basicAuthPassword": ""},
			},
			"changed and added keys": {
				state:  map[string]string{"secure_json_data_encoded": `{"basicAuthPassword":"old"}`},
				config: map[string]any{"secure_json_data_encoded": `{"basicAuthPassword":"new","tlsCACert":"ca"}`},
				want:   map[string]string{"basicAuthPassword": "new", "tlsCACert": "ca"},
			},
			"removed key with an invalid value in state": {
				state:  map[string]string{"secure_json_data_encoded": `{"basicAuthPassword":"old","number":1}`},
				config: map[string]any{"secure_json_data_encoded": `{"tlsCACert":"ca"}`},
				want:   map[string]string{"basicAuthPassword": "", "number": "", "tlsCACert": "ca"},
			},
			"removed headers": {
				state:  map[string]string{"http_headers.%": "3", "http_headers.A": "1", "http_headers.B": "2", "http_headers.C": "3"},
				config: map[string]any{"http_headers": map[string]any{"B": "2"}},
				want:   map[string]string{"httpHeaderValue1": "2", "httpHeaderValue2": "", "httpHeaderValue3": ""},
			},
			"removed header with null secure data in state": {
				state: map[string]string{"secure_json_data_encoded": "null", "http_headers.%": "1", "http_headers.A": "1"},
				want:  map[string]string{"httpHeaderValue1": ""},
			},
		} {
			t.Run(resourceName+"/"+name, func(t *testing.T) {
				var sent map[string]string
				client := dataSourceSecretsClient(t, http.StatusOK, &sent)

				_, failed := applyDataSourceSecrets(t, res, client, dataSourceSecretsState(tc.state), tc.config)

				require.False(t, failed)
				require.Equal(t, tc.want, sent)
			})
		}

		t.Run(resourceName+"/create sends only configured keys", func(t *testing.T) {
			var sent map[string]string
			client := dataSourceSecretsClient(t, http.StatusOK, &sent)

			_, failed := applyDataSourceSecrets(t, res, client, nil, map[string]any{"secure_json_data_encoded": `{"tlsCACert":"ca"}`})

			require.False(t, failed)
			require.Equal(t, map[string]string{"tlsCACert": "ca"}, sent)
		})
	}
}

func TestUnitDataSource_FailedUpdateKeepsRemovedSecretsInState(t *testing.T) {
	oldSecrets := `{"basicAuthPassword":"old","tlsCACert":"ca"}`
	for resourceName, res := range dataSourceSecretResources() {
		for name, newSecrets := range map[string]string{
			"rejected by Grafana": `{"tlsCACert":"ca"}`,
			"invalid value":       `{"tlsCACert":1}`,
		} {
			t.Run(resourceName+"/"+name, func(t *testing.T) {
				var sent map[string]string
				client := dataSourceSecretsClient(t, http.StatusInternalServerError, &sent)
				state := dataSourceSecretsState(map[string]string{"secure_json_data_encoded": oldSecrets})

				newState, failed := applyDataSourceSecrets(t, res, client, state, map[string]any{"secure_json_data_encoded": newSecrets})

				require.True(t, failed)
				require.Equal(t, oldSecrets, newState.Attributes["secure_json_data_encoded"])
			})
		}
	}
}
