package grafana_test

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/grafana/grafana-openapi-client-go/models"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common"
	"github.com/grafana/terraform-provider-grafana/v5/internal/testutils"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
)

func TestAccDatasourceDashboard_basic(t *testing.T) {
	testutils.CheckOSSTestsEnabled(t)

	var dashboard models.DashboardFullWithMeta
	checks := []resource.TestCheckFunc{
		dashboardCheckExists.exists("grafana_dashboard.test", &dashboard),
		resource.TestCheckResourceAttr(
			"data.grafana_dashboard.from_uid", "title", "Production Overview",
		),
		resource.TestMatchResourceAttr(
			"data.grafana_dashboard.from_uid", "dashboard_id", common.IDRegexp,
		),
		resource.TestCheckResourceAttr(
			"data.grafana_dashboard.from_uid", "uid", "test-ds-dashboard-uid",
		),
		resource.TestCheckResourceAttr(
			"data.grafana_dashboard.from_uid", "url", strings.TrimRight(os.Getenv("GRAFANA_URL"), "/")+"/d/test-ds-dashboard-uid/production-overview",
		),
		resource.TestCheckResourceAttr(
			"data.grafana_dashboard.from_uid", "is_starred", "false",
		),
	}

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		CheckDestroy:             dashboardCheckExists.destroyed(&dashboard, nil),
		Steps: []resource.TestStep{
			{
				Config: testutils.TestAccExample(t, "data-sources/grafana_dashboard/data-source.tf"),
				Check:  resource.ComposeTestCheckFunc(checks...),
			},
			{
				// is_starred comes from the search API, not the dashboard API. Star the
				// dashboard so the attribute is exercised in both states.
				PreConfig: func() { starDashboard(t, "test-ds-dashboard-uid") },
				Config:    testutils.TestAccExample(t, "data-sources/grafana_dashboard/data-source.tf"),
				Check: resource.TestCheckResourceAttr(
					"data.grafana_dashboard.from_uid", "is_starred", "true",
				),
			},
		},
	})
}

func TestAccDatasourceDashboard_apiVersion(t *testing.T) {
	testutils.CheckOSSTestsEnabled(t, ">=13.0.0")

	var source, dashboardCopy models.DashboardFullWithMeta
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			dashboardCheckExists.destroyed(&source, nil),
			dashboardCheckExists.destroyed(&dashboardCopy, nil),
		),
		Steps: []resource.TestStep{
			{
				Config: testutils.TestAccExample(t, "data-sources/grafana_dashboard/_acc_api_version.tf"),
				Check: resource.ComposeAggregateTestCheckFunc(
					dashboardCheckExists.exists("grafana_dashboard.source", &source),
					dashboardCheckExists.exists("grafana_dashboard.copy", &dashboardCopy),

					// Without api_version, the data source keeps returning the classic model.
					checkConfigJSON("data.grafana_dashboard.classic", func(config map[string]any) error {
						if _, ok := config["panels"]; !ok || config["apiVersion"] != nil {
							return fmt.Errorf("expected the classic model, got %v", config)
						}
						return nil
					}),

					resource.TestCheckResourceAttr("data.grafana_dashboard.v2", "uid", "test-ds-dashboard-v2"),
					resource.TestCheckResourceAttr("data.grafana_dashboard.v2", "title", "Tabs"),
					checkConfigJSON("data.grafana_dashboard.v2", checkV2Tabs("test-ds-dashboard-v2", "Tabs")),

					// The state of the copy is what Grafana returned for it.
					checkConfigJSON("grafana_dashboard.copy", checkV2Tabs("test-ds-dashboard-v2-copy", "Copy of Tabs")),
				),
			},
		},
	})
}

func TestAccDatasourceDashboard_apiVersionNotServed(t *testing.T) {
	testutils.CheckOSSTestsEnabled(t, "<12.0.0")

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "grafana_dashboard" "test" {
  config_json = jsonencode({
    uid   = "test-ds-dashboard-not-served"
    title = "Not served"
  })
}

data "grafana_dashboard" "test" {
  uid         = grafana_dashboard.test.uid
  api_version = "v2"
}`,
				ExpectError: regexp.MustCompile(`requested dashboard "test-ds-dashboard-not-served" in API version "v2"`),
			},
		},
	})
}

func checkConfigJSON(resourceName string, check func(config map[string]any) error) resource.TestCheckFunc {
	return resource.TestCheckResourceAttrWith(resourceName, "config_json", func(value string) error {
		var config map[string]any
		if err := json.Unmarshal([]byte(value), &config); err != nil {
			return fmt.Errorf("config_json is not valid JSON: %w", err)
		}
		return check(config)
	})
}

func checkV2Tabs(uid, title string) func(config map[string]any) error {
	return func(config map[string]any) error {
		if got := config["apiVersion"]; got != "dashboard.grafana.app/v2" {
			return fmt.Errorf("unexpected apiVersion %v", got)
		}
		if got := config["metadata"].(map[string]any)["name"]; got != uid {
			return fmt.Errorf("unexpected metadata.name %v", got)
		}
		spec := config["spec"].(map[string]any)
		if got := spec["title"]; got != title {
			return fmt.Errorf("unexpected spec.title %v", got)
		}
		for _, k := range []string{"id", "uid", "version"} {
			if _, ok := spec[k]; ok {
				return fmt.Errorf("spec contains %q, which is not part of the v2 schema", k)
			}
		}
		if got := spec["layout"].(map[string]any)["kind"]; got != "TabsLayout" {
			return fmt.Errorf("unexpected spec.layout.kind %v", got)
		}
		panel, err := json.Marshal(spec["elements"])
		if err != nil {
			return err
		}
		if !strings.Contains(string(panel), `"scenarioId":"random_walk"`) {
			return fmt.Errorf("the panel lost its query: %s", panel)
		}
		return nil
	}
}

func starDashboard(t *testing.T, uid string) {
	t.Helper()

	client := testutils.Provider.Meta().(*common.Client).GrafanaAPI
	if _, err := client.SignedInUser.StarDashboardByUID(uid); err != nil {
		t.Fatalf("failed to star dashboard %q: %s", uid, err)
	}
}
