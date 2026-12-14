package oncall_test

import (
	"fmt"
	"regexp"
	"testing"

	onCallAPI "github.com/grafana/amixr-api-go-client"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common"
	"github.com/grafana/terraform-provider-grafana/v5/internal/testutils"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

func TestAccOnCallSchedule_basic(t *testing.T) {
	testutils.CheckCloudInstanceTestsEnabled(t)

	scheduleName := fmt.Sprintf("schedule-%s", acctest.RandString(8))

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckOnCallScheduleResourceDestroy,
		Steps: []resource.TestStep{
			{
				Config: testAccOnCallScheduleConfig(scheduleName),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckOnCallScheduleResourceExists("grafana_oncall_schedule.test-acc-schedule"),
					resource.TestCheckResourceAttr("grafana_oncall_schedule.test-acc-schedule", "enable_web_overrides", "false"),
				),
			},
			{
				ImportState:       true,
				ResourceName:      "grafana_oncall_schedule.test-acc-schedule",
				ImportStateVerify: true,
			},
			{
				Config: testAccOnCallScheduleConfigOverrides(scheduleName, true),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckOnCallScheduleResourceExists("grafana_oncall_schedule.test-acc-schedule"),
					resource.TestCheckResourceAttr("grafana_oncall_schedule.test-acc-schedule", "enable_web_overrides", "true"),
				),
			},
			{
				ImportState:       true,
				ResourceName:      "grafana_oncall_schedule.test-acc-schedule",
				ImportStateVerify: true,
			},
			{
				Config: testAccOnCallScheduleConfigOverrides(scheduleName, false),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckOnCallScheduleResourceExists("grafana_oncall_schedule.test-acc-schedule"),
					resource.TestCheckResourceAttr("grafana_oncall_schedule.test-acc-schedule", "enable_web_overrides", "false"),
				),
			},
			{
				Config: testAccOnCallWebScheduleConfig(scheduleName),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckOnCallScheduleResourceExists("grafana_oncall_schedule.test-acc-schedule"),
					resource.TestCheckResourceAttr("grafana_oncall_schedule.test-acc-schedule", "type", "web"),
				),
			},
			{
				ImportState:       true,
				ResourceName:      "grafana_oncall_schedule.test-acc-schedule",
				ImportStateVerify: true,
			},
			{
				Config: testAccOnCallWebScheduleNotificationConfig(scheduleName, `
	notify_oncall_shift_freq = 0
	mention_oncall_start     = false
	mention_oncall_next      = true
	notify_empty_oncall      = 3
	enabled_reports          = []
`),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckOnCallScheduleResourceExists("grafana_oncall_schedule.test-acc-schedule"),
					resource.TestCheckResourceAttr("grafana_oncall_schedule.test-acc-schedule", "notify_oncall_shift_freq", "0"),
					resource.TestCheckResourceAttr("grafana_oncall_schedule.test-acc-schedule", "mention_oncall_start", "false"),
					resource.TestCheckResourceAttr("grafana_oncall_schedule.test-acc-schedule", "mention_oncall_next", "true"),
					resource.TestCheckResourceAttr("grafana_oncall_schedule.test-acc-schedule", "notify_empty_oncall", "3"),
					resource.TestCheckResourceAttr("grafana_oncall_schedule.test-acc-schedule", "enabled_reports.#", "0"),
				),
			},
			{
				ImportState:       true,
				ResourceName:      "grafana_oncall_schedule.test-acc-schedule",
				ImportStateVerify: true,
			},
			{
				Config: testAccOnCallWebScheduleNotificationConfig(scheduleName, `
	enabled_reports = [1, 2]
`),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckOnCallScheduleResourceExists("grafana_oncall_schedule.test-acc-schedule"),
					resource.TestCheckResourceAttr("grafana_oncall_schedule.test-acc-schedule", "enabled_reports.#", "2"),
				),
			},
		},
	})
}

func testAccCheckOnCallScheduleResourceDestroy(s *terraform.State) error {
	client := testutils.Provider.Meta().(*common.Client).OnCallClient
	for _, r := range s.RootModule().Resources {
		if r.Type != "grafana_oncall_schedule" {
			continue
		}

		if _, _, err := client.Schedules.GetSchedule(r.Primary.ID, &onCallAPI.GetScheduleOptions{}); err == nil {
			return fmt.Errorf("Schedule still exists")
		}
	}
	return nil
}

func testAccOnCallScheduleConfig(scheduleName string) string {
	return fmt.Sprintf(`
resource "grafana_oncall_schedule" "test-acc-schedule" {
	name = "%s"
	type = "calendar"
	time_zone = "America/New_York"
}
`, scheduleName)
}

func testAccOnCallWebScheduleConfig(scheduleName string) string {
	return fmt.Sprintf(`
resource "grafana_oncall_schedule" "test-acc-schedule" {
	name = "%s"
	type = "web"
}
`, scheduleName)
}

func testAccOnCallWebScheduleNotificationConfig(scheduleName, settings string) string {
	return fmt.Sprintf(`
resource "grafana_oncall_schedule" "test-acc-schedule" {
	name = "%s"
	type = "web"
%s}
`, scheduleName, settings)
}

func testAccOnCallScheduleConfigOverrides(scheduleName string, enableWebOverrides bool) string {
	return fmt.Sprintf(`
resource "grafana_oncall_schedule" "test-acc-schedule" {
	name = "%s"
	type = "calendar"
	time_zone = "America/New_York"
	enable_web_overrides = "%t"
}
`, scheduleName, enableWebOverrides)
}

func testAccCheckOnCallScheduleResourceExists(name string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[name]
		if !ok {
			return fmt.Errorf("Not found: %s", name)
		}
		if rs.Primary.ID == "" {
			return fmt.Errorf("No Schedule ID is set")
		}

		client := testutils.Provider.Meta().(*common.Client).OnCallClient

		found, _, err := client.Schedules.GetSchedule(rs.Primary.ID, &onCallAPI.GetScheduleOptions{})
		if err != nil {
			return err
		}
		if found.ID != rs.Primary.ID {
			return fmt.Errorf("Schedule policy not found: %v - %v", rs.Primary.ID, found)
		}
		return nil
	}
}

func TestAccOnCallSchedule_conflictingTypeAttributes(t *testing.T) {
	testutils.CheckCloudInstanceTestsEnabled(t)

	scheduleName := fmt.Sprintf("schedule-%s", acctest.RandString(8))

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "grafana_oncall_schedule" "test-acc-schedule" {
	name = "%s"
	type = "web"
	shifts = ["SBM4FGN10MWYR"]
}
`, scheduleName),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile("shifts can not be set with type: web"),
			},
			{
				Config: fmt.Sprintf(`
resource "grafana_oncall_schedule" "test-acc-schedule" {
	name = "%s"
	type = "web"
	ical_url_primary = "https://example.com/calendar.ics"
}
`, scheduleName),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile("ical_url_primary can not be set with type: web"),
			},
			{
				Config: fmt.Sprintf(`
resource "grafana_oncall_schedule" "test-acc-schedule" {
	name = "%s"
	type = "ical"
	ical_url_primary = "https://example.com/calendar.ics"
	time_zone = "America/New_York"
}
`, scheduleName),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile("time_zone can not be set with type: ical"),
			},
		},
	})
}
