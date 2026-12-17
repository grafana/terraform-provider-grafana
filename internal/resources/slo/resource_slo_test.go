package slo_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/grafana/grafana-openapi-client-go/models"
	slo2 "github.com/grafana/terraform-provider-grafana/v5/internal/resources/slo"
	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"

	"github.com/grafana/slo-openapi-client/go/slo"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common"
	"github.com/grafana/terraform-provider-grafana/v5/internal/testutils"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"
)

func TestAccResourceSlo(t *testing.T) {
	testutils.CheckCloudInstanceTestsEnabled(t)

	randomName := acctest.RandomWithPrefix("SLO Terraform Testing")

	var slo slo.SloV00Slo
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		// Implicitly tests destroy
		CheckDestroy: testAccSloCheckDestroy(&slo),
		Steps: []resource.TestStep{
			{
				// Tests Create
				Config: testutils.TestAccExampleWithReplace(t, "resources/grafana_slo/resource.tf", map[string]string{
					"Terraform Testing": randomName,
				}),
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.test", &slo),
					resource.TestCheckResourceAttrSet("grafana_slo.test", "id"),
					resource.TestCheckResourceAttr("grafana_slo.test", "name", randomName),
					resource.TestCheckResourceAttr("grafana_slo.test", "description", "Terraform Description"),
					resource.TestCheckResourceAttr("grafana_slo.test", "query.0.type", "freeform"),
					resource.TestCheckResourceAttr("grafana_slo.test", "query.0.freeform.0.query", "sum(rate(apiserver_request_total{code!=\"500\"}[$__rate_interval])) / sum(rate(apiserver_request_total[$__rate_interval]))"),
					resource.TestCheckResourceAttr("grafana_slo.test", "objectives.0.value", "0.995"),
					resource.TestCheckResourceAttr("grafana_slo.test", "objectives.0.window", "30d"),
					resource.TestCheckNoResourceAttr("grafana_slo.test", "folder_uid"),
					resource.TestCheckResourceAttr("grafana_slo.test", "alerting.0.fastburn.0.enrichment.0.type", "assistantInvestigation"),
					resource.TestCheckResourceAttr("grafana_slo.test", "alerting.0.slowburn.0.enrichment.0.type", "assistantInvestigation"),
					resource.TestCheckResourceAttr("grafana_slo.test", "alerting.0.fastburn.0.notification_settings.0.contact_point", randomName+" - On-call"),
					resource.TestCheckResourceAttr("grafana_slo.test", "alerting.0.slowburn.0.notification_settings.#", "0"),
					testutils.CheckLister("grafana_slo.test"),
				),
			},
			{
				// Tests Update
				Config: testutils.TestAccExampleWithReplace(t, "resources/grafana_slo/resource_update.tf", map[string]string{
					"Terraform Testing": randomName,
				}),
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.test", &slo),
					resource.TestCheckResourceAttrSet("grafana_slo.test", "id"),
					resource.TestCheckResourceAttr("grafana_slo.test", "name", "Updated - "+randomName),
					resource.TestCheckResourceAttr("grafana_slo.test", "description", "Updated - Terraform Description"),
					resource.TestCheckResourceAttr("grafana_slo.test", "query.0.type", "freeform"),
					resource.TestCheckResourceAttr("grafana_slo.test", "query.0.freeform.0.query", "sum(rate(apiserver_request_total{code!=\"500\"}[$__rate_interval])) / sum(rate(apiserver_request_total[$__rate_interval]))"),
					resource.TestCheckResourceAttr("grafana_slo.test", "objectives.0.value", "0.9995"),
					resource.TestCheckResourceAttr("grafana_slo.test", "objectives.0.window", "7d"),
					resource.TestCheckResourceAttrSet("grafana_slo.test", "folder_uid"),
				),
			},
			{
				// Tests that No Alerting Rules are Generated when No Alerting Field is defined on the Terraform State File
				Config: noAlert(randomName + " - No Alerting Check"),
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.no_alert", &slo),
					testAlertingExists(false, "grafana_slo.no_alert", &slo),
					resource.TestCheckResourceAttrSet("grafana_slo.no_alert", "id"),
					resource.TestCheckResourceAttr("grafana_slo.no_alert", "name", randomName+" - No Alerting Check"),
				),
			},
			{
				// Tests that Alerting Rules are Generated when an Empty Alerting Field is defined on the Terraform State File
				Config: emptyAlert(randomName + " - Empty Alerting Check"),
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.empty_alert", &slo),
					testAlertingExists(true, "grafana_slo.empty_alert", &slo),
					resource.TestCheckResourceAttrSet("grafana_slo.empty_alert", "id"),
					resource.TestCheckResourceAttr("grafana_slo.empty_alert", "name", randomName+" - Empty Alerting Check"),
				),
			},
			{
				// Tests that empty fastburn {} / slowburn {} blocks round-trip cleanly.
				// Regression coverage for the "block count changed from 1 to 0" error
				// that occurred when the unpack stripped API-returned empty metadata
				// shells out of state while the user's HCL still declared the blocks.
				Config: emptyBurnAlert(randomName + " - Empty Burn Alerting Check"),
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.empty_burn_alert", &slo),
					testAlertingExists(true, "grafana_slo.empty_burn_alert", &slo),
					resource.TestCheckResourceAttrSet("grafana_slo.empty_burn_alert", "id"),
					resource.TestCheckResourceAttr("grafana_slo.empty_burn_alert", "alerting.0.fastburn.#", "1"),
					resource.TestCheckResourceAttr("grafana_slo.empty_burn_alert", "alerting.0.slowburn.#", "1"),
				),
			},
			{
				// Same config, plan-only — asserts no drift on the next plan.
				Config:   emptyBurnAlert(randomName + " - Empty Burn Alerting Check"),
				PlanOnly: true,
			},
			{
				// Tests Create
				Config: testutils.TestAccExampleWithReplace(t, "resources/grafana_slo/resource_ratio.tf", map[string]string{
					"Terraform Testing": randomName,
				}),
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.ratio", &slo),
					resource.TestCheckResourceAttrSet("grafana_slo.ratio", "id"),
					resource.TestCheckResourceAttr("grafana_slo.ratio", "name", randomName+" - Ratio Query"),
					resource.TestCheckResourceAttr("grafana_slo.ratio", "description", "Terraform Description - Ratio Query"),
					resource.TestCheckResourceAttr("grafana_slo.ratio", "query.0.type", "ratio"),
					resource.TestCheckResourceAttr("grafana_slo.ratio", "query.0.ratio.0.success_metric", "kubelet_http_requests_total{status!~\"5..\"}"),
					resource.TestCheckResourceAttr("grafana_slo.ratio", "query.0.ratio.0.total_metric", "kubelet_http_requests_total"),
					resource.TestCheckResourceAttr("grafana_slo.ratio", "query.0.ratio.0.group_by_labels.0", "job"),
					resource.TestCheckResourceAttr("grafana_slo.ratio", "query.0.ratio.0.group_by_labels.1", "instance"),
					resource.TestCheckResourceAttr("grafana_slo.ratio", "alerting.0.fastburn.0.notification_settings.0.contact_point", randomName+" - Ratio Query On-call"),
					resource.TestCheckResourceAttr("grafana_slo.ratio", "alerting.0.slowburn.0.notification_settings.0.contact_point", randomName+" - Ratio Query On-call"),
				),
			},
			{
				// Import test (this tests that all fields are read correctly)
				ResourceName:      "grafana_slo.ratio",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// Tests Advanced Options
				Config: testutils.TestAccExample(t, "resources/grafana_slo/resource_ratio_advanced_options.tf"),
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.ratio_options", &slo),
					testAlertingExists(true, "grafana_slo.ratio_options", &slo),
					testAdvancedOptionsExists(true, "grafana_slo.ratio_options", &slo),
					resource.TestCheckResourceAttr("grafana_slo.ratio_options", "alerting.0.advanced_options.0.min_failures", "10"),
				),
			},
			{
				// Import test (this tests that all fields are read correctly)
				ResourceName:      "grafana_slo.ratio_options",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// Tests Enrichments
				Config: testutils.TestAccExample(t, "resources/grafana_slo/resource_ratio_enrichments.tf"),
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.ratio_enrichments", &slo),
					testAlertingExists(true, "grafana_slo.ratio_enrichments", &slo),
					resource.TestCheckResourceAttr("grafana_slo.ratio_enrichments", "alerting.0.fastburn.0.enrichment.0.type", "assistantInvestigation"),
					resource.TestCheckResourceAttr("grafana_slo.ratio_enrichments", "alerting.0.slowburn.0.enrichment.0.type", "assistantInvestigation"),
				),
			},
			{
				// Import test (this tests that all fields are read correctly)
				ResourceName:      "grafana_slo.ratio_enrichments",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// Tests the Search Expression
				Config: testutils.TestAccExample(t, "resources/grafana_slo/resource_search_expression.tf"),
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.search_expression", &slo),
					resource.TestCheckResourceAttr("grafana_slo.search_expression", "search_expression", "shipping connected services"),
				),
			},
			{
				// Import test (this tests that all fields are read correctly)
				ResourceName:      "grafana_slo.search_expression",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// Tests SLO creation with a source datasource distinct from the destination
				// Example provisions its own grafana_data_source because the API rejects a
				// source_datasource_uid that does not resolve to a valid datasource
				Config: testutils.TestAccExampleWithReplace(t, "resources/grafana_slo/resource_source_datasource.tf", map[string]string{
					"SLO Source Prometheus": randomName + " - Source",
				}),
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.source_datasource", &slo),
					resource.TestCheckResourceAttr("grafana_slo.source_datasource", "query.0.type", "freeform"),
					resource.TestCheckResourceAttrPair(
						"grafana_slo.source_datasource", "query.0.freeform.0.source_datasource_uid",
						"grafana_data_source.source_prometheus", "uid",
					),
				),
			},
			{
				// Tests plan-only: refresh GETs the SLO from API; plan against the same HCL produces no diffs
				Config: testutils.TestAccExampleWithReplace(t, "resources/grafana_slo/resource_source_datasource.tf", map[string]string{
					"SLO Source Prometheus": randomName + " - Source",
				}),
				PlanOnly: true,
			},
			{
				// Import test (this tests that all fields are read correctly)
				ResourceName:      "grafana_slo.source_datasource",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// source_datasource_uid == destination_datasource.uid.
				// API stores the redundant source_datasource_uid, so state must keep it.
				Config: sourceMatchesDestinationDatasource(randomName + " - Source Matches Destination"),
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.source_matches_destination", &slo),
					resource.TestCheckResourceAttr("grafana_slo.source_matches_destination", "query.0.freeform.0.source_datasource_uid", "grafanacloud-prom"),
					resource.TestCheckResourceAttr("grafana_slo.source_matches_destination", "destination_datasource.0.uid", "grafanacloud-prom"),
				),
			},
			{
				// Tests plan-only: refresh GETs the SLO from API; plan against the same HCL produces no diffs
				Config:   sourceMatchesDestinationDatasource(randomName + " - Source Matches Destination"),
				PlanOnly: true,
			},
			{
				// Import test (this tests that all fields are read correctly)
				ResourceName:      "grafana_slo.source_matches_destination",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// Omitting source_datasource_uid from HCL must leave it absent from state
				Config: noSourceDatasource(randomName + " - No Source Datasource"),
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.no_source_datasource", &slo),
					resource.TestCheckNoResourceAttr("grafana_slo.no_source_datasource", "query.0.freeform.0.source_datasource_uid"),
				),
			},
			{
				// Tests UPDATE: same SLO used across the next two steps so the only diff is source_datasource_uid.
				// Both datasources stay declared throughout.
				Config: sourceDatasourceUpdate(randomName+" - Source Update", "source_datasource_uid = grafana_data_source.update_source_a.uid"),
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.source_update", &slo),
					resource.TestCheckResourceAttrPair(
						"grafana_slo.source_update", "query.0.freeform.0.source_datasource_uid",
						"grafana_data_source.update_source_a", "uid",
					),
				),
			},
			{
				// Tests Update -> different value: the new source_datasource_uid2 must be sent and read back.
				Config: sourceDatasourceUpdate(randomName+" - Source Update", "source_datasource_uid = grafana_data_source.update_source_b.uid"),
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.source_update", &slo),
					resource.TestCheckResourceAttrPair(
						"grafana_slo.source_update", "query.0.freeform.0.source_datasource_uid",
						"grafana_data_source.update_source_b", "uid",
					),
				),
			},
			{
				// Tests Update, value -> unset: removing the attribute from HCL must clear it
				// on the API, not leave the previous UID stored.
				Config: sourceDatasourceUpdate(randomName+" - Source Update", ""),
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.source_update", &slo),
					resource.TestCheckNoResourceAttr("grafana_slo.source_update", "query.0.freeform.0.source_datasource_uid"),
					testAccSloCheckNoSourceDatasourceUID("grafana_slo.source_update"),
				),
			},
			{
				// Tests plan-only: refresh GETs the SLO from API; plan against the same HCL produces no diffs
				Config:   sourceDatasourceUpdate(randomName+" - Source Update", ""),
				PlanOnly: true,
			},
			{
				// Tests that an in-place update of search_expression is applied.
				Config: testutils.TestAccExampleWithReplace(t, "resources/grafana_slo/resource_search_expression.tf", map[string]string{
					"shipping connected services": "checkout connected services",
				}),
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.search_expression", &slo),
					resource.TestCheckResourceAttr("grafana_slo.search_expression", "search_expression", "checkout connected services"),
				),
			},
			{
				// Tests that dropping search_expression from the config clears it on
				// the same SLO rather than leaving the previous value stranded in
				// state. The attribute is Optional and not Computed, so removing it
				// must read back as null -- same shape as the folder_uid check above.
				Config: testutils.TestAccExampleWithReplace(t, "resources/grafana_slo/resource_search_expression.tf", map[string]string{
					`search_expression = "shipping connected services"`: "",
				}),
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.search_expression", &slo),
					resource.TestCheckNoResourceAttr("grafana_slo.search_expression", "search_expression"),
				),
			},
			{
				// Tests the custom dashboard UID
				Config: testutils.TestAccExample(t, "resources/grafana_slo/resource_custom_dashboard.tf"),
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.custom_dashboard", &slo),
					resource.TestCheckResourceAttr("grafana_slo.custom_dashboard", "custom_dashboard_uid", "my-service-overview"),
				),
			},
			{
				ResourceName:      "grafana_slo.custom_dashboard",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// Tests that dropping custom_dashboard_uid from the config clears it
				// rather than leaving the previous value stranded in state.
				Config: testutils.TestAccExampleWithReplace(t, "resources/grafana_slo/resource_custom_dashboard.tf", map[string]string{
					`custom_dashboard_uid = "my-service-overview"`: "",
				}),
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.custom_dashboard", &slo),
					resource.TestCheckNoResourceAttr("grafana_slo.custom_dashboard", "custom_dashboard_uid"),
				),
			},
			{
				// Tests Asserts Integration
				Config: testutils.TestAccExampleWithReplace(t, "resources/grafana_slo/resource_asserts.tf", map[string]string{
					"Asserts SLO Example": randomName + " - Asserts",
				}),
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExistsWithProvenance("grafana_slo.asserts_example", &slo, "asserts"),
					resource.TestCheckResourceAttrSet("grafana_slo.asserts_example", "id"),
					resource.TestCheckResourceAttr("grafana_slo.asserts_example", "name", randomName+" - Asserts"),
					// Verify Asserts integration labels
					resource.TestCheckResourceAttr("grafana_slo.asserts_example", "label.0.key", "grafana_slo_provenance"),
					resource.TestCheckResourceAttr("grafana_slo.asserts_example", "label.0.value", "asserts"),
					resource.TestCheckResourceAttr("grafana_slo.asserts_example", "label.1.key", "service_name"),
					resource.TestCheckResourceAttr("grafana_slo.asserts_example", "label.2.key", "team_name"),
					// Verify search expression
					resource.TestCheckResourceAttr("grafana_slo.asserts_example", "search_expression", "my-service connected services"),
					// Verify the SLO has the correct Asserts provenance
					testAccSloCheckAssertsProvenance("grafana_slo.asserts_example"),
				),
			},
		},
	})
}

// Tests that recreating an out-of-band deleted SLO works without error.
func TestAccSLO_recreate(t *testing.T) {
	testutils.CheckCloudInstanceTestsEnabled(t)
	var slo slo.SloV00Slo
	randomName := acctest.RandomWithPrefix("SLO Terraform Testing")
	config := testutils.TestAccExampleWithReplace(t, "resources/grafana_slo/resource.tf", map[string]string{
		"Terraform Testing": randomName,
	})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,

		// Implicitly tests destroy
		CheckDestroy: testAccSloCheckDestroy(&slo),
		Steps: []resource.TestStep{
			// Create
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.test", &slo),
					resource.TestCheckResourceAttrSet("grafana_slo.test", "id"),
					resource.TestCheckResourceAttr("grafana_slo.test", "name", randomName),
					resource.TestCheckResourceAttr("grafana_slo.test", "description", "Terraform Description"),
					resource.TestCheckResourceAttr("grafana_slo.test", "query.0.type", "freeform"),
					resource.TestCheckResourceAttr("grafana_slo.test", "query.0.freeform.0.query", "sum(rate(apiserver_request_total{code!=\"500\"}[$__rate_interval])) / sum(rate(apiserver_request_total[$__rate_interval]))"),
					resource.TestCheckResourceAttr("grafana_slo.test", "objectives.0.value", "0.995"),
					resource.TestCheckResourceAttr("grafana_slo.test", "objectives.0.window", "30d"),
					resource.TestCheckNoResourceAttr("grafana_slo.test", "folder_uid"),
					testutils.CheckLister("grafana_slo.test"),
				),
			},
			// Delete out-of-band
			{
				PreConfig: func() {
					client := testutils.Provider.Meta().(*common.Client).SLOClient
					req := client.DefaultAPI.V1SloIdDelete(context.Background(), slo.Uuid)
					_, err := req.Execute()
					require.NoError(t, err)
					// A short delay while background tasks clean up the SLO. After this, the plan should be non-empty again.
					time.Sleep(5 * time.Second)
				},
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			// Re-create
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.test", &slo),
					resource.TestCheckResourceAttrSet("grafana_slo.test", "id"),
					resource.TestCheckResourceAttr("grafana_slo.test", "name", randomName),
					resource.TestCheckResourceAttr("grafana_slo.test", "description", "Terraform Description"),
					resource.TestCheckResourceAttr("grafana_slo.test", "query.0.type", "freeform"),
					resource.TestCheckResourceAttr("grafana_slo.test", "query.0.freeform.0.query", "sum(rate(apiserver_request_total{code!=\"500\"}[$__rate_interval])) / sum(rate(apiserver_request_total[$__rate_interval]))"),
					resource.TestCheckResourceAttr("grafana_slo.test", "objectives.0.value", "0.995"),
					resource.TestCheckResourceAttr("grafana_slo.test", "objectives.0.window", "30d"),
					resource.TestCheckNoResourceAttr("grafana_slo.test", "folder_uid"),
					testutils.CheckLister("grafana_slo.test"),
				),
			},
		},
	})
}

func testAccSloCheckExists(rn string, slo *slo.SloV00Slo) resource.TestCheckFunc {
	return testAccSloCheckExistsWithProvenance(rn, slo, "terraform")
}

func testAccSloCheckExistsWithProvenance(rn string, slo *slo.SloV00Slo, expectedProvenance string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[rn]
		if !ok {
			return fmt.Errorf("resource not found: %s\n %#v", rn, s.RootModule().Resources)
		}

		if rs.Primary.ID == "" {
			return fmt.Errorf("resource id not set")
		}

		client := testutils.Provider.Meta().(*common.Client).SLOClient
		req := client.DefaultAPI.V1SloIdGet(context.Background(), rs.Primary.ID)
		gotSlo, _, err := req.Execute()
		if err != nil {
			return fmt.Errorf("error getting SLO: %s", err)
		}

		if *gotSlo.ReadOnly.Provenance != expectedProvenance {
			return fmt.Errorf("expected provenance to be '%s', got '%s'", expectedProvenance, *gotSlo.ReadOnly.Provenance)
		}

		*slo = *gotSlo

		return nil
	}
}

func testAlertingExists(expectation bool, rn string, slo *slo.SloV00Slo) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs := s.RootModule().Resources[rn]
		client := testutils.Provider.Meta().(*common.Client).SLOClient
		req := client.DefaultAPI.V1SloIdGet(context.Background(), rs.Primary.ID)
		gotSlo, _, err := req.Execute()

		if err != nil {
			return fmt.Errorf("error getting SLO: %s", err)
		}
		*slo = *gotSlo

		if slo.Alerting == nil && expectation == false {
			return nil
		}

		if slo.Alerting != nil && expectation == true {
			return nil
		}

		return fmt.Errorf("SLO Alerting expectation mismatch")
	}
}

func testAdvancedOptionsExists(expectation bool, rn string, slo *slo.SloV00Slo) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs := s.RootModule().Resources[rn]
		client := testutils.Provider.Meta().(*common.Client).SLOClient
		req := client.DefaultAPI.V1SloIdGet(context.Background(), rs.Primary.ID)
		gotSlo, _, err := req.Execute()

		if err != nil {
			return fmt.Errorf("error getting SLO: %s", err)
		}
		*slo = *gotSlo

		if slo.Alerting.AdvancedOptions == nil && expectation == false {
			return nil
		}

		if slo.Alerting.AdvancedOptions != nil && expectation == true {
			return nil
		}

		return fmt.Errorf("SLO Advanced Options expectation mismatch")
	}
}

func testAccSloCheckDestroy(sloObj *slo.SloV00Slo) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		client := testutils.Provider.Meta().(*common.Client).SLOClient
		req := client.DefaultAPI.V1SloIdGet(context.Background(), sloObj.Uuid)
		gotSlo, resp, err := req.Execute()
		if err != nil {
			// Use the common error checking utility instead of custom string matching
			if common.IsNotFoundError(err) {
				return nil
			}
			// Also check for the SLO-specific OpenAPI error format
			var oapiErr slo.GenericOpenAPIError
			if errors.As(err, &oapiErr) && strings.Contains(oapiErr.Error(), "404 Not Found") {
				return nil
			}

			return fmt.Errorf("error getting SLO: %s", err)
		}

		if resp.StatusCode == 404 {
			return nil
		}

		sloType := gotSlo.ReadOnly.Status.Type
		message := gotSlo.ReadOnly.Status.GetMessage()

		if sloType == "deleting" {
			return nil
		}

		// Rule group is limited in the instance, and sometimes it makes Cloud tests to fail...
		if sloType == "error" && strings.Contains(message, "rule group limit exceeded") {
			return nil
		}

		return fmt.Errorf("grafana SLO still exists: %+v, status type: %+v, status message: %s", gotSlo, gotSlo.ReadOnly.Status.GetType(), gotSlo.ReadOnly.Status.GetMessage())
	}
}

const sloObjectivesInvalid = `
resource  "grafana_slo" "invalid" {
  name            = "Test SLO"
  description     = "Description Test SLO"
  query {
	freeform {
		query = "sum(rate(apiserver_request_total{code!=\"500\"}[$__rate_interval])) / sum(rate(apiserver_request_total[$__rate_interval]))"
	}
    type = "freeform"
  }
  destination_datasource {
	uid = "grafanacloud-prom"
  }
  objectives {
	value  = 1.5
    window = "1m"
  }
}
`

const sloEmptyDestinationDatasourceUID = `
resource "grafana_slo" "invalid" {
  name        = "Test SLO"
  description = "Description Test SLO"
  query {
	freeform {
		query = "sum(rate(apiserver_request_total{code!=\"500\"}[$__rate_interval])) / sum(rate(apiserver_request_total[$__rate_interval]))"
	}
    type = "freeform"
  }
  destination_datasource {
    uid = ""
  }
  objectives {
	value  = 0.995
    window = "28d"
  }
}
`

const sloMissingDestinationDatasource = `
resource  "grafana_slo" "invalid" {
  name            = "Test SLO"
  description     = "Description Test SLO"
  query {
	freeform {
		query = "sum(rate(apiserver_request_total{code!=\"500\"}[$__rate_interval])) / sum(rate(apiserver_request_total[$__rate_interval]))"
	}
    type = "freeform"
  }
  objectives {
	value  = 1.5
    window = "1m"
  }
}
`

const graphiteBadFormat = `
resource "grafana_slo" "invalid" {
  name        = "Terraform Testing"
  description = "Terraform Description"
  query {
    grafana_queries {
      grafana_queries = jsonencode([
  {
    "datasource": {
      "type": "graphite",
      "uid": "grafanacloud-graphite"
    },
    "refId": "Success",
    "target": "groupByNode(perSecond(web.*.http.2xx_success.*.*), 1, 'avg''')"
  },
  {
    "datasource": {
      "type": "graphite",
      "uid": "grafanacloud-graphite"
    },
    "refId": "Total",
    "target": "groupByNode(perSecond(web.*.http.*.*.*), 1, 'avg')"
  },
  {
    "datasource": {
      "type": "__expr__",
      "uid": "__expr__"
    },
    "expression": "$Success / $Total",
    "refId": "Expression",
    "type": "math"
  }
])
    }
    type = "grafana_queries"
  }
  destination_datasource {
    uid = "grafanacloud-prom"
  }
  objectives {
    value  = 0.995
    window = "30d"
  }

  label {
    key   = "slo"
    value = "terraform"
  }
  alerting {
    fastburn {
      annotation {
        key   = "name"
        value = "SLO Burn Rate Very High"
      }
      annotation {
        key   = "description"
        value = "Error budget is burning too fast"
      }
    }

    slowburn {
      annotation {
        key   = "name"
        value = "SLO Burn Rate High"
      }
      annotation {
        key   = "description"
        value = "Error budget is burning too fast"
      }
    }
  }
}
`

func emptyAlert(name string) string {
	return fmt.Sprintf(`
	resource "grafana_slo" "empty_alert" {
	  description = "%[1]s"
	  name        = "%[1]s"
	  objectives {
		value  = 0.995
		window = "28d"
	  }
	  destination_datasource {
		uid = "grafanacloud-prom"
	  }
	  query {
		type = "freeform"
		freeform {
		  query = "sum(rate(apiserver_request_total{code!=\"500\"}[$__rate_interval])) / sum(rate(apiserver_request_total[$__rate_interval]))"
		}
	  }
	  alerting {}
	}
	`, name)
}

func emptyBurnAlert(name string) string {
	return fmt.Sprintf(`
	resource "grafana_slo" "empty_burn_alert" {
	  description = "%[1]s"
	  name        = "%[1]s"
	  objectives {
		value  = 0.995
		window = "28d"
	  }
	  destination_datasource {
		uid = "grafanacloud-prom"
	  }
	  query {
		type = "freeform"
		freeform {
		  query = "sum(rate(apiserver_request_total{code!=\"500\"}[$__rate_interval])) / sum(rate(apiserver_request_total[$__rate_interval]))"
		}
	  }
	  alerting {
		fastburn {}
		slowburn {}
	  }
	}
	`, name)
}

// sourceDatasourceUpdate renders the same grafana_slo address with a caller-supplied
// source_datasource_uid line, so consecutive steps can mutate just that attribute.
// Pass "" to omit it. Both datasources are declared in every variant so switching the
// SLO between them does not also create or destroy a datasource.
func sourceDatasourceUpdate(name string, sourceUIDLine string) string {
	return fmt.Sprintf(`
resource "grafana_data_source" "update_source_a" {
  type = "prometheus"
  name = "%[1]s - A"
  url  = "https://prometheus-a.example.com/"
}

resource "grafana_data_source" "update_source_b" {
  type = "prometheus"
  name = "%[1]s - B"
  url  = "https://prometheus-b.example.com/"
}

resource "grafana_slo" "source_update" {
  description = "%[1]s"
  name        = "%[1]s"
  objectives {
    value  = 0.995
    window = "28d"
  }
  destination_datasource {
    uid = "grafanacloud-prom"
  }
  query {
    type = "freeform"
    freeform {
      query = "sum(rate(apiserver_request_total{code!=\"500\"}[$__rate_interval])) / sum(rate(apiserver_request_total[$__rate_interval]))"
      %[2]s
    }
  }
}
`, name, sourceUIDLine)
}

// testAccSloCheckNoSourceDatasourceUID asserts the field is absent on the API side, not
// just in state. TestCheckNoResourceAttr alone would pass if the read path dropped a
// value the API still had stored.
func testAccSloCheckNoSourceDatasourceUID(rn string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[rn]
		if !ok {
			return fmt.Errorf("resource not found: %s", rn)
		}

		client := testutils.Provider.Meta().(*common.Client).SLOClient
		gotSlo, _, err := client.DefaultAPI.V1SloIdGet(context.Background(), rs.Primary.ID).Execute()
		if err != nil {
			return fmt.Errorf("error getting SLO: %s", err)
		}

		if gotSlo.Query.Freeform == nil {
			return fmt.Errorf("expected a freeform query, got none")
		}
		if uid := gotSlo.Query.Freeform.SourceDatasourceUid; uid != nil {
			return fmt.Errorf("expected sourceDatasourceUid to be cleared on the API, got %q", *uid)
		}

		return nil
	}
}

// sourceMatchesDestinationDatasource sets source_datasource_uid to the same UID as
// destination_datasource. Both point at grafanacloud-prom so the config needs no
// provisioned datasource — the destination has to be rule-write capable, which a
// freshly created Prometheus datasource is not guaranteed to be.
func sourceMatchesDestinationDatasource(name string) string {
	return fmt.Sprintf(`
resource "grafana_slo" "source_matches_destination" {
  description = "%[1]s"
  name        = "%[1]s"
  objectives {
    value  = 0.995
    window = "28d"
  }
  destination_datasource {
    uid = "grafanacloud-prom"
  }
  query {
    type = "freeform"
    freeform {
      query                 = "sum(rate(apiserver_request_total{code!=\"500\"}[$__rate_interval])) / sum(rate(apiserver_request_total[$__rate_interval]))"
      source_datasource_uid = "grafanacloud-prom"
    }
  }
}
`, name)
}

func noSourceDatasource(name string) string {
	return fmt.Sprintf(`
resource "grafana_slo" "no_source_datasource" {
  description = "%[1]s"
  name        = "%[1]s"
  objectives {
    value  = 0.995
    window = "28d"
  }
  destination_datasource {
    uid = "grafanacloud-prom"
  }
  query {
    type = "freeform"
    freeform {
      query = "sum(rate(apiserver_request_total{code!=\"500\"}[$__rate_interval])) / sum(rate(apiserver_request_total[$__rate_interval]))"
    }
  }
}
`, name)
}

func noAlert(name string) string {
	return fmt.Sprintf(`
resource "grafana_slo" "no_alert" {
	description = "%[1]s"
	name        = "%[1]s"
  objectives {
    value  = 0.995
    window = "28d"
  }
  destination_datasource {
	uid = "grafanacloud-prom"
  }
  query {
    type = "freeform"
    freeform {
      query = "sum(rate(apiserver_request_total{code!=\"500\"}[$__rate_interval])) / sum(rate(apiserver_request_total[$__rate_interval]))"
    }
  }
}
`, name)
}

func TestAccResourceInvalidSlo(t *testing.T) {
	testutils.CheckCloudInstanceTestsEnabled(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      sloObjectivesInvalid,
				ExpectError: regexp.MustCompile("Error:"),
			},
			{
				Config:      sloEmptyDestinationDatasourceUID,
				ExpectError: regexp.MustCompile("uid must be a non-empty string"),
			},
			{
				Config:      sloMissingDestinationDatasource,
				ExpectError: regexp.MustCompile("Error: Insufficient destination_datasource blocks"),
			},
			{
				Config:      graphiteBadFormat,
				ExpectError: regexp.MustCompile("Error: Unable to create SLO"),
			},
		},
	})
}

// sloWithUUID returns a minimal SLO config with a custom uuid. The API only
// accepts uuids of at most 21 characters made of lowercase letters and digits.
func sloWithUUID(uuid string) string {
	return fmt.Sprintf(`
resource "grafana_slo" "invalid_uuid" {
  uuid        = %q
  name        = "Test SLO invalid uuid"
  description = "Description Test SLO"
  query {
    freeform {
      query = "sum(rate(apiserver_request_total{code!=\"500\"}[$__rate_interval])) / sum(rate(apiserver_request_total[$__rate_interval]))"
    }
    type = "freeform"
  }
  destination_datasource {
    uid = "grafanacloud-prom"
  }
  objectives {
    value  = 0.995
    window = "28d"
  }
}
`, uuid)
}

// TestAccResourceInvalidSloUUID checks that custom uuids breaking the API rules
// (grafana/slo pkg/processor/slo_processor.go) are rejected and that the API
// message reaches the user.
func TestAccResourceInvalidSloUUID(t *testing.T) {
	testutils.CheckCloudInstanceTestsEnabled(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      sloWithUUID("ABC123"),
				ExpectError: regexp.MustCompile("contains invalid characters"),
			},
			{
				Config:      sloWithUUID("abc-123"),
				ExpectError: regexp.MustCompile("contains invalid characters"),
			},
			{
				Config:      sloWithUUID(strings.Repeat("a", 22)),
				ExpectError: regexp.MustCompile("too long"),
			},
		},
	})
}

func TestValidateGrafanaQuery(t *testing.T) {
	tests := map[string]struct {
		query         string
		expectedDiags diag.Diagnostics
	}{
		"prometheus": {
			query: "sum(rate(apiserver_request_total{code!=\"500\"}[$__rate_interval])) / sum(rate(apiserver_request_total[$__rate_interval]))",
			expectedDiags: diag.Diagnostics{diag.Diagnostic{
				Severity:      diag.Error,
				Summary:       "Bad Format",
				Detail:        "expected grafana queries to be valid JSON format",
				AttributePath: cty.IndexPath(cty.Value{}),
			}},
		},
		"grafanaQueries_success": {
			query:         createGrafanaQuery(true, []map[string]any{}),
			expectedDiags: diag.Diagnostics{},
		},
		"grafanaQueries_noRefId": {
			query: createGrafanaQuery(false, []map[string]any{{}}),
			expectedDiags: diag.Diagnostics{
				diag.Diagnostic{
					Severity:      diag.Error,
					Summary:       "Missing Required Field",
					Detail:        fmt.Sprintf("expected grafana query to have a 'refId' field (%s)", "{}"),
					AttributePath: append(cty.IndexPath(cty.Value{}), cty.IndexStep{Key: cty.StringVal("refId")}),
				},
			},
		},
		"grafanaQueries_noDatasource": {
			query: createGrafanaQuery(false, []map[string]any{{"refId": "A"}}),
			expectedDiags: diag.Diagnostics{
				diag.Diagnostic{
					Severity:      diag.Error,
					Summary:       "Missing Required Field",
					Detail:        "expected grafana query to have a 'datasource' field (refId:A)",
					AttributePath: append(cty.IndexPath(cty.Value{}), cty.IndexStep{Key: cty.StringVal("datasource")}),
				},
			},
		},
		"grafanaQueries_missingFields": {
			query: createGrafanaQuery(false, []map[string]any{{"refId": "A", "datasource": models.DataSource{}}}),
			expectedDiags: diag.Diagnostics{
				diag.Diagnostic{
					Severity:      diag.Error,
					Summary:       "Missing Required Field",
					Detail:        "expected grafana query datasource field to have a 'type' field (refId:A)",
					AttributePath: append(cty.IndexPath(cty.Value{}), cty.IndexStep{Key: cty.StringVal("datasource")}, cty.IndexStep{Key: cty.StringVal("type")}),
				},
				diag.Diagnostic{
					Severity:      diag.Error,
					Summary:       "Missing Required Field",
					Detail:        "expected grafana query datasource field to have a 'uid' field (refId:A)",
					AttributePath: append(cty.IndexPath(cty.Value{}), cty.IndexStep{Key: cty.StringVal("datasource")}, cty.IndexStep{Key: cty.StringVal("uid")}),
				},
			},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			err := slo2.ValidateGrafanaQuery(tc.query)

			if len(tc.expectedDiags) > 0 {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func createGrafanaQuery(useDefault bool, input []map[string]any) string {
	const grafanaQueriesQuery = `
      [
        {
          "aggregation": "Sum",
          "alias": "",
          "application": "57831",
          "applicationName": "petclinic",
          "datasource": {
            "type": "dlopes7-appdynamics-datasource",
            "uid": "appdynamics_localdev"
          },
          "delimiter": "|",
          "isRawQuery": false,
          "metric": "Overall Application Performance|Calls per Minute",
          "queryType": "metrics",
          "refId": "total",
          "rollUp": true,
          "schemaVersion": "3.9.5",
          "transformLegend": "Segments",
          "transformLegendText": ""
        },
        {
          "aggregation": "Sum",
          "alias": "",
          "application": "57831",
          "applicationName": "petclinic",
          "datasource": {
            "type": "dlopes7-appdynamics-datasource",
            "uid": "appdynamics_localdev"
          },
          "intervalMs": 1000,
          "maxDataPoints": 43200,
          "delimiter": "|",
          "isRawQuery": false,
          "metric": "Overall Application Performance|Calls per Minute",
          "queryType": "metrics",
          "refId": "also_total",
          "rollUp": true,
          "schemaVersion": "3.9.5",
          "transformLegend": "Segments",
          "transformLegendText": ""
        },
        {
          "conditions": [
              {
                  "evaluator": {
                      "params": [
                          0,
                          0
                      ],
                      "type": "gt"
                  },
                  "operator": {
                      "type": "and"
                  },
                  "query": {
                      "params": []
                  },
                  "reducer": {
                      "params": [],
                      "type": "avg"
                  },
                  "type": "query"
              }
          ],
          "datasource": {
              "name": "Expression",
              "type": "__expr__",
              "uid": "__expr__"
          },
          "expression": "($total / $also_total)",
          "intervalMs": 1000,
          "maxDataPoints": 43200,
          "refId": "C",
          "type": "math"
        }
      ]`

	if useDefault {
		return grafanaQueriesQuery
	}

	output, _ := json.Marshal(input)
	return string(output)
}

func TestAccResourceSloWithCustomUUID(t *testing.T) {
	testutils.CheckCloudInstanceTestsEnabled(t)
	customUUID := "mycustomuuid"

	var slo slo.SloV00Slo
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		CheckDestroy:             testAccSloCheckDestroy(&slo),
		Steps: []resource.TestStep{
			{
				// Test creating SLO with custom UUID
				Config: testAccSloWithCustomUUID(customUUID),
				Check: resource.ComposeTestCheckFunc(
					testAccSloCheckExists("grafana_slo.custom_uuid_test", &slo),
					resource.TestCheckResourceAttr("grafana_slo.custom_uuid_test", "uuid", customUUID),
					resource.TestCheckResourceAttr("grafana_slo.custom_uuid_test", "id", customUUID),
					resource.TestCheckResourceAttr("grafana_slo.custom_uuid_test", "description", "Custom UUID Test Description"),
				),
			},
			{
				// Test importing SLO with custom UUID
				ResourceName:      "grafana_slo.custom_uuid_test",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func testAccSloWithCustomUUID(uuid string) string {
	return fmt.Sprintf(`
resource "grafana_slo" "custom_uuid_test" {
  name        = "mycustomuuid"
  description = "Custom UUID Test Description"
  uuid        = "%s"
  
  query {
    freeform {
      query = "sum(rate(apiserver_request_total{code!=\"500\"}[$__rate_interval])) / sum(rate(apiserver_request_total[$__rate_interval]))"
    }
    type = "freeform"
  }
  
  objectives {
    value  = 0.995
    window = "30d"
  }
  
  destination_datasource {
    uid = "grafanacloud-prom"
  }
  
  label {
    key   = "test"
    value = "custom-uuid"
  }
}
`, uuid)
}

// testAccSloCheckAssertsProvenance verifies that the SLO has the correct Asserts provenance
func testAccSloCheckAssertsProvenance(rn string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[rn]
		if !ok {
			return fmt.Errorf("resource not found: %s", rn)
		}

		if rs.Primary.ID == "" {
			return fmt.Errorf("resource id not set")
		}

		client := testutils.Provider.Meta().(*common.Client).SLOClient
		req := client.DefaultAPI.V1SloIdGet(context.Background(), rs.Primary.ID)
		gotSlo, _, err := req.Execute()
		if err != nil {
			return fmt.Errorf("error getting SLO: %s", err)
		}

		// Check that the SLO has the correct provenance
		if gotSlo.ReadOnly == nil || gotSlo.ReadOnly.Provenance == nil {
			return fmt.Errorf("SLO provenance is not set")
		}

		if *gotSlo.ReadOnly.Provenance != "asserts" {
			return fmt.Errorf("expected SLO provenance to be 'asserts', got '%s'", *gotSlo.ReadOnly.Provenance)
		}

		// Verify the SLO has the Asserts provenance label
		hasAssertsLabel := false
		for _, label := range gotSlo.Labels {
			if label.Key == "grafana_slo_provenance" && label.Value == "asserts" {
				hasAssertsLabel = true
				break
			}
		}

		if !hasAssertsLabel {
			return fmt.Errorf("SLO does not have the grafana_slo_provenance=asserts label")
		}

		return nil
	}
}
