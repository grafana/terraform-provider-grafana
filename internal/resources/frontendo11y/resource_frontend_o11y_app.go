package frontendo11y

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/grafana/grafana-com-public-clients/go/gcom"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common/frontendo11yapi"
)

var (
	resourceFrontendO11yAppName        = "grafana_frontend_o11y_app"
	resourceFrontendO11yAppTerraformID = common.NewResourceID(common.StringIDField("stack_id"), common.StringIDField("name"))

	// Check interface
	_ resource.ResourceWithImportState  = (*resourceFrontendO11yApp)(nil)
	_ resource.ResourceWithUpgradeState = (*resourceFrontendO11yApp)(nil)
)

type resourceFrontendO11yApp struct {
	client     *frontendo11yapi.Client
	gcomClient *gcom.APIClient
}

func makeResourceFrontendO11yApp() *common.Resource {
	return common.NewResource(
		common.CategoryFrontendO11y,
		resourceFrontendO11yAppName,
		resourceFrontendO11yAppTerraformID,
		&resourceFrontendO11yApp{},
	)
}

func (r *resourceFrontendO11yApp) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	// Configure is called multiple times (sometimes when ProviderData is not yet available), we only want to configure once
	if req.ProviderData == nil || (r.client != nil && r.gcomClient != nil) {
		return
	}

	fc, gc, err := withClientForResource(req, resp)
	if err != nil {
		return
	}

	r.client = fc
	r.gcomClient = gc
}

func (r *resourceFrontendO11yApp) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = resourceFrontendO11yAppName
}

func (r *resourceFrontendO11yApp) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "The Terraform Resource ID. This is auto-generated from Frontend Observability API.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					// See https://developer.hashicorp.com/terraform/plugin/framework/resources/plan-modification#usestateforunknown
					// for details on how this works.
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"stack_id": schema.Int64Attribute{
				Description: "The Stack ID of the Grafana Cloud instance. Part of the Terraform Resource ID.",
				Required:    true,
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.RequiresReplace(),
				},
			},
			"name": schema.StringAttribute{
				Description: "The name of Frontend Observability App. Part of the Terraform Resource ID.",
				Required:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"collector_endpoint": schema.StringAttribute{
				Description: "The collector URL Grafana Cloud Frontend Observability. Use this endpoint to send your Telemetry.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"allowed_origins": schema.ListAttribute{
				Description: "A list of allowed origins for CORS.",
				ElementType: types.StringType,
				Required:    true,
				PlanModifiers: []planmodifier.List{
					orderIgnoredListModifier{},
				},
			},
			"extra_log_attributes": schema.MapAttribute{
				Description: "The extra attributes to append in each signal.",
				ElementType: types.StringType,
				Required:    true,
			},
			"settings": schema.MapAttribute{
				MarkdownDescription: "The key-value settings of the Frontend Observability app. Available Settings: `{combineLabData=(0|1),geolocation.enabled=(0|1),geolocation.level=0-4,geolocation.country_denylist=<comma-separated-list-of-country-codes>,page_id_parsing.enabled=(0|1)}`. When `page_id_parsing.enabled` is unset or `1`, page IDs are inferred from the URL path and clustered (for example `/users/42/edit` becomes `/users/*/edit`); set it to `0` to keep the raw path for every page.",
				Validators: []validator.Map{
					mapvalidator.KeysAre(
						stringvalidator.OneOf([]string{
							"combineLabData",
							"geolocation.enabled",
							"geolocation.level",
							"geolocation.country_denylist",
							"page_id_parsing.enabled",
						}...),
					),
				},
				ElementType: types.StringType,
				Required:    true,
			},
			"datasource": schema.StringAttribute{
				MarkdownDescription: "The backend the Frontend Observability App's telemetry is queried from. One of `loki` or `pinot`. Defaults to the value stored by the API (`loki` for new apps). Changing this value uses a dedicated API endpoint, which may not yet be enabled in every region.",
				Optional:            true,
				Computed:            true,
				Validators: []validator.String{
					stringvalidator.OneOf("loki", "pinot"),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},
		// Version 1 changed the type of "id" from number to string.
		Version: 1,
	}
}

// frontendO11yAppTFModelV0 is the state model of schema version 0, where "id" was a number.
type frontendO11yAppTFModelV0 struct {
	ID                 types.Int64  `tfsdk:"id"`
	StackID            types.Int64  `tfsdk:"stack_id"`
	Name               types.String `tfsdk:"name"`
	AllowedOrigins     types.List   `tfsdk:"allowed_origins"`
	ExtraLogAtrributes types.Map    `tfsdk:"extra_log_attributes"`
	Settings           types.Map    `tfsdk:"settings"`
	CollectorEndpoint  types.String `tfsdk:"collector_endpoint"`
}

// UpgradeState converts the state of schema version 0 (numeric "id") to version 1 (string "id").
func (r *resourceFrontendO11yApp) UpgradeState(ctx context.Context) map[int64]resource.StateUpgrader {
	return map[int64]resource.StateUpgrader{
		0: {
			PriorSchema: &schema.Schema{
				Attributes: map[string]schema.Attribute{
					"id":                   schema.Int64Attribute{Computed: true},
					"stack_id":             schema.Int64Attribute{Required: true},
					"name":                 schema.StringAttribute{Required: true},
					"collector_endpoint":   schema.StringAttribute{Computed: true},
					"allowed_origins":      schema.ListAttribute{ElementType: types.StringType, Required: true},
					"extra_log_attributes": schema.MapAttribute{ElementType: types.StringType, Required: true},
					"settings":             schema.MapAttribute{ElementType: types.StringType, Required: true},
				},
			},
			StateUpgrader: func(ctx context.Context, req resource.UpgradeStateRequest, resp *resource.UpgradeStateResponse) {
				var prior frontendO11yAppTFModelV0
				resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
				if resp.Diagnostics.HasError() {
					return
				}

				id := types.StringNull()
				if !prior.ID.IsNull() && !prior.ID.IsUnknown() {
					id = types.StringValue(strconv.FormatInt(prior.ID.ValueInt64(), 10))
				}

				resp.Diagnostics.Append(resp.State.Set(ctx, FrontendO11yAppTFModel{
					ID:                 id,
					StackID:            prior.StackID,
					Name:               prior.Name,
					AllowedOrigins:     prior.AllowedOrigins,
					ExtraLogAtrributes: prior.ExtraLogAtrributes,
					Settings:           prior.Settings,
					CollectorEndpoint:  prior.CollectorEndpoint,
				})...)
			},
		},
	}
}

// setDatasourceIfChanged updates the app's datasource through the dedicated endpoint when
// the desired value is set and differs from the current one, and records the result in state.
//
// Where the API has datasource updates switched off, it records the desired value with a
// warning instead of failing: Terraform requires state to match the configuration after an
// apply, and the next refresh shows the API's real value, so the change is retried on the
// next apply.
func (r *resourceFrontendO11yApp) setDatasourceIfChanged(ctx context.Context, baseURL string, state *FrontendO11yAppTFModel, desired types.String) diag.Diagnostics {
	var diags diag.Diagnostics
	if desired.IsNull() || desired.IsUnknown() || desired.Equal(state.Datasource) {
		return diags
	}

	datasource, err := r.client.UpdateAppDatasource(ctx, baseURL, state.StackID.ValueInt64(), state.ID.ValueInt64(), desired.ValueString())
	if errors.Is(err, frontendo11yapi.ErrDatasourceUpdatesDisabled) {
		diags.AddAttributeWarning(
			path.Root("datasource"),
			"frontend o11y app datasource not changed",
			fmt.Sprintf("Datasource updates are not enabled for stack %d yet, so the app keeps its current datasource (%s). Terraform will show this change again on the next plan and retry it on the next apply.",
				state.StackID.ValueInt64(), state.Datasource.ValueString()),
		)
		state.Datasource = desired
		return diags
	}
	if err != nil {
		diags.AddError("failed to set frontend o11y app datasource", err.Error())
		return diags
	}
	if datasource == "" {
		// The endpoint answered success without echoing the value; it stored what we sent.
		datasource = desired.ValueString()
	}
	state.Datasource = types.StringValue(datasource)
	return diags
}

// getStack gets the stack information from the stack id
func (r *resourceFrontendO11yApp) getStack(ctx context.Context, stackID string) (*gcom.FormattedApiInstance, error) {
	var stack *gcom.FormattedApiInstance
	var res *http.Response
	err := common.RetryRequest(ctx, "get stack instance", func() (*http.Response, error) {
		s, hr, execErr := r.gcomClient.InstancesAPI.GetInstance(ctx, stackID).Execute()
		stack, res = s, hr
		return hr, execErr
	})
	if err != nil {
		return nil, err
	}

	if res.StatusCode >= 500 {
		return nil, errors.New("server error")
	}

	if res.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("stack %q not found", stackID)
	}
	return stack, nil
}

func (r *resourceFrontendO11yApp) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var dataTF FrontendO11yAppTFModel
	diags := req.Plan.Get(ctx, &dataTF)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	app, diags := dataTF.toClientModel(ctx)
	resp.Diagnostics.Append(diags...)

	stack, err := r.getStack(ctx, dataTF.StackID.String())
	if err != nil {
		resp.Diagnostics.AddError("failed to get Grafana Cloud Stack information", err.Error())
		return
	}

	createdAt, err := time.Parse(time.RFC3339, stack.CreatedAt)
	if err != nil {
		resp.Diagnostics.AddError("failed to parse stack created_at date", err.Error())
		return
	}

	faroEndpointURL := r.client.FaroEndpointURL(stack.RegionSlug, createdAt)
	appClientModel, err := r.client.CreateApp(ctx, faroEndpointURL, dataTF.StackID.ValueInt64(), app)
	if err != nil {
		resp.Diagnostics.AddError("failed to get Grafana Cloud Stack information", err.Error())
		return
	}

	appTFState, diags := convertClientModelToTFModel(dataTF.StackID.ValueInt64(), appClientModel)
	resp.Diagnostics.Append(diags...)

	// On an error, the created app is still saved to state so it is not orphaned.
	resp.Diagnostics.Append(r.setDatasourceIfChanged(ctx, faroEndpointURL, &appTFState, dataTF.Datasource)...)
	resp.State.Set(ctx, appTFState)
}

func (r *resourceFrontendO11yApp) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	reqParts := strings.Split(req.ID, ":")
	if len(reqParts) != 2 {
		resp.Diagnostics.AddError("incorrect ID format", "Resource ID should be in the format of 'stackID:appID'")
		return
	}
	stackSlug := reqParts[0]
	appID := reqParts[1]
	i64AppID, err := strconv.ParseInt(appID, 10, 64)
	if err != nil {
		resp.Diagnostics.AddError("invalid app ID", err.Error())
		return
	}

	stack, err := r.getStack(ctx, stackSlug)
	if err != nil {
		resp.Diagnostics.AddError("failed to get Grafana Cloud Stack information", err.Error())
		return
	}

	createdAt, err := time.Parse(time.RFC3339, stack.CreatedAt)
	if err != nil {
		resp.Diagnostics.AddError("failed to parse stack created_at date", err.Error())
		return
	}

	faroEndpointURL := r.client.FaroEndpointURL(stack.RegionSlug, createdAt)
	appClientModel, err := r.client.GetApp(ctx, faroEndpointURL, int64(stack.Id), i64AppID)
	if err != nil {
		resp.Diagnostics.AddError("failed to get frontend o11y app", err.Error())
		return
	}

	clientTFData, diags := convertClientModelToTFModel(int64(stack.Id), appClientModel)
	resp.Diagnostics.Append(diags...)
	resp.State.Set(ctx, clientTFData)
}

func (r *resourceFrontendO11yApp) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var dataTF FrontendO11yAppTFModel
	diags := req.State.Get(ctx, &dataTF)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	stack, err := r.getStack(ctx, dataTF.StackID.String())
	if err != nil {
		resp.Diagnostics.AddError("failed to get Grafana Cloud Stack information", err.Error())
		return
	}

	createdAt, err := time.Parse(time.RFC3339, stack.CreatedAt)
	if err != nil {
		resp.Diagnostics.AddError("failed to parse stack created_at date", err.Error())
		return
	}

	faroEndpointURL := r.client.FaroEndpointURL(stack.RegionSlug, createdAt)
	appClientModel, err := r.client.GetApps(ctx, faroEndpointURL, dataTF.StackID.ValueInt64())
	if err != nil {
		resp.Diagnostics.AddError("failed to get frontend o11y app", err.Error())
		return
	}

	for _, app := range appClientModel {
		if app.Name == dataTF.Name.ValueString() {
			clientTFData, diags := convertClientModelToTFModel(dataTF.StackID.ValueInt64(), app)
			resp.Diagnostics.Append(diags...)
			resp.State.Set(ctx, clientTFData)
			return
		}
	}

	// The app does not exist (anymore): remove it from the state so that it gets created again.
	resp.State.RemoveResource(ctx)
}

func (r *resourceFrontendO11yApp) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var dataTF FrontendO11yAppTFModel
	diags := req.Plan.Get(ctx, &dataTF)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	app, diags := dataTF.toClientModel(ctx)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	stack, err := r.getStack(ctx, dataTF.StackID.String())
	if err != nil {
		resp.Diagnostics.AddError("failed to get Grafana Cloud Stack information", err.Error())
		return
	}

	createdAt, err := time.Parse(time.RFC3339, stack.CreatedAt)
	if err != nil {
		resp.Diagnostics.AddError("failed to parse stack created_at date", err.Error())
		return
	}

	faroEndpointURL := r.client.FaroEndpointURL(stack.RegionSlug, createdAt)
	appClientModel, err := r.client.UpdateApp(ctx, faroEndpointURL, dataTF.StackID.ValueInt64(), app.ID, app)
	if err != nil {
		resp.Diagnostics.AddError("failed to update frontend o11y app", err.Error())
		return
	}

	appTFState, diags := convertClientModelToTFModel(dataTF.StackID.ValueInt64(), appClientModel)
	appTFState.CollectorEndpoint = dataTF.CollectorEndpoint
	resp.Diagnostics.Append(diags...)

	// On an error, the general update has still succeeded: state records it with the
	// datasource the API still holds, rather than the planned one.
	resp.Diagnostics.Append(r.setDatasourceIfChanged(ctx, faroEndpointURL, &appTFState, dataTF.Datasource)...)
	resp.State.Set(ctx, appTFState)
}

func (r *resourceFrontendO11yApp) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var dataTF FrontendO11yAppTFModel
	diags := req.State.Get(ctx, &dataTF)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	stack, err := r.getStack(ctx, dataTF.StackID.String())
	if err != nil {
		resp.Diagnostics.AddError("failed to get Grafana Cloud Stack information", err.Error())
		return
	}

	createdAt, err := time.Parse(time.RFC3339, stack.CreatedAt)
	if err != nil {
		resp.Diagnostics.AddError("failed to parse stack created_at date", err.Error())
		return
	}

	faroEndpointURL := r.client.FaroEndpointURL(stack.RegionSlug, createdAt)
	appID, diags := parseAppID(dataTF.ID)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	err = r.client.DeleteApp(ctx, faroEndpointURL, dataTF.StackID.ValueInt64(), appID)
	if err != nil {
		resp.Diagnostics.AddError("failed to delete frontend o11y app", err.Error())
		return
	}

	resp.State.Set(ctx, nil)
}
