package grafana_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/grafana/authlib/claims"
	"github.com/grafana/grafana-openapi-client-go/client/folders"
	"github.com/grafana/grafana-openapi-client-go/models"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common"
	"github.com/grafana/terraform-provider-grafana/v5/internal/testutils"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestAccFolderOwner(t *testing.T) {
	testutils.CheckFolderOwnerTestsEnabled(t)

	const owner = "grafana_folder_owner.security"
	uid := "tf-folder-owner-" + acctest.RandString(10)
	base := fmt.Sprintf(`
resource "grafana_folder" "security" {
  title = "%[1]s"
  uid   = "%[1]s"
}
resource "grafana_team" "blue" { name = "%[1]s-blue" }
resource "grafana_team" "red"  { name = "%[1]s-red" }
`, uid)
	config := func(team string) string {
		return base + fmt.Sprintf(`
resource "grafana_folder_owner" "security" {
  folder_uid = grafana_folder.security.uid
  team_uid   = grafana_team.%s.team_uid
}
`, team)
	}
	ctx := context.Background()
	client := testutils.Provider.Meta().(*common.Client)
	ns, diags := client.AppPlatformNamespace(ctx)
	require.False(t, diags.HasError(), "%v", diags)
	folderPath := fmt.Sprintf("/apis/folder.grafana.app/v1beta1/namespaces/%s/folders/%s", ns, uid)
	const receiptKey = "terraform.grafana.com/folder-owner-operation"
	var receipt string
	checkStoredOwner := func(want string) error {
		body, err := client.GrafanaGet(ctx, folderPath)
		if err != nil {
			return err
		}
		var folder struct {
			Metadata metav1.ObjectMeta `json:"metadata"`
		}
		if err := json.Unmarshal(body, &folder); err != nil {
			return err
		}
		receipt = folder.Metadata.Annotations[receiptKey]
		refs := folder.Metadata.OwnerReferences
		if want == "" {
			if receipt != "" {
				return fmt.Errorf("detached owner left an operation receipt")
			}
			if len(refs) != 0 {
				return fmt.Errorf("owner not detached: %+v", refs)
			}
			return nil // GET also proves the folder still exists
		}
		if len(refs) != 1 || refs[0].APIVersion != "iam.grafana.app/v0alpha1" || refs[0].Kind != "Team" || refs[0].Name != want || string(refs[0].UID) != want {
			return fmt.Errorf("expected team %s, got %+v", want, refs)
		}
		return nil
	}
	var checkedUID, redUID string
	checkOwner := func(team string) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			checkedUID = ""
			if team != "" {
				checkedUID = s.RootModule().Resources["grafana_team."+team].Primary.Attributes["team_uid"]
			}
			return checkStoredOwner(checkedUID)
		}
	}
	patchFolder := func(patch string) func() {
		return func() {
			req, err := http.NewRequestWithContext(ctx, http.MethodPatch, client.GrafanaSubpath(folderPath), strings.NewReader(patch))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json-patch+json")
			resp, err := client.GrafanaHTTPClient.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)
		}
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config("blue"), Check: checkOwner("blue")},
			{ResourceName: owner, ImportState: true, ImportStateVerify: true},
			{Config: strings.Replace(config("blue"), "  folder_uid", "  org_id = \"typo\"\n  folder_uid", 1), PlanOnly: true, ExpectError: regexp.MustCompile("Invalid organization ID")},
			{
				Config:      strings.Replace(config("blue"), "grafana_team.blue.team_uid", fmt.Sprintf("%q", uid+"-missing"), 1),
				ExpectError: regexp.MustCompile("no visible team with UID"),
			},
			// Check the actual folder after the failed apply, before Terraform can repair it.
			{Config: config("blue"), PlanOnly: true, PreConfig: func() {
				require.NotEmpty(t, checkedUID)
				require.NoError(t, checkStoredOwner(checkedUID))
			}},
			// A legacy folder title update must not discard the ownership metadata.
			{Config: strings.Replace(config("blue"), "title = \""+uid+"\"", "title = \""+uid+" renamed\"", 1), Check: checkOwner("blue")},
			{Config: config("red"), Check: resource.ComposeTestCheckFunc(checkOwner("red"), func(_ *terraform.State) error {
				if receipt == "" {
					return fmt.Errorf("reassignment did not persist its operation receipt")
				}
				return nil
			})},
			{Config: config("red"), PlanOnly: true, ExpectNonEmptyPlan: true, PreConfig: patchFolder(`[{"op":"remove","path":"/metadata/ownerReferences"}]`)},
			{Config: config("red"), Check: checkOwner("red")},
			// Keep the configured name but change the UID used by the folder header.
			{Config: config("red"), PlanOnly: true, ExpectNonEmptyPlan: true, PreConfig: patchFolder(`[{"op":"replace","path":"/metadata/ownerReferences/0/uid","value":"different-team"}]`)},
			{Config: config("red"), Check: checkOwner("red")},
			{
				Config: strings.Replace(config("red"), "  folder_uid", "  lifecycle { create_before_destroy = true }\n  folder_uid", 1),
				Taint:  []string{owner}, ExpectError: regexp.MustCompile("already has a team owner"),
			},
			{Config: base, PreConfig: func() { require.NoError(t, checkStoredOwner(checkedUID)) }, Check: checkOwner("")},
			// Change the owner outside Terraform just before it refreshes and destroys the attachment.
			{Config: config("blue"), Check: func(s *terraform.State) error {
				redUID = s.RootModule().Resources["grafana_team.red"].Primary.Attributes["team_uid"]
				return checkOwner("blue")(s)
			}},
			{Config: base, PreConfig: func() {
				patchFolder(fmt.Sprintf(`[{"op":"replace","path":"/metadata/ownerReferences/0/name","value":%q},{"op":"replace","path":"/metadata/ownerReferences/0/uid","value":%q}]`, redUID, redUID))()
			}, Check: checkOwner("red")},
			// Release the external owner's reference before the fixture team is deleted.
			{Config: base, PlanOnly: true, PreConfig: patchFolder(`[{"op":"remove","path":"/metadata/ownerReferences/0"}]`)},
		},
	})
}

func TestAccFolderOwner_nonDefaultOrgToken(t *testing.T) {
	testutils.CheckFolderOwnerTestsEnabled(t)
	t.Setenv("GRAFANA_ORG_ID", "") // exercise the provider default, not an explicit override
	org := orgScopedTest(t)
	name := "tf-folder-owner-" + acctest.RandString(10)
	config := fmt.Sprintf(`
resource "grafana_folder" "other" {
  title = %[1]q
  uid   = %[1]q
}
resource "grafana_team" "other" { name = %[1]q }
resource "grafana_folder_owner" "other" {
  org_id = grafana_folder.other.org_id
  folder_uid = grafana_folder.other.uid
  team_uid = grafana_team.other.team_uid
}`, name)
	withOrg := func(id int64) string {
		return strings.Replace(config, "= grafana_folder.other.org_id", fmt.Sprintf(`= "%d"`, id), 1)
	}
	var teamUID, version string
	checkOwner := func() {
		p := fmt.Sprintf("/apis/folder.grafana.app/v1beta1/namespaces/%s/folders/%s", claims.OrgNamespaceFormatter(org), name)
		body, err := testutils.Provider.Meta().(*common.Client).GrafanaGet(t.Context(), p)
		require.NoError(t, err)
		var folder struct {
			Metadata metav1.ObjectMeta `json:"metadata"`
		}
		require.NoError(t, json.Unmarshal(body, &folder))
		require.Len(t, folder.Metadata.OwnerReferences, 1)
		require.Equal(t, teamUID, string(folder.Metadata.OwnerReferences[0].UID))
		require.NotEmpty(t, folder.Metadata.ResourceVersion)
		if version == "" {
			version = folder.Metadata.ResourceVersion
		}
		require.Equal(t, version, folder.Metadata.ResourceVersion, "changing org aliases must not rewrite the folder")
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config, Check: func(s *terraform.State) error {
				teamUID = s.RootModule().Resources["grafana_team.other"].Primary.Attributes["team_uid"]
				checkOwner()
				return nil
			}},
			{ResourceName: "grafana_folder_owner.other", ImportState: true, ImportStateId: fmt.Sprintf("%d:%s", org, name), ImportStateVerify: true},
			{Config: config, PlanOnly: true, PreConfig: func() { t.Setenv("GRAFANA_ORG_ID", "0") }},
			// Changing between the token's actual org and its zero alias must not replace the attachment.
			{Config: withOrg(org)},
			{Config: withOrg(org + 1), PlanOnly: true, ExpectError: regexp.MustCompile("Cannot override organization")},
			{Config: config, PreConfig: checkOwner},
			{Config: config, PlanOnly: true, PreConfig: checkOwner},
		},
	})
}

func TestAccFolderOwner_switchToBasicAuth(t *testing.T) {
	testutils.CheckFolderOwnerTestsEnabled(t)
	basicAuth := os.Getenv("GRAFANA_AUTH")
	org := orgScopedTest(t)
	admin := grafanaTestClient().WithOrgID(org)
	name := "tf-folder-owner-" + acctest.RandString(10)
	// Keep the fixtures outside this Terraform state: switch credentials for
	// the attachment without also migrating a legacy folder or team resource.
	team, err := admin.Teams.CreateTeam(&models.CreateTeamCommand{Name: &name})
	require.NoError(t, err)
	t.Cleanup(func() { _, err := admin.Teams.DeleteTeamByID(fmt.Sprint(team.Payload.TeamID)); require.NoError(t, err) })
	_, err = admin.Folders.CreateFolder(&models.CreateFolderCommand{UID: name, Title: name})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := admin.Folders.DeleteFolder(folders.NewDeleteFolderParams().WithFolderUID(name))
		require.NoError(t, err)
	})
	config := func(orgID string) string {
		return fmt.Sprintf(`resource "grafana_folder_owner" "other" {
  folder_uid = %q
  team_uid = %q
  org_id = %q
}`, name, team.Payload.UID, orgID)
	}
	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config("0")},
			{Config: config(fmt.Sprint(org)), PlanOnly: true, PreConfig: func() { t.Setenv("GRAFANA_AUTH", basicAuth) }},
			{Config: config(fmt.Sprint(org)), Check: resource.TestCheckResourceAttr("grafana_folder_owner.other", "org_id", fmt.Sprint(org))},
		},
		CheckDestroy: func(_ *terraform.State) error {
			path := fmt.Sprintf("/apis/folder.grafana.app/v1beta1/namespaces/%s/folders/%s", claims.OrgNamespaceFormatter(org), name)
			body, err := testutils.Provider.Meta().(*common.Client).GrafanaGet(t.Context(), path)
			if err != nil {
				return err
			}
			var folder metav1.PartialObjectMetadata
			if err := json.Unmarshal(body, &folder); err != nil {
				return err
			}
			if len(folder.OwnerReferences) != 0 {
				return fmt.Errorf("owner not detached in org %d: %+v", org, folder.OwnerReferences)
			}
			return nil
		},
	})
}
