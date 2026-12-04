package appplatform

import (
	"context"
	"testing"

	sdkresource "github.com/grafana/grafana-app-sdk/resource"
	"github.com/grafana/grafana/apps/playlist/pkg/apis/playlist/v0alpha1"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	tfresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/require"
	k8stypes "k8s.io/apimachinery/pkg/types"
)

// getOnlyClient is a Grafana client that only answers Get. The embedded interface is nil, so a
// call to any other method panics, and the test fails.
type getOnlyClient struct {
	sdkresource.Client
	obj      sdkresource.Object
	getCalls int
}

func (c *getOnlyClient) Get(context.Context, sdkresource.Identifier) (sdkresource.Object, error) {
	c.getCalls++
	return c.obj, nil
}

type readTestResource = Resource[*v0alpha1.Playlist, *v0alpha1.PlaylistList]

func newReadTestResource(cli sdkresource.Client) *readTestResource {
	kind := v0alpha1.PlaylistKind()

	return &readTestResource{
		config: ResourceConfig[*v0alpha1.Playlist]{
			Kind: kind,
			Schema: ResourceSpecSchema{
				SpecAttributes: map[string]schema.Attribute{
					"title": schema.StringAttribute{Optional: true},
				},
			},
			SpecParser: func(context.Context, types.Object, *v0alpha1.Playlist) diag.Diagnostics { return nil },
		},
		defaultClient: sdkresource.NewNamespaced(sdkresource.NewTypedClient[*v0alpha1.Playlist, *v0alpha1.PlaylistList](cli, kind), "default"),
	}
}

func TestReadModelReportsResourceWithoutIDAsNotFoundWhenOverwriteIsSet(t *testing.T) {
	tests := []struct {
		name      string
		id        types.String
		overwrite types.Bool
		// wantNotFound is true when Read must remove the resource from the state, without
		// asking Grafana.
		wantNotFound bool
	}{
		{name: "no id with overwrite", id: types.StringNull(), overwrite: types.BoolValue(true), wantNotFound: true},
		{name: "empty id with overwrite", id: types.StringValue(""), overwrite: types.BoolValue(true), wantNotFound: true},
		{name: "unknown id with overwrite", id: types.StringUnknown(), overwrite: types.BoolValue(true), wantNotFound: true},
		{name: "id with overwrite", id: types.StringValue("uuid-1"), overwrite: types.BoolValue(true), wantNotFound: false},
		{name: "no id with overwrite off", id: types.StringNull(), overwrite: types.BoolValue(false), wantNotFound: false},
		{name: "no id without overwrite", id: types.StringNull(), overwrite: types.BoolNull(), wantNotFound: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()

			// The object exists in Grafana.
			obj, ok := v0alpha1.PlaylistKind().Schema.ZeroValue().(*v0alpha1.Playlist)
			require.True(t, ok)
			obj.SetName("my-playlist")
			obj.SetUID(k8stypes.UID("uuid-1"))
			cli := &getOnlyClient{obj: obj}
			r := newReadTestResource(cli)

			schemaResp := &tfresource.SchemaResponse{}
			r.Schema(ctx, tfresource.SchemaRequest{}, schemaResp)
			require.False(t, schemaResp.Diagnostics.HasError())
			sch := schemaResp.Schema

			metadata, diags := types.ObjectValueFrom(ctx, metadataAttrTypes, ResourceMetadataModel{
				UUID:        types.StringNull(),
				UID:         types.StringValue("my-playlist"),
				OrgID:       types.Int64Null(),
				FolderUID:   types.StringNull(),
				Version:     types.StringNull(),
				URL:         types.StringNull(),
				Annotations: types.MapNull(types.StringType),
			})
			require.False(t, diags.HasError())

			data := ResourceModel{
				ID:       tt.id,
				Metadata: metadata,
				Spec: types.ObjectValueMust(
					map[string]attr.Type{"title": types.StringType},
					map[string]attr.Value{"title": types.StringValue("playlist")},
				),
				Options: types.ObjectValueMust(r.optionsTypeMap(), map[string]attr.Value{
					"overwrite":        tt.overwrite,
					"manager_identity": types.StringNull(),
				}),
			}

			// The state starts as a non-null value, so that a removal is visible.
			state := tfsdk.State{Schema: sch, Raw: tftypes.NewValue(sch.Type().TerraformType(ctx), nil)}
			require.False(t, state.SetAttribute(ctx, path.Root("id"), "uuid-1").HasError())
			resp := &tfresource.ReadResponse{State: state}

			var updated *ResourceModel
			r.readModel(ctx, data, resp, func(m ResourceModel) { updated = &m })

			require.False(t, resp.Diagnostics.HasError())

			if tt.wantNotFound {
				require.True(t, resp.State.Raw.IsNull(), "the resource must be removed from the state")
				require.Nil(t, updated)
				require.Zero(t, cli.getCalls, "Read must not ask Grafana")
				return
			}

			require.False(t, resp.State.Raw.IsNull())
			require.NotNil(t, updated, "the state must be updated with the object from Grafana")
			require.Equal(t, 1, cli.getCalls)
			require.Equal(t, "uuid-1", updated.ID.ValueString())
		})
	}
}
