package grafana

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"
)

func TestUnitDataSource_ReadBasicAuthUsername(t *testing.T) {
	for name, tc := range map[string]struct {
		stateUsername string
		basicAuth     bool
		jsonData      string
		want          string
	}{
		"leftover username is ignored when basic auth is disabled": {
			jsonData: `{}`,
			want:     "",
		},
		"leftover username is read when digest auth uses it": {
			jsonData: `{"auth_method":"digestAuth"}`,
			want:     "stored",
		},
		"leftover username is read when basic auth is enabled": {
			basicAuth: true,
			jsonData:  `{}`,
			want:      "stored",
		},
		"changed username is read when basic auth is disabled": {
			stateUsername: "configured",
			jsonData:      `{}`,
			want:          "stored",
		},
	} {
		t.Run(name, func(t *testing.T) {
			client := newDashboardTestClient(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"uid":"ds","orgId":1,"name":"ds","type":"tempo","basicAuth":%t,"basicAuthUser":"stored","jsonData":%s}`, tc.basicAuth, tc.jsonData)
			})
			res := resourceDataSource().Schema
			d := schema.TestResourceDataRaw(t, res.Schema, map[string]any{"basic_auth_username": tc.stateUsername})
			d.SetId("1:ds")

			require.Empty(t, res.ReadContext(t.Context(), d, client))
			require.Equal(t, tc.want, d.Get("basic_auth_username"))
			require.Equal(t, tc.basicAuth, d.Get("basic_auth_enabled"))
		})
	}
}

func TestUnitDataSource_RemovedBasicAuthUsernamePlan(t *testing.T) {
	// Terraform plans again once unknown values are known and rejects a different result.
	for name, basicAuthEnabled := range map[string]cty.Value{
		"unknown":  cty.UnknownVal(cty.Bool),
		"enabled":  cty.True,
		"disabled": cty.False,
	} {
		t.Run(name, func(t *testing.T) {
			res := resourceDataSource().Schema
			state := &terraform.InstanceState{
				ID: "1:ds",
				Attributes: map[string]string{
					"id":                  "1:ds",
					"basic_auth_enabled":  "true",
					"basic_auth_username": "stored",
				},
			}
			block := res.CoreConfigSchema()
			config, err := block.CoerceValue(cty.ObjectVal(map[string]cty.Value{
				"name":               cty.StringVal("ds"),
				"type":               cty.StringVal("tempo"),
				"basic_auth_enabled": basicAuthEnabled,
			}))
			require.NoError(t, err)

			diff, err := res.SimpleDiff(t.Context(), state, terraform.NewResourceConfigShimmed(config, block), nil)
			require.NoError(t, err)

			username, ok := diff.GetAttribute("basic_auth_username")
			require.True(t, ok)
			require.Equal(t, "stored", username.Old)
			require.Empty(t, username.New)
		})
	}
}
