package grafana

import (
	"context"
	"fmt"
	"strings"

	sdk "github.com/grafana/grafana-app-sdk/resource"
	"github.com/grafana/terraform-provider-grafana/v4/internal/common"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ktypes "k8s.io/apimachinery/pkg/types"
)

const folderOwnerName = "grafana_folder_owner"
const teamOwnerAPIVersion = "iam.grafana.app/v0alpha1"

var folderOwnerKind = sdk.Kind{
	Schema: sdk.NewSimpleSchema("folder.grafana.app", "v1beta1", &sdk.UntypedObject{}, &sdk.UntypedList{}, sdk.WithKind("Folder"), sdk.WithPlural("folders")),
	Codecs: map[sdk.KindEncoding]sdk.Codec{sdk.KindEncodingJSON: sdk.NewPassthroughJSONCodec()},
}

func makeResourceFolderOwner() *common.Resource {
	return common.NewResource(common.CategoryGrafanaOSS, folderOwnerName, common.NewResourceID(common.StringIDField("folderUID")), &folderOwnerResource{})
}

type folderOwnerResource struct{ basePluginFrameworkResource }

type folderOwnerModel struct {
	ID        types.String `tfsdk:"id"`
	FolderUID types.String `tfsdk:"folder_uid"`
	TeamUID   types.String `tfsdk:"team_uid"`
}

func (*folderOwnerResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = folderOwnerName
}

func (*folderOwnerResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages the owning team of an existing Grafana folder, not its permissions or team membership. Requires the `folder.grafana.app/v1beta1` API with support for team owner references. Use the same provider organization or Cloud stack as the folder and team. Configure only one owner resource per folder. Destroying this resource detaches the team; it does not delete the folder or team.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, Description: "The folder UID."},
			"folder_uid": schema.StringAttribute{
				Required:      true,
				Description:   "UID of the folder to manage.",
				Validators:    []validator.String{stringvalidator.RegexMatches(common.UIDRegexp, "must be a folder UID")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"team_uid": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "UID of the owning team (for example, `grafana_team.security.team_uid`, not the team's numeric ID).",
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
		},
	}
}

func (r *folderOwnerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("folder_uid"), req, resp)
}

func (r *folderOwnerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *folderOwnerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *folderOwnerResource) apply(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics) {
	var data folderOwnerModel
	diags.Append(plan.Get(ctx, &data)...)
	if diags.HasError() {
		return
	}
	r.reconcile(ctx, data, false, diags)
	if diags.HasError() {
		return
	}
	data.ID = data.FolderUID
	diags.Append(state.Set(ctx, &data)...)
}

func (r *folderOwnerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data folderOwnerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if !resp.Diagnostics.HasError() {
		r.reconcile(ctx, data, true, &resp.Diagnostics)
	}
}

func (r *folderOwnerResource) folderClient(ctx context.Context, uid string, diags *diag.Diagnostics) (sdk.Client, sdk.Identifier) {
	ns, nsDiags := r.commonClient.AppPlatformNamespace(ctx)
	diags.Append(nsDiags...)
	id := sdk.Identifier{Namespace: ns, Name: uid}
	if diags.HasError() {
		return nil, id
	}
	cli, err := r.commonClient.GrafanaAppPlatformAPI.ClientFor(folderOwnerKind)
	if err != nil {
		diags.AddError("Failed to configure folder client", err.Error())
	}
	return cli, id
}

func (r *folderOwnerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data folderOwnerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	cli, id := r.folderClient(ctx, data.FolderUID.ValueString(), &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	folder, err := cli.Get(ctx, id)
	if apierrors.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Failed to read folder owner", err.Error())
		return
	}
	i, err := teamOwnerIndex(folder.GetOwnerReferences())
	if err != nil {
		resp.Diagnostics.AddError("Failed to read folder owner", err.Error())
		return
	}
	if i < 0 {
		resp.State.RemoveResource(ctx)
		return
	}
	data.ID = data.FolderUID
	data.TeamUID = types.StringValue(folder.GetOwnerReferences()[i].Name)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *folderOwnerResource) reconcile(ctx context.Context, data folderOwnerModel, detach bool, diags *diag.Diagnostics) {
	cli, id := r.folderClient(ctx, data.FolderUID.ValueString(), diags)
	if diags.HasError() {
		return
	}
	folder, err := cli.Get(ctx, id)
	if detach && apierrors.IsNotFound(err) {
		return
	}
	if err != nil {
		diags.AddError("Failed to read folder for owner update", err.Error())
		return
	}
	patch, err := folderOwnerPatch(folder, data.TeamUID.ValueString(), detach)
	if err != nil {
		diags.AddError("Failed to update folder owner", err.Error())
		return
	}
	if len(patch.Operations) == 0 {
		return
	}
	updated, err := cli.Patch(ctx, id, patch, sdk.PatchOptions{})
	if detach && apierrors.IsNotFound(err) {
		return
	}
	if err != nil {
		diags.AddError("Failed to patch folder owner", err.Error())
		return
	}
	// Don't report success if the server ignored the owner change.
	i, err := teamOwnerIndex(updated.GetOwnerReferences())
	if err != nil {
		diags.AddError("Failed to verify folder owner", err.Error())
		return
	}
	if (detach && i >= 0) || (!detach && (i < 0 || updated.GetOwnerReferences()[i].Name != data.TeamUID.ValueString())) {
		diags.AddError("Folder owner was not updated", fmt.Sprintf("Folder %q did not return the requested owner change. Check that the instance supports team-owned folders.", id.Name))
	}
}

// Identify by API group and kind, not position: a folder may carry unrelated owners.
func teamOwnerIndex(refs []metav1.OwnerReference) (int, error) {
	index := -1
	for i, ref := range refs {
		if ref.Kind == "Team" && strings.HasPrefix(ref.APIVersion, "iam.grafana.app/") {
			if index >= 0 {
				return -1, fmt.Errorf("folder has multiple IAM Team owner references; select a single owner before managing it with Terraform")
			}
			index = i
		}
	}
	return index, nil
}

func folderOwnerPatch(folder metav1.Object, teamUID string, detach bool) (sdk.PatchRequest, error) {
	refs := folder.GetOwnerReferences()
	i, err := teamOwnerIndex(refs)
	if err != nil {
		return sdk.PatchRequest{}, err
	}
	const path = "/metadata/ownerReferences"
	var op sdk.PatchOperation
	switch {
	case detach:
		if i < 0 || refs[i].Name != teamUID {
			return sdk.PatchRequest{}, nil
		}
		op = sdk.PatchOperation{Operation: sdk.PatchOpRemove, Path: fmt.Sprintf("%s/%d", path, i)}
	case i >= 0:
		if refs[i].Name == teamUID {
			return sdk.PatchRequest{}, nil
		}
		ref := refs[i] // preserve controller and blockOwnerDeletion flags
		ref.Name, ref.UID = teamUID, ktypes.UID(teamUID)
		op = sdk.PatchOperation{Operation: sdk.PatchOpReplace, Path: fmt.Sprintf("%s/%d", path, i), Value: ref}
	default:
		ref := metav1.OwnerReference{APIVersion: teamOwnerAPIVersion, Kind: "Team", Name: teamUID, UID: ktypes.UID(teamUID)}
		if len(refs) == 0 {
			op = sdk.PatchOperation{Operation: sdk.PatchOpAdd, Path: path, Value: []metav1.OwnerReference{ref}}
		} else {
			op = sdk.PatchOperation{Operation: sdk.PatchOpAdd, Path: path + "/-", Value: ref}
		}
	}
	return sdk.PatchRequest{Operations: []sdk.PatchOperation{
		{Operation: sdk.PatchOpTest, Path: "/metadata/resourceVersion", Value: folder.GetResourceVersion()}, op,
	}}, nil
}
