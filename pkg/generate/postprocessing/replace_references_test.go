package postprocessing

import (
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclwrite"
	tfjson "github.com/hashicorp/terraform-json"
	"github.com/stretchr/testify/require"
)

func TestReplaceReferences_nestedBlocks(t *testing.T) {
	plan := &tfjson.Plan{PlannedValues: &tfjson.StateValues{RootModule: &tfjson.StateModule{Resources: []*tfjson.StateResource{
		{Type: "grafana_contact_point", Name: "cp", AttributeValues: map[string]any{"name": "my-cp"}},
		{Type: "grafana_rule_group", Name: "rg", AttributeValues: map[string]any{
			"name": "my-cp",
			"rule": []any{
				map[string]any{"name": "first", "notification_settings": []any{}},
				map[string]any{"name": "second", "notification_settings": []any{map[string]any{"contact_point": "my-cp"}}},
			},
		}},
		// Plugin Framework single nested blocks are planned as objects, not lists.
		{Type: "grafana_apps_provisioning_connection_v0alpha1", Name: "conn", AttributeValues: map[string]any{
			"metadata": map[string]any{"uid": "my-conn"},
		}},
		{Type: "grafana_apps_provisioning_repository_v0alpha1", Name: "repo", AttributeValues: map[string]any{
			"spec": map[string]any{"connection": map[string]any{"name": "my-conn"}},
		}},
		{Type: "grafana_team", Name: "viewers", AttributeValues: map[string]any{"id": "1", "name": "viewers"}},
		{Type: "grafana_team", Name: "admins", AttributeValues: map[string]any{"id": "2", "name": "admins"}},
		// permissions is a set, so the plan may list its elements in a different order than the HCL blocks.
		{Type: "grafana_dashboard_permission", Name: "perm", AttributeValues: map[string]any{
			"dashboard_uid": "dash",
			"permissions": []any{
				map[string]any{"team_id": "2", "permission": "Admin", "user_id": "0"},
				map[string]any{"team_id": "1", "permission": "View", "user_id": "0"},
			},
		}},
		{Type: "grafana_mute_timing", Name: "weekend", AttributeValues: map[string]any{"name": "weekend"}},
		{Type: "grafana_notification_policy", Name: "np", AttributeValues: map[string]any{
			"group_by": []any{"..."},
			"policy": []any{map[string]any{
				"mute_timings":   []any{"weekend", "unknown"},
				"active_timings": []any{"unknown"},
			}},
		}},
	}}}}

	postprocessingTest(t, "testdata/replace-nested-references.tf", func(fpath string) {
		require.NoError(t, ReplaceReferences(fpath, plan, []string{
			// Top-level "name" must not match: only the nested path is a known reference.
			"grafana_rule_group.rule.notification_settings.contact_point=grafana_contact_point.name",
			"grafana_apps_provisioning_repository_v0alpha1.spec.connection.name=grafana_apps_provisioning_connection_v0alpha1.metadata.uid",
		}))
	})
}

// SDKv2 blocks with MaxItems: 1 are planned as single-element lists, which Terraform only lets you reference by index.
// Not a golden file: genreferences scans testdata and would add this made-up reference to knownReferences.
func TestFindReference_listBlockTarget(t *testing.T) {
	plannedResources := []*tfjson.StateResource{
		{Type: "grafana_list_block_target", Name: "target", AttributeValues: map[string]any{
			"block": []any{map[string]any{"uid": "my-uid"}},
		}},
	}
	ref := findReference("grafana_list_block_source", "target_uid", "my-uid",
		[]string{"grafana_list_block_source.target_uid=grafana_list_block_target.block.uid"}, plannedResources)
	require.Equal(t, "grafana_list_block_target.target.block[0].uid", string(hclwrite.TokensForTraversal(ref).Bytes()))
}

// Top-level list attributes such as `grafana_role_assignment.teams` go through the same element-by-element matching.
func TestReplaceReferences_topLevelList(t *testing.T) {
	plannedResources := []*tfjson.StateResource{
		{Type: "grafana_team", Name: "viewers", AttributeValues: map[string]any{"id": "1:5"}},
		{Type: "grafana_user", Name: "alice", AttributeValues: map[string]any{"id": "3"}},
	}
	refs := []string{"grafana_role_assignment.teams=grafana_team.id", "grafana_role_assignment.users=grafana_user.id"}

	for name, tc := range map[string]struct {
		values   map[string]any
		src, out string
	}{
		"matching elements become references": {
			values: map[string]any{"teams": []any{"1:5", "1:7"}},
			src:    `teams = ["1:5", "1:7"]`,
			out:    `teams = [grafana_team.viewers.id, "1:7"]`,
		},
		"no match leaves the list as is": {
			// The provider reads teams back without the org ID, so they don't equal grafana_team.id.
			values: map[string]any{"teams": []any{"5"}},
			src:    `teams = ["5"]`,
			out:    `teams = ["5"]`,
		},
		"number elements are left as is": {
			values: map[string]any{"users": []any{float64(3)}},
			src:    `users = [3]`,
			out:    `users = [3]`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			file, diags := hclwrite.ParseConfig([]byte(tc.src+"\n"), "", hcl.InitialPos)
			require.False(t, diags.HasErrors(), diags.Error())
			replaceReferencesInBody(file.Body(), "grafana_role_assignment", "", tc.values, refs, plannedResources)
			require.Equal(t, tc.out+"\n", string(hclwrite.Format(file.Bytes())))
		})
	}
}

// grafana_team.id is "<orgID>:<teamID>", but permissions read team_id back as the bare team ID, which is grafana_team.team_id.
func TestReplaceReferences_permissionTeamID(t *testing.T) {
	plannedResources := []*tfjson.StateResource{
		{Type: "grafana_team", Name: "admins", AttributeValues: map[string]any{"id": "1:2", "team_id": float64(2)}},
	}
	values := map[string]any{"permissions": []any{map[string]any{"team_id": "2", "permission": "Admin", "user_id": "0"}}}
	src := "permissions {\n  team_id    = \"2\"\n  permission = \"Admin\"\n}\n"

	file, diags := hclwrite.ParseConfig([]byte(src), "", hcl.InitialPos)
	require.False(t, diags.HasErrors(), diags.Error())
	// Same extra reference as pkg/generate/grafana.go passes to ReplaceReferences.
	refs := append([]string{"*.permissions.team_id=grafana_team.team_id"}, knownReferences...)
	replaceReferencesInBody(file.Body(), "grafana_dashboard_permission", "", values, refs, plannedResources)
	require.Equal(t, "permissions {\n  team_id    = grafana_team.admins.team_id\n  permission = \"Admin\"\n}\n", string(hclwrite.Format(file.Bytes())))
}
