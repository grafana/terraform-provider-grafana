package oncall_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	onCallAPI "github.com/grafana/amixr-api-go-client"
	"github.com/grafana/terraform-provider-grafana/v4/internal/common"
	"github.com/grafana/terraform-provider-grafana/v4/internal/testutils"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

func TestAccOnCallIntegration_basic(t *testing.T) {
	testutils.CheckCloudInstanceTestsEnabled(t)

	rName := fmt.Sprintf("test-acc-%s", acctest.RandString(8))
	rType := "grafana"

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckOnCallIntegrationResourceDestroy,
		Steps: []resource.TestStep{
			{
				Config: testAccOnCallIntegrationConfig(rName, rType, ``),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckOnCallIntegrationResourceExists("grafana_oncall_integration.test-acc-integration"),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "name", rName),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "type", rType),
					resource.TestCheckResourceAttrSet("grafana_oncall_integration.test-acc-integration", "link"),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "inbound_email", ""),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "templates.#", "0"),
				),
			},
			{
				Config: testAccOnCallIntegrationConfig(rName, rType, `templates {}`),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckOnCallIntegrationResourceExists("grafana_oncall_integration.test-acc-integration"),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "name", rName),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "type", rType),
					resource.TestCheckResourceAttrSet("grafana_oncall_integration.test-acc-integration", "link"),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "templates.#", "0"),
				),
			},
			{
				Config: testAccOnCallIntegrationConfig(rName, rType, `templates {
					grouping_key = "test"
				}`),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckOnCallIntegrationResourceExists("grafana_oncall_integration.test-acc-integration"),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "name", rName),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "type", rType),
					resource.TestCheckResourceAttrSet("grafana_oncall_integration.test-acc-integration", "link"),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "templates.#", "1"),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "templates.0.grouping_key", "test"),
				),
			},
			// Remove templates
			{
				Config: testAccOnCallIntegrationConfig(rName, rType, ``),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckOnCallIntegrationResourceExists("grafana_oncall_integration.test-acc-integration"),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "name", rName),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "type", rType),
					resource.TestCheckResourceAttrSet("grafana_oncall_integration.test-acc-integration", "link"),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "templates.#", "0"),
				),
			},
			// Adding an empty list of labels
			{
				Config: testAccOnCallIntegrationConfig(rName, rType, `labels = []`),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckOnCallIntegrationResourceExists("grafana_oncall_integration.test-acc-integration"),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "name", rName),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "type", rType),
					resource.TestCheckResourceAttrSet("grafana_oncall_integration.test-acc-integration", "link"),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "labels.#", "0"),
				),
			},
			// Adding a single label
			{
				Config: testAccOnCallIntegrationConfigWithLabelDataSource(rName, rType),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckOnCallIntegrationResourceExists("grafana_oncall_integration.test-acc-integration"),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "name", rName),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "type", rType),
					resource.TestCheckResourceAttrSet("grafana_oncall_integration.test-acc-integration", "link"),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "labels.#", "1"),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "labels.0.key", "TestKey"),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "labels.0.value", "TestValue"),
				),
			},
			// Set an acknowledgement timeout
			{
				Config: testAccOnCallIntegrationConfig(rName, rType, `acknowledge_timeout = 1800`),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckOnCallIntegrationAcknowledgeTimeout("grafana_oncall_integration.test-acc-integration", 1800),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "acknowledge_timeout", "1800"),
				),
			},
			// Change it
			{
				Config: testAccOnCallIntegrationConfig(rName, rType, `acknowledge_timeout = 2700`),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckOnCallIntegrationAcknowledgeTimeout("grafana_oncall_integration.test-acc-integration", 2700),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "acknowledge_timeout", "2700"),
				),
			},
			// Out of range values are rejected at plan time
			{
				Config:      testAccOnCallIntegrationConfig(rName, rType, `acknowledge_timeout = 59`),
				ExpectError: regexp.MustCompile(`expected acknowledge_timeout to be in the range \(60 - 86400\)`),
			},
			// Remove it, which turns the timeout off
			{
				Config: testAccOnCallIntegrationConfig(rName, rType, ``),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckOnCallIntegrationAcknowledgeTimeout("grafana_oncall_integration.test-acc-integration", 0),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "acknowledge_timeout", "0"),
				),
			},
		},
	})
}

// testAccCheckOnCallIntegrationAcknowledgeTimeout checks the timeout stored on the server. 0 means off (null).
func testAccCheckOnCallIntegrationAcknowledgeTimeout(name string, want int) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[name]
		if !ok {
			return fmt.Errorf("Not found: %s", name)
		}

		client := testutils.Provider.Meta().(*common.Client).OnCallClient
		found, _, err := client.Integrations.GetIntegration(rs.Primary.ID, &onCallAPI.GetIntegrationOptions{})
		if err != nil {
			return err
		}

		got := 0
		if found.AcknowledgeTimeout != nil {
			got = *found.AcknowledgeTimeout
		}
		if got != want {
			return fmt.Errorf("acknowledge_timeout on the server = %d, want %d", got, want)
		}
		return nil
	}
}

func TestAccOnCallIntegration_inboundEmail(t *testing.T) {
	testutils.CheckCloudInstanceTestsEnabled(t)

	rName := fmt.Sprintf("test-acc-%s", acctest.RandString(8))

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckOnCallIntegrationResourceDestroy,
		Steps: []resource.TestStep{
			{
				Config: testAccOnCallIntegrationConfig(rName, "inbound_email", ``),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckOnCallIntegrationResourceExists("grafana_oncall_integration.test-acc-integration"),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "name", rName),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "type", "inbound_email"),
					resource.TestCheckResourceAttrSet("grafana_oncall_integration.test-acc-integration", "inbound_email"),
					resource.TestCheckResourceAttrWith("grafana_oncall_integration.test-acc-integration", "inbound_email", func(value string) error {
						if value == "" {
							return fmt.Errorf("expected inbound_email to be non-empty for inbound_email integration type")
						}
						return nil
					}),
				),
			},
		},
	})
}

func testAccCheckOnCallIntegrationResourceDestroy(s *terraform.State) error {
	client := testutils.Provider.Meta().(*common.Client).OnCallClient
	for name, r := range s.RootModule().Resources {
		// Data sources only read integrations, such as a team's direct paging
		// integration, which outlives the test.
		if r.Type != "grafana_oncall_integration" || strings.HasPrefix(name, "data.") {
			continue
		}

		if _, _, err := client.Integrations.GetIntegration(r.Primary.ID, &onCallAPI.GetIntegrationOptions{}); err == nil {
			return fmt.Errorf("integration still exists")
		}
	}
	return nil
}

func testAccOnCallIntegrationConfig(rName, rType, additionalConfigs string) string {
	return fmt.Sprintf(`
resource "grafana_oncall_integration" "test-acc-integration" {
	name = "%s"
	type = "%s"
	default_route {
	    slack {
	        enabled = false
	    }
	    telegram {
	        enabled = false
	    }
	}

	%s
}

`, rName, rType, additionalConfigs)
}

func testAccOnCallIntegrationConfigWithLabelDataSource(rName, rType string) string {
	datasource := `
data "grafana_oncall_label" "test-acc-integration-label" {
  key      = "TestKey"
  value    = "TestValue"
}
`

	return datasource + testAccOnCallIntegrationConfig(rName, rType, `labels = [data.grafana_oncall_label.test-acc-integration-label]`)
}

func testAccCheckOnCallIntegrationResourceExists(name string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[name]
		if !ok {
			return fmt.Errorf("Not found: %s", name)
		}
		if rs.Primary.ID == "" {
			return fmt.Errorf("No Integration ID is set")
		}

		client := testutils.Provider.Meta().(*common.Client).OnCallClient

		found, _, err := client.Integrations.GetIntegration(rs.Primary.ID, &onCallAPI.GetIntegrationOptions{})
		if err != nil {
			return err
		}
		if found.ID != rs.Primary.ID {
			return fmt.Errorf("Integration not found: %v - %v", rs.Primary.ID, found)
		}
		return nil
	}
}

// TestAccOnCallIntegration_labelValueEndingInDigit covers a static label value
// that ends in a digit, such as a region slug. The API accepts it, so the
// provider must not reject it at plan time.
func TestAccOnCallIntegration_labelValueEndingInDigit(t *testing.T) {
	testutils.CheckCloudInstanceTestsEnabled(t)

	rName := fmt.Sprintf("test-acc-%s", acctest.RandString(8))
	rType := "grafana"

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckOnCallIntegrationResourceDestroy,
		Steps: []resource.TestStep{
			{
				Config: testAccOnCallIntegrationConfigWithLabelNames(rName, rType, "terraform_acc_region", "prod-eu-west-2"),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckOnCallIntegrationResourceExists("grafana_oncall_integration.test-acc-integration"),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "labels.#", "1"),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "labels.0.key", "terraform_acc_region"),
					resource.TestCheckResourceAttr("grafana_oncall_integration.test-acc-integration", "labels.0.value", "prod-eu-west-2"),
				),
			},
		},
	})
}

func TestAccOnCallIntegration_invalidLabelNames(t *testing.T) {
	testutils.CheckCloudInstanceTestsEnabled(t)

	rName := fmt.Sprintf("test-acc-%s", acctest.RandString(8))
	rType := "grafana"

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      testAccOnCallIntegrationConfigWithLabelNames(rName, rType, "TestKey", "1prod"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`labels\[0\].value "1prod"`),
			},
			{
				Config:      testAccOnCallIntegrationConfigWithLabelNames(rName, rType, "1TestKey", "prod"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`labels\[0\].key "1TestKey"`),
			},
		},
	})
}

func testAccOnCallIntegrationConfigWithLabelNames(rName, rType, key, value string) string {
	datasource := fmt.Sprintf(`
data "grafana_oncall_label" "test-acc-integration-label" {
  key      = "%s"
  value    = "%s"
}
`, key, value)

	return datasource + testAccOnCallIntegrationConfig(rName, rType, `labels = [data.grafana_oncall_label.test-acc-integration-label]`)
}
