package grafana

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"

	goapi "github.com/grafana/grafana-openapi-client-go/client"
	"github.com/grafana/grafana-openapi-client-go/client/teams"
	"github.com/grafana/grafana-openapi-client-go/models"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type TeamMember struct {
	ID         int64
	Email      string
	Permission models.PermissionType
}

type MemberChange struct {
	Type   ChangeMemberType
	Member TeamMember
}

type ChangeMemberType int8

const (
	AddMember ChangeMemberType = iota
	RemoveMember
	UpdateMemberPermission

	teamMemberPermissionMember models.PermissionType = 0
	teamMemberPermissionAdmin  models.PermissionType = 4

	// defaultIgnoreExternallySyncedMembers matches the schema Default for ignore_externally_synced_members.
	// Used in Read() to handle null state after SDKv2 → Framework migration.
	defaultIgnoreExternallySyncedMembers = true

	// teamAdminsConfiguredPrivateKey records whether the admins attribute was
	// explicitly set in configuration on the last apply. Used by ModifyPlan to
	// distinguish intentional demotion (omit admins while listing the user under
	// members) from preserving administrators discovered outside Terraform.
	teamAdminsConfiguredPrivateKey = "admins_configured"
)

var (
	_ resource.Resource                = &teamResource{}
	_ resource.ResourceWithConfigure   = &teamResource{}
	_ resource.ResourceWithImportState = &teamResource{}
	_ resource.ResourceWithModifyPlan  = &teamResource{}

	resourceTeamName = "grafana_team"
	resourceTeamID   = orgResourceIDInt("id")
)

// membershipSetUseStateWhenUnconfigured returns a plan modifier for a
// membership attribute that preserves the prior state value when the
// attribute is not set in config.
//
// This prevents accidental mass-removal of team members when a user manages a
// team without specifying the membership attributes (e.g., memberships are
// managed by an external system like Okta team sync or SCIM).
//
// Behavior:
//   - Config sets the attribute (even to []): use the config value.
//   - Config omits the attribute, no prior state (create): default to empty set.
//   - Config omits the attribute, has prior state (update): preserve prior state.
func membershipSetUseStateWhenUnconfigured() planmodifier.Set {
	return &membershipSetPreserveStatePlanModifier{}
}

type membershipSetPreserveStatePlanModifier struct{}

func (m *membershipSetPreserveStatePlanModifier) Description(_ context.Context) string {
	return "Preserves the prior state value when the membership set is not configured, preventing accidental removal of externally managed team members."
}

func (m *membershipSetPreserveStatePlanModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m *membershipSetPreserveStatePlanModifier) PlanModifySet(_ context.Context, req planmodifier.SetRequest, resp *planmodifier.SetResponse) {
	// If the attribute is explicitly set in config, let the framework handle it.
	if !req.ConfigValue.IsNull() {
		return
	}

	// Config is null (attribute not in user's .tf file).
	if req.StateValue.IsNull() || req.StateValue.IsUnknown() {
		// Create path: no prior state. Default to empty set so a new team
		// starts with zero members (matching prior SDKv2 behavior).
		resp.PlanValue = types.SetValueMust(types.StringType, []attr.Value{})
		return
	}

	// Update path: prior state exists. Preserve it so that members managed
	// outside of Terraform (Okta, SCIM, team sync, UI) are not removed.
	resp.PlanValue = req.StateValue
}

func removeAdminsFromMembers(members, admins []string) ([]string, []string) {
	adminEmails := make(map[string]struct{}, len(admins))
	for _, email := range admins {
		adminEmails[email] = struct{}{}
	}

	filtered := make([]string, 0, len(members))
	ignored := make([]string, 0)
	for _, email := range members {
		if _, isAdmin := adminEmails[email]; isAdmin {
			ignored = append(ignored, email)
			continue
		}
		filtered = append(filtered, email)
	}
	return filtered, ignored
}

// removeMembersFromAdmins drops administrators that are also listed as ordinary
// members, returning the remaining admins and the demoted emails.
func removeMembersFromAdmins(members, admins []string) (filteredAdmins, demoted []string) {
	memberEmails := make(map[string]struct{}, len(members))
	for _, email := range members {
		memberEmails[email] = struct{}{}
	}

	filteredAdmins = make([]string, 0, len(admins))
	for _, email := range admins {
		if _, isMember := memberEmails[email]; isMember {
			demoted = append(demoted, email)
			continue
		}
		filteredAdmins = append(filteredAdmins, email)
	}
	return filteredAdmins, demoted
}

type privateStateGetter interface {
	GetKey(context.Context, string) ([]byte, diag.Diagnostics)
}

type privateStateSetter interface {
	SetKey(context.Context, string, []byte) diag.Diagnostics
}

func teamAdminsConfiguredFromPrivate(ctx context.Context, private privateStateGetter) (bool, diag.Diagnostics) {
	if private == nil {
		return false, nil
	}
	raw, diags := private.GetKey(ctx, teamAdminsConfiguredPrivateKey)
	if diags.HasError() || raw == nil {
		return false, diags
	}
	var configured bool
	if err := json.Unmarshal(raw, &configured); err != nil {
		diags.AddError("Failed to read team private state", fmt.Sprintf("Could not decode %s: %s", teamAdminsConfiguredPrivateKey, err))
		return false, diags
	}
	return configured, diags
}

func setTeamAdminsConfiguredPrivate(ctx context.Context, private privateStateSetter, configured bool) diag.Diagnostics {
	if private == nil {
		return nil
	}
	raw, err := json.Marshal(configured)
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("Failed to write team private state", fmt.Sprintf("Could not encode %s: %s", teamAdminsConfiguredPrivateKey, err))
		return diags
	}
	return private.SetKey(ctx, teamAdminsConfiguredPrivateKey, raw)
}

func makeResourceTeam() *common.Resource {
	return common.NewResource(
		common.CategoryGrafanaOSS,
		resourceTeamName,
		resourceTeamID,
		&teamResource{},
	).
		WithLister(listerFunctionOrgResource(listTeams)).
		WithPreferredResourceNameField("name")
}

type resourceTeamPreferencesModel struct {
	Theme            types.String `tfsdk:"theme"`
	HomeDashboardUID types.String `tfsdk:"home_dashboard_uid"`
	Timezone         types.String `tfsdk:"timezone"`
	WeekStart        types.String `tfsdk:"week_start"`
}

type resourceTeamSyncModel struct {
	Groups types.Set `tfsdk:"groups"`
}

type resourceTeamModel struct {
	ID                            types.String                   `tfsdk:"id"`
	OrgID                         types.String                   `tfsdk:"org_id"`
	TeamID                        types.Int64                    `tfsdk:"team_id"`
	TeamUID                       types.String                   `tfsdk:"team_uid"`
	Name                          types.String                   `tfsdk:"name"`
	Email                         types.String                   `tfsdk:"email"`
	Members                       types.Set                      `tfsdk:"members"`
	Admins                        types.Set                      `tfsdk:"admins"`
	IgnoreExternallySyncedMembers types.Bool                     `tfsdk:"ignore_externally_synced_members"`
	Preferences                   []resourceTeamPreferencesModel `tfsdk:"preferences"`
	TeamSync                      []resourceTeamSyncModel        `tfsdk:"team_sync"`
}

type teamResource struct {
	basePluginFrameworkResource
}

// ModifyPlan reconciles omitted admins with an overlapping members configuration.
//
// When admins was previously Terraform-managed and is omitted while a former
// admin is listed under members, demote that user. Otherwise give an
// administrator discovered outside Terraform precedence over a legacy members
// configuration, preserving the administrator permission while keeping the
// planned membership sets disjoint, and warn that the user will become a
// member in the next major version.
func (r *teamResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}

	var configData resourceTeamModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &configData)...)
	if resp.Diagnostics.HasError() || !configData.Admins.IsNull() {
		// An explicitly configured admins set, including an empty set, owns admin
		// permissions and should be reconciled normally.
		return
	}

	var planData resourceTeamModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &planData)...)
	if resp.Diagnostics.HasError() || planData.Members.IsNull() || planData.Members.IsUnknown() || planData.Admins.IsNull() || planData.Admins.IsUnknown() {
		return
	}

	planMembers, planAdmins, diags := decodeTeamMemberships(ctx, planData)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	adminsConfigured, privateDiags := teamAdminsConfiguredFromPrivate(ctx, req.Private)
	resp.Diagnostics.Append(privateDiags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if adminsConfigured && !configData.Members.IsNull() {
		newAdmins, demoted := removeMembersFromAdmins(planMembers, planAdmins)
		if len(demoted) == 0 {
			return
		}
		adminSet, setDiags := types.SetValueFrom(ctx, types.StringType, newAdmins)
		resp.Diagnostics.Append(setDiags...)
		if resp.Diagnostics.HasError() {
			return
		}
		planData.Admins = adminSet
		resp.Diagnostics.Append(resp.Plan.Set(ctx, &planData)...)
		return
	}

	planMembers, ignoredAdmins := removeAdminsFromMembers(planMembers, planAdmins)
	if len(ignoredAdmins) == 0 {
		return
	}

	resp.Diagnostics.AddWarning(
		"Team members ignored because they are already administrators",
		fmt.Sprintf(
			"The following users were ignored because they are already team administrators: %s. These users will be set to members in the next major version of the Terraform provider.",
			strings.Join(ignoredAdmins, ", "),
		),
	)

	memberSet, diags := types.SetValueFrom(ctx, types.StringType, planMembers)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	planData.Members = memberSet
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &planData)...)
}

func (r *teamResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = resourceTeamName
}

func (r *teamResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: `
* [Official documentation](https://grafana.com/docs/grafana/latest/administration/team-management/)
* [HTTP API](https://grafana.com/docs/grafana/latest/developer-resources/api-reference/http-api/api-legacy/team/)
`,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"org_id": pluginFrameworkOrgIDAttribute(),
			"team_id": schema.Int64Attribute{
				Computed:    true,
				Description: "The team id assigned to this team by Grafana.",
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.UseStateForUnknown(),
				},
			},
			"team_uid": schema.StringAttribute{
				Computed:    true,
				Description: "The team uid assigned to this team by Grafana.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Required:    true,
				Description: "The display name for the Grafana team created.",
			},
			"email": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Description: "An email address for the team.",
			},
			"members": schema.SetAttribute{
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				Description: "A set of email addresses corresponding to users who should be given ordinary membership to the team. Use `admins` to grant team administrator rights. Note: users specified here must already exist in Grafana.",
				PlanModifiers: []planmodifier.Set{
					membershipSetUseStateWhenUnconfigured(),
				},
			},
			"admins": schema.SetAttribute{
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				Description: "A set of email addresses corresponding to users who should be given administrator membership to the team. Note: users specified here must already exist in Grafana. When omitted after being set, users moved into `members` are demoted; administrators only present in state (for example from the UI) are preserved until `admins` is set explicitly, including to `[]`.",
				PlanModifiers: []planmodifier.Set{
					membershipSetUseStateWhenUnconfigured(),
				},
			},
			"ignore_externally_synced_members": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(true),
				Description: "Ignores team members that have been added to team by " +
					"[Team Sync](https://grafana.com/docs/grafana/latest/setup-grafana/configure-security/configure-team-sync/). " +
					"Team Sync can be provisioned using [grafana_team_external_group resource](https://registry.terraform.io/providers/grafana/grafana/latest/docs/resources/team_external_group).",
			},
		},
		// preferences and team_sync use Blocks (not Attributes) to keep the block syntax of the SDKv2 resource.
		Blocks: map[string]schema.Block{
			"preferences": schema.ListNestedBlock{
				Validators: []validator.List{
					listvalidator.SizeAtMost(1),
				},
				NestedObject: schema.NestedBlockObject{
					Attributes: map[string]schema.Attribute{
						"theme": schema.StringAttribute{
							Optional:    true,
							Computed:    true,
							Default:     stringdefault.StaticString(""),
							Description: "The default theme for this team. Available themes are `light`, `dark`, `system`, or an empty string for the default theme.",
							Validators:  []validator.String{stringvalidator.OneOf("light", "dark", "system", "")},
						},
						"home_dashboard_uid": schema.StringAttribute{
							Optional:    true,
							Computed:    true,
							Default:     stringdefault.StaticString(""),
							Description: "The UID of the dashboard to display when a team member logs in.",
						},
						"timezone": schema.StringAttribute{
							Optional:    true,
							Computed:    true,
							Default:     stringdefault.StaticString(""),
							Description: "The default timezone for this team. Available values are `utc`, `browser`, or an empty string for the default.",
							Validators:  []validator.String{stringvalidator.OneOf("utc", "browser", "")},
						},
						"week_start": schema.StringAttribute{
							Optional:    true,
							Computed:    true,
							Default:     stringdefault.StaticString(""),
							Description: "The default week start day for this team. Available values are `sunday`, `monday`, `saturday`, or an empty string for the default.",
							Validators:  []validator.String{stringvalidator.OneOf("sunday", "monday", "saturday", "")},
						},
					},
				},
			},
			"team_sync": schema.ListNestedBlock{
				MarkdownDescription: "Sync external auth provider groups with this Grafana team. Only available in Grafana Enterprise.\n" +
					"* [Official documentation](https://grafana.com/docs/grafana/latest/setup-grafana/configure-security/configure-team-sync/)\n" +
					"* [HTTP API](https://grafana.com/docs/grafana/latest/developer-resources/api-reference/http-api/api-legacy/team_sync/)",
				Validators: []validator.List{
					listvalidator.SizeAtMost(1),
				},
				NestedObject: schema.NestedBlockObject{
					Attributes: map[string]schema.Attribute{
						"groups": schema.SetAttribute{
							Optional:    true,
							ElementType: types.StringType,
						},
					},
				},
			},
		},
	}
}

func (r *teamResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data resourceTeamModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var configData resourceTeamModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &configData)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if orgIDStr := data.OrgID.ValueString(); orgIDStr != "" && orgIDStr != "0" && r.config.APIKey != "" {
		resp.Diagnostics.AddError("Invalid configuration", "org_id is only supported with basic auth. API keys are already org-scoped")
		return
	}

	client, orgID, err := r.clientFromNewOrgResource(data.OrgID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Failed to get client", err.Error())
		return
	}

	// Optional+Computed membership sets may be unknown on first create.
	planMembers, planAdmins, membershipDiags := decodeTeamMemberships(ctx, data)
	resp.Diagnostics.Append(membershipDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if _, err := teamMembershipMap(planMembers, planAdmins); err != nil {
		resp.Diagnostics.AddError("Invalid team memberships", err.Error())
		return
	}

	createResp, err := client.Teams.CreateTeam(&models.CreateTeamCommand{
		Name:  common.Ref(data.Name.ValueString()),
		Email: data.Email.ValueString(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Failed to create team", err.Error())
		return
	}
	teamID := createResp.GetPayload().TeamID
	teamIDStr := strconv.FormatInt(teamID, 10)

	data.ID = types.StringValue(MakeOrgResourceID(orgID, strconv.FormatInt(teamID, 10)))
	data.TeamID = types.Int64Value(teamID)

	// Apply memberships.
	if err := applyTeamMemberships(client, teamID, nil, nil, planMembers, planAdmins); err != nil {
		resp.Diagnostics.AddError("Failed to update team memberships", err.Error())
		return
	}

	// Apply preferences
	if len(data.Preferences) > 0 {
		p := data.Preferences[0]
		if _, err := client.Teams.UpdateTeamPreferences(teamIDStr, &models.UpdatePrefsCmd{
			Theme:            p.Theme.ValueString(),
			HomeDashboardUID: p.HomeDashboardUID.ValueString(),
			Timezone:         p.Timezone.ValueString(),
			WeekStart:        p.WeekStart.ValueString(),
		}); err != nil {
			resp.Diagnostics.AddError("Failed to update team preferences", err.Error())
			return
		}
	}

	// Apply team sync groups
	if len(data.TeamSync) > 0 {
		var planGroups []string
		if !data.TeamSync[0].Groups.IsNull() && !data.TeamSync[0].Groups.IsUnknown() {
			resp.Diagnostics.Append(data.TeamSync[0].Groups.ElementsAs(ctx, &planGroups, false)...)
			if resp.Diagnostics.HasError() {
				return
			}
		}
		if err := applyTeamExternalGroup(client, teamID, planGroups, nil); err != nil {
			resp.Diagnostics.AddError("Failed to update team sync groups", err.Error())
			return
		}
	}

	readData, diags := r.read(ctx, data.ID.ValueString(), data.IgnoreExternallySyncedMembers.ValueBool(), len(data.TeamSync) > 0, append(append([]string{}, planMembers...), planAdmins...))
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if configData.Members.IsNull() {
		readData.Members = data.Members
	}

	if configData.Admins.IsNull() {
		readData.Admins = data.Admins
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, readData)...)
	resp.Diagnostics.Append(setTeamAdminsConfiguredPrivate(ctx, resp.Private, !configData.Admins.IsNull())...)
}

func (r *teamResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data resourceTeamModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Default to true when state is null (e.g. after SDKv2 → Framework migration
	// or for resources created before this attribute existed). This matches the
	// behavior of the old SDKv2 DiffSuppressFunc which suppressed diffs when
	// old="" and new="true".
	ignoreExternallySynced := data.IgnoreExternallySyncedMembers.ValueBool()
	if data.IgnoreExternallySyncedMembers.IsNull() || data.IgnoreExternallySyncedMembers.IsUnknown() {
		ignoreExternallySynced = defaultIgnoreExternallySyncedMembers
	}

	stateMembers, stateAdmins, membershipDiags := decodeTeamMemberships(ctx, data)
	resp.Diagnostics.Append(membershipDiags...)
	if resp.Diagnostics.HasError() {
		return
	}

	readData, diags := r.read(ctx, data.ID.ValueString(), ignoreExternallySynced, len(data.TeamSync) > 0, append(append([]string{}, stateMembers...), stateAdmins...))
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if readData == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, readData)...)
}

func (r *teamResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var planData resourceTeamModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &planData)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var stateData resourceTeamModel
	resp.Diagnostics.Append(req.State.Get(ctx, &stateData)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var configData resourceTeamModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &configData)...)
	if resp.Diagnostics.HasError() {
		return
	}

	client, _, split, err := r.clientFromExistingOrgResource(resourceTeamID, planData.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Failed to parse resource ID", err.Error())
		return
	}
	teamID := split[0].(int64)
	teamIDStr := strconv.FormatInt(teamID, 10)

	// Read and validate memberships before making any API changes.
	stateMembers, stateAdmins, stateMembershipDiags := decodeTeamMemberships(ctx, stateData)
	planMembers, planAdmins, planMembershipDiags := decodeTeamMemberships(ctx, planData)
	resp.Diagnostics.Append(stateMembershipDiags...)
	resp.Diagnostics.Append(planMembershipDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if _, err := teamMembershipMap(planMembers, planAdmins); err != nil {
		resp.Diagnostics.AddError("Invalid team memberships", err.Error())
		return
	}

	// Update name/email
	if _, err := client.Teams.UpdateTeam(teamIDStr, &models.UpdateTeamCommand{
		Name:  planData.Name.ValueString(),
		Email: planData.Email.ValueString(),
	}); err != nil {
		resp.Diagnostics.AddError("Failed to update team", err.Error())
		return
	}

	// Update memberships, including permission changes.
	if err := applyTeamMemberships(client, teamID, stateMembers, stateAdmins, planMembers, planAdmins); err != nil {
		resp.Diagnostics.AddError("Failed to update team memberships", err.Error())
		return
	}

	// Update preferences
	if len(planData.Preferences) > 0 {
		p := planData.Preferences[0]
		if _, err := client.Teams.UpdateTeamPreferences(teamIDStr, &models.UpdatePrefsCmd{
			Theme:            p.Theme.ValueString(),
			HomeDashboardUID: p.HomeDashboardUID.ValueString(),
			Timezone:         p.Timezone.ValueString(),
			WeekStart:        p.WeekStart.ValueString(),
		}); err != nil {
			resp.Diagnostics.AddError("Failed to update team preferences", err.Error())
			return
		}
	} else if len(stateData.Preferences) > 0 {
		// Preferences block was removed; reset to defaults.
		if _, err := client.Teams.UpdateTeamPreferences(teamIDStr, &models.UpdatePrefsCmd{}); err != nil {
			resp.Diagnostics.AddError("Failed to reset team preferences", err.Error())
			return
		}
	}

	// Update team sync: diff state vs plan groups
	var stateGroups, planGroups []string
	if len(stateData.TeamSync) > 0 && !stateData.TeamSync[0].Groups.IsNull() && !stateData.TeamSync[0].Groups.IsUnknown() {
		resp.Diagnostics.Append(stateData.TeamSync[0].Groups.ElementsAs(ctx, &stateGroups, false)...)
	}
	if len(planData.TeamSync) > 0 && !planData.TeamSync[0].Groups.IsNull() && !planData.TeamSync[0].Groups.IsUnknown() {
		resp.Diagnostics.Append(planData.TeamSync[0].Groups.ElementsAs(ctx, &planGroups, false)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	if len(planData.TeamSync) > 0 || len(stateData.TeamSync) > 0 {
		add, remove := teamSyncGroupDiff(stateGroups, planGroups)
		if err := applyTeamExternalGroup(client, teamID, add, remove); err != nil {
			resp.Diagnostics.AddError("Failed to update team sync groups", err.Error())
			return
		}
	}

	// When either membership set is not in config, its plan modifier preserved
	// state read with the old ignore value. Use that value for the final read so
	// both returned membership sets match the plan.
	// On the next Read() (refresh), the new ignore value will take effect and
	// silently update the member list in state.
	readIgnore := planData.IgnoreExternallySyncedMembers.ValueBool()
	if configData.Members.IsNull() || configData.Admins.IsNull() {
		readIgnore = stateData.IgnoreExternallySyncedMembers.ValueBool()
		if stateData.IgnoreExternallySyncedMembers.IsNull() || stateData.IgnoreExternallySyncedMembers.IsUnknown() {
			readIgnore = defaultIgnoreExternallySyncedMembers
		}
	}

	readData, diags := r.read(ctx, planData.ID.ValueString(), readIgnore, len(planData.TeamSync) > 0, append(append([]string{}, planMembers...), planAdmins...))
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Override ignore to the plan value so state reflects the desired config.
	readData.IgnoreExternallySyncedMembers = planData.IgnoreExternallySyncedMembers
	resp.Diagnostics.Append(resp.State.Set(ctx, readData)...)
	resp.Diagnostics.Append(setTeamAdminsConfiguredPrivate(ctx, resp.Private, !configData.Admins.IsNull())...)
}

func (r *teamResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data resourceTeamModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	client, _, split, err := r.clientFromExistingOrgResource(resourceTeamID, data.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Failed to parse resource ID", err.Error())
		return
	}
	teamIDStr := strconv.FormatInt(split[0].(int64), 10)

	_, err = client.Teams.DeleteTeamByID(teamIDStr)
	if err != nil && !common.IsNotFoundError(err) {
		resp.Diagnostics.AddError("Failed to delete team", err.Error())
	}
}

func (r *teamResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	// Import without reading team sync (Enterprise-only; safe to omit for OSS import).
	readData, diags := r.read(ctx, req.ID, true, false, nil)
	resp.Diagnostics = diags
	if resp.Diagnostics.HasError() {
		return
	}
	if readData == nil {
		resp.Diagnostics.AddError("Resource not found", "Team not found during import")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, readData)...)
	// Imported administrators were not configured via Terraform's admins attribute.
	resp.Diagnostics.Append(setTeamAdminsConfiguredPrivate(ctx, resp.Private, false)...)
}

// read fetches the team. Members listed in configured are never filtered out,
// even if they are the account Terraform authenticates as.
func (r *teamResource) read(ctx context.Context, id string, ignoreExternallySynced bool, readTeamSync bool, configured []string) (*resourceTeamModel, diag.Diagnostics) {
	var diags diag.Diagnostics

	client, _, split, err := r.clientFromExistingOrgResource(resourceTeamID, id)
	if err != nil {
		diags.AddError("Failed to parse resource ID", err.Error())
		return nil, diags
	}
	teamID := split[0].(int64)
	teamIDStr := strconv.FormatInt(teamID, 10)

	team, err := getTeamByID(client, teamID)
	if err != nil {
		if common.IsNotFoundError(err) {
			return nil, diags
		}
		diags.AddError("Failed to read team", err.Error())
		return nil, diags
	}

	emailVal := types.StringValue(team.Email)

	data := &resourceTeamModel{
		ID:                            types.StringValue(MakeOrgResourceID(*team.OrgID, strconv.FormatInt(teamID, 10))),
		OrgID:                         types.StringValue(strconv.FormatInt(*team.OrgID, 10)),
		TeamID:                        types.Int64Value(teamID),
		TeamUID:                       types.StringValue(*team.UID),
		Name:                          types.StringValue(*team.Name),
		Email:                         emailVal,
		IgnoreExternallySyncedMembers: types.BoolValue(ignoreExternallySynced),
	}

	// Preferences
	prefsResp, err := client.Teams.GetTeamPreferences(teamIDStr)
	if err != nil {
		diags.AddError("Failed to read team preferences", err.Error())
		return nil, diags
	}
	prefs := prefsResp.GetPayload()
	if prefs.Theme != "" || prefs.Timezone != "" || prefs.HomeDashboardUID != "" || prefs.WeekStart != "" {
		data.Preferences = []resourceTeamPreferencesModel{{
			Theme:            types.StringValue(prefs.Theme),
			HomeDashboardUID: types.StringValue(prefs.HomeDashboardUID),
			Timezone:         types.StringValue(prefs.Timezone),
			WeekStart:        types.StringValue(prefs.WeekStart),
		}}
	}

	// Team sync (Enterprise-only; caller controls whether to attempt)
	if readTeamSync {
		syncResp, err := client.SyncTeamGroups.GetTeamGroupsAPI(strconv.FormatInt(teamID, 10))
		if err != nil {
			diags.AddError("Failed to read team sync groups", err.Error())
			return nil, diags
		}
		groupStrs := make([]string, 0, len(syncResp.GetPayload()))
		for _, g := range syncResp.GetPayload() {
			groupStrs = append(groupStrs, g.GroupID)
		}
		groupSet, setDiags := types.SetValueFrom(ctx, types.StringType, groupStrs)
		diags.Append(setDiags...)
		if diags.HasError() {
			return nil, diags
		}
		data.TeamSync = []resourceTeamSyncModel{{Groups: groupSet}}
	}

	// Members
	membersResp, err := client.Teams.GetTeamMembers(teamIDStr)
	if err != nil {
		diags.AddError("Failed to read team members", err.Error())
		return nil, diags
	}
	// Grafana adds the user that creates a team as a member of it. Ignore that
	// account like admin@localhost, unless the configuration lists it.
	selfEmail := signedInUserEmail(client)
	configuredSet := make(map[string]struct{}, len(configured))
	for _, email := range configured {
		configuredSet[email] = struct{}{}
	}
	memberSlice := []string{}
	adminSlice := []string{}
	for _, m := range membersResp.GetPayload() {
		if m.Email == "admin@localhost" {
			continue
		}
		if _, ok := configuredSet[m.Email]; !ok && selfEmail != "" && m.Email == selfEmail {
			continue
		}
		if ignoreExternallySynced && len(m.Labels) > 0 {
			continue
		}
		if m.Permission == teamMemberPermissionAdmin {
			adminSlice = append(adminSlice, m.Email)
		} else {
			memberSlice = append(memberSlice, m.Email)
		}
	}
	memberSet, setDiags := types.SetValueFrom(ctx, types.StringType, memberSlice)
	diags.Append(setDiags...)
	if diags.HasError() {
		return nil, diags
	}
	data.Members = memberSet
	adminSet, setDiags := types.SetValueFrom(ctx, types.StringType, adminSlice)
	diags.Append(setDiags...)
	if diags.HasError() {
		return nil, diags
	}
	data.Admins = adminSet

	return data, diags
}

// signedInUserEmail returns the email of the user the client authenticates as,
// or an empty string if it cannot be determined (e.g. service accounts or API keys).
func signedInUserEmail(client *goapi.GrafanaHTTPAPI) string {
	resp, err := client.SignedInUser.GetSignedInUser()
	if err != nil || resp.GetPayload() == nil {
		return ""
	}
	return resp.GetPayload().Email
}

// applyTeamMemberships computes and applies membership additions, removals,
// promotions, and demotions.
func applyTeamMemberships(client *goapi.GrafanaHTTPAPI, teamID int64, stateMembers, stateAdmins, planMembers, planAdmins []string) error {
	stateMap, err := teamMembershipMap(stateMembers, stateAdmins)
	if err != nil {
		return err
	}
	planMap, err := teamMembershipMap(planMembers, planAdmins)
	if err != nil {
		return err
	}
	changes := memberChanges(stateMap, planMap)
	changes, err = addMemberIdsToChanges(client, changes)
	if err != nil {
		return err
	}
	return applyMemberChanges(client, teamID, changes)
}

// decodeTeamMemberships converts known membership sets from a resource model.
// Optional+Computed membership sets can be null or unknown when omitted.
func decodeTeamMemberships(ctx context.Context, data resourceTeamModel) (members, admins []string, diags diag.Diagnostics) {
	if !data.Members.IsNull() && !data.Members.IsUnknown() {
		diags.Append(data.Members.ElementsAs(ctx, &members, false)...)
	}
	if !data.Admins.IsNull() && !data.Admins.IsUnknown() {
		diags.Append(data.Admins.ElementsAs(ctx, &admins, false)...)
	}
	return members, admins, diags
}

func teamMembershipMap(members, admins []string) (map[string]TeamMember, error) {
	memberships := make(map[string]TeamMember, len(members)+len(admins))
	for _, email := range members {
		memberships[email] = TeamMember{Email: email, Permission: teamMemberPermissionMember}
	}
	for _, email := range admins {
		if _, exists := memberships[email]; exists {
			return nil, fmt.Errorf("user %s cannot be configured as both a team member and a team admin", email)
		}
		memberships[email] = TeamMember{Email: email, Permission: teamMemberPermissionAdmin}
	}
	return memberships, nil
}

// teamSyncGroupDiff returns which groups to add and which to remove.
func teamSyncGroupDiff(current, desired []string) (add, remove []string) {
	currentSet := make(map[string]bool, len(current))
	for _, g := range current {
		currentSet[g] = true
	}
	desiredSet := make(map[string]bool, len(desired))
	for _, g := range desired {
		desiredSet[g] = true
	}
	for _, g := range desired {
		if !currentSet[g] {
			add = append(add, g)
		}
	}
	for _, g := range current {
		if !desiredSet[g] {
			remove = append(remove, g)
		}
	}
	return
}

func listTeams(ctx context.Context, client *goapi.GrafanaHTTPAPI, orgID int64) ([]string, error) {
	var ids []string
	var page int64 = 1
	for {
		params := teams.NewSearchTeamsParams().WithPage(&page)
		resp, err := client.Teams.SearchTeams(params)
		if err != nil {
			return nil, err
		}

		for _, team := range resp.Payload.Teams {
			ids = append(ids, MakeOrgResourceID(orgID, strconv.FormatInt(*team.ID, 10)))
		}

		if resp.Payload.TotalCount <= int64(len(ids)) {
			break
		}

		page++
	}

	return ids, nil
}

func memberChanges(stateMembers, configMembers map[string]TeamMember) []MemberChange {
	var changes []MemberChange
	for _, user := range configMembers {
		stateUser, ok := stateMembers[user.Email]
		if !ok {
			changes = append(changes, MemberChange{AddMember, user})
			if user.Permission == teamMemberPermissionAdmin {
				changes = append(changes, MemberChange{UpdateMemberPermission, user})
			}
		} else if stateUser.Permission != user.Permission {
			changes = append(changes, MemberChange{UpdateMemberPermission, user})
		}
	}
	for _, user := range stateMembers {
		if _, ok := configMembers[user.Email]; !ok {
			changes = append(changes, MemberChange{RemoveMember, user})
		}
	}
	return changes
}

func addMemberIdsToChanges(client *goapi.GrafanaHTTPAPI, changes []MemberChange) ([]MemberChange, error) {
	if len(changes) == 0 {
		return changes, nil
	}

	resp, err := client.Org.GetOrgUsersForCurrentOrg(nil)
	if err != nil {
		return nil, err
	}
	gUserMap := make(map[string]int64, len(resp.GetPayload()))
	for _, u := range resp.GetPayload() {
		gUserMap[u.Email] = u.UserID
	}

	var output []MemberChange
	for _, change := range changes {
		id, ok := gUserMap[change.Member.Email]
		if !ok {
			if change.Type != RemoveMember {
				return nil, fmt.Errorf("error updating user %s: user does not exist in Grafana", change.Member.Email)
			}
			log.Printf("[DEBUG] Skipping removal of user %s. User does not exist in Grafana", change.Member.Email)
			continue
		}
		change.Member.ID = id
		output = append(output, change)
	}
	return output, nil
}

func applyMemberChanges(client *goapi.GrafanaHTTPAPI, teamID int64, changes []MemberChange) error {
	for _, change := range changes {
		u := change.Member
		var err error
		switch change.Type {
		case AddMember:
			_, err = client.Teams.AddTeamMember(strconv.FormatInt(teamID, 10), &models.AddTeamMemberCommand{UserID: &u.ID})
		case RemoveMember:
			_, err = client.Teams.RemoveTeamMember(u.ID, strconv.FormatInt(teamID, 10))
		case UpdateMemberPermission:
			params := teams.NewUpdateTeamMemberParams().
				WithTeamID(strconv.FormatInt(teamID, 10)).
				WithUserID(u.ID).
				WithBody(&models.UpdateTeamMemberCommand{Permission: u.Permission})
			_, err = client.Teams.UpdateTeamMember(params)
		}
		if err != nil {
			return fmt.Errorf("error updating team membership for %s: %w", u.Email, err)
		}
	}
	return nil
}

func getTeamByID(client *goapi.GrafanaHTTPAPI, teamID int64) (*models.TeamDTO, error) {
	params := teams.NewGetTeamByIDParams().WithTeamID(strconv.FormatInt(teamID, 10))
	resp, err := client.Teams.GetTeamByID(params)
	if err != nil {
		return nil, err
	}
	return resp.GetPayload(), nil
}
