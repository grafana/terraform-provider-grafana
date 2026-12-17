package appplatform_test

import (
	"fmt"
	"testing"

	"github.com/grafana/terraform-provider-grafana/v5/internal/testutils"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	terraformresource "github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
)

const folderV1ResourceName = "grafana_apps_folder_folder_v1.test"

func TestAccFolderV1_basic(t *testing.T) {
	testutils.CheckOSSTestsEnabled(t, ">=13.0.0")

	randSuffix := acctest.RandString(6)

	terraformresource.ParallelTest(t, terraformresource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		Steps: []terraformresource.TestStep{
			{
				Config: testAccFolderV1Basic(randSuffix),
				Check: terraformresource.ComposeTestCheckFunc(
					terraformresource.TestCheckResourceAttrSet(folderV1ResourceName, "id"),
					terraformresource.TestCheckResourceAttr(folderV1ResourceName, "spec.title", "Test Folder"),
					terraformresource.TestCheckResourceAttr(folderV1ResourceName, "spec.description", "Managed by Terraform"),
				),
			},
			{
				// Re-applying an unchanged configuration must be a no-op. This guards against
				// churn in the plan.
				Config:   testAccFolderV1Basic(randSuffix),
				PlanOnly: true,
			},
			{
				ResourceName:      folderV1ResourceName,
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{
					"options.%",
					"options.overwrite",
					"options.allow_ui_updates",
				},
				ImportStateIdFunc: importStateIDFunc(folderV1ResourceName),
			},
		},
	})
}

func TestAccFolderV1_nested(t *testing.T) {
	testutils.CheckOSSTestsEnabled(t, ">=13.0.0")

	randSuffix := acctest.RandString(6)

	terraformresource.ParallelTest(t, terraformresource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		Steps: []terraformresource.TestStep{
			{
				Config: testAccFolderV1Nested(randSuffix),
				Check: terraformresource.ComposeTestCheckFunc(
					terraformresource.TestCheckResourceAttr(
						"grafana_apps_folder_folder_v1.child", "metadata.folder_uid",
						fmt.Sprintf("test-folder-parent-%s", randSuffix),
					),
				),
			},
			{
				Config:   testAccFolderV1Nested(randSuffix),
				PlanOnly: true,
			},
		},
	})
}

func testAccFolderV1Basic(randSuffix string) string {
	return fmt.Sprintf(`
resource "grafana_apps_folder_folder_v1" "test" {
  metadata {
    uid = "test-folder-%[1]s"
  }

  spec {
    title       = "Test Folder"
    description = "Managed by Terraform"
  }
}
`, randSuffix)
}

func testAccFolderV1Nested(randSuffix string) string {
	return fmt.Sprintf(`
resource "grafana_apps_folder_folder_v1" "parent" {
  metadata {
    uid = "test-folder-parent-%[1]s"
  }

  spec {
    title = "Test Parent Folder"
  }
}

resource "grafana_apps_folder_folder_v1" "child" {
  metadata {
    uid        = "test-folder-child-%[1]s"
    folder_uid = grafana_apps_folder_folder_v1.parent.metadata.uid
  }

  spec {
    title = "Test Child Folder"
  }
}
`, randSuffix)
}

// TestAccFolderV1_parallelCreate creates many folders in a single apply, some of them nested under
// a shared parent. Terraform applies independent resources concurrently, so this exercises
// concurrent creates against the folder API, which the legacy grafana_folder resource guards with a
// mutex.
func TestAccFolderV1_parallelCreate(t *testing.T) {
	testutils.CheckOSSTestsEnabled(t, ">=13.0.0")

	randSuffix := acctest.RandString(6)

	terraformresource.ParallelTest(t, terraformresource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		Steps: []terraformresource.TestStep{
			{
				Config: testAccFolderV1Many(randSuffix, 20),
				Check: terraformresource.ComposeTestCheckFunc(
					terraformresource.TestCheckResourceAttr("grafana_apps_folder_folder_v1.root.0", "spec.title", "Root 0"),
					terraformresource.TestCheckResourceAttr("grafana_apps_folder_folder_v1.root.19", "spec.title", "Root 19"),
					terraformresource.TestCheckResourceAttr("grafana_apps_folder_folder_v1.child.19", "spec.title", "Child 19"),
				),
			},
			{
				Config:   testAccFolderV1Many(randSuffix, 20),
				PlanOnly: true,
			},
		},
	})
}

func testAccFolderV1Many(randSuffix string, n int) string {
	return fmt.Sprintf(`
resource "grafana_apps_folder_folder_v1" "root" {
  count = %[2]d

  metadata {
    uid = "test-many-root-${count.index}-%[1]s"
  }

  spec {
    title = "Root ${count.index}"
  }
}

resource "grafana_apps_folder_folder_v1" "child" {
  count = %[2]d

  metadata {
    uid        = "test-many-child-${count.index}-%[1]s"
    folder_uid = grafana_apps_folder_folder_v1.root[count.index].metadata.uid
  }

  spec {
    title = "Child ${count.index}"
  }
}
`, randSuffix, n)
}
