package appplatform

import (
	"context"

	folderv1 "github.com/grafana/grafana/apps/folder/pkg/apis/folder/v1"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

// FolderSpecModel is a Terraform model for a Grafana folder spec.
type FolderSpecModel struct {
	Title       types.String `tfsdk:"title"`
	Description types.String `tfsdk:"description"`
}

var folderSpecAttrTypes = map[string]attr.Type{
	"title":       types.StringType,
	"description": types.StringType,
}

// FolderV1 creates a new Grafana Folder v1 resource.
func FolderV1() NamedResource {
	return NewNamedResource[*folderv1.Folder, *folderv1.FolderList](
		common.CategoryGrafanaApps,
		ResourceConfig[*folderv1.Folder]{
			Kind: folderv1.FolderKind(),
			Schema: ResourceSpecSchema{
				Description: "Manages Grafana folders.",
				MarkdownDescription: `
Manages Grafana folders using the new Grafana APIs.

Unlike ` + "`grafana_folder`" + `, which uses the legacy folder API, this resource manages folders
through the App Platform API.

Nest a folder under a parent by setting ` + "`metadata.folder_uid`" + `.

Requires Grafana 13.0 or later.

* [Official documentation](https://grafana.com/docs/grafana/latest/dashboards/manage-dashboards/)
`,
				SpecAttributes: map[string]schema.Attribute{
					"title": schema.StringAttribute{
						Required:    true,
						Description: "The title of the folder.",
					},
					"description": schema.StringAttribute{
						Optional:    true,
						Description: "The description of the folder.",
					},
				},
				OptionsAttributes: map[string]schema.Attribute{
					"allow_ui_updates": schema.BoolAttribute{
						Optional:    true,
						Description: "Set to true to allow editing the resource from the Grafana UI. By default, resources managed by Terraform cannot be edited in the UI. Enabling this option will cause divergence between the Terraform configuration and the resource in Grafana.",
					},
				},
			},
			SpecParser: func(ctx context.Context, src types.Object, dst *folderv1.Folder) diag.Diagnostics {
				var data FolderSpecModel
				if diag := src.As(ctx, &data, basetypes.ObjectAsOptions{
					UnhandledNullAsEmpty:    true,
					UnhandledUnknownAsEmpty: true,
				}); diag.HasError() {
					return diag
				}

				res := folderv1.FolderSpec{
					Title: data.Title.ValueString(),
				}

				if !data.Description.IsNull() && !data.Description.IsUnknown() {
					desc := data.Description.ValueString()
					res.Description = &desc
				}

				if err := dst.SetSpec(res); err != nil {
					return diag.Diagnostics{
						diag.NewErrorDiagnostic("failed to set spec", err.Error()),
					}
				}

				return diag.Diagnostics{}
			},
			SpecSaver: func(ctx context.Context, src *folderv1.Folder, dst *ResourceModel) diag.Diagnostics {
				data := FolderSpecModel{
					Title: types.StringValue(src.Spec.Title),
					// Keep a nil description null rather than collapsing it to "", which would
					// diff against a configuration that omits `description`.
					Description: types.StringNull(),
				}
				if src.Spec.Description != nil {
					data.Description = types.StringValue(*src.Spec.Description)
				}

				spec, diags := types.ObjectValueFrom(ctx, folderSpecAttrTypes, &data)
				if diags.HasError() {
					return diags
				}
				dst.Spec = spec

				return diag.Diagnostics{}
			},
		})
}
