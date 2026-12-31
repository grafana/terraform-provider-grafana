package grafana

import (
	"testing"

	"github.com/grafana/grafana-openapi-client-go/models"
	"github.com/stretchr/testify/require"
)

func TestUnitPackNotifPolicy_PoliciesDeletedOutsideOfTerraform(t *testing.T) {
	resource := resourceNotificationPolicy().Schema
	tree := &models.Route{
		Receiver: "default",
		GroupBy:  []string{"..."},
		Routes: []*models.Route{
			{
				Receiver:       "on-call",
				ObjectMatchers: models.ObjectMatchers{{"severity", "=", "critical"}},
			},
		},
	}

	data := resource.Data(nil)
	data.SetId("1:policy")
	packNotifPolicy(tree, data)
	require.Len(t, data.Get("policy"), 1)

	// Refresh from the state above after the nested policy was deleted in Grafana.
	tree.Routes = nil
	data = resource.Data(data.State())
	packNotifPolicy(tree, data)
	require.Empty(t, data.Get("policy"))
	require.Equal(t, "0", data.State().Attributes["policy.#"])
}
