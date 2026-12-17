package appplatform

import (
	"context"
	"testing"

	folderv1 "github.com/grafana/grafana/apps/folder/pkg/apis/folder/v1"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/require"
)

func TestFolderV1SpecDescriptionStaysNullWhenUnset(t *testing.T) {
	ctx := context.Background()

	r, ok := FolderV1().Resource.(*Resource[*folderv1.Folder, *folderv1.FolderList])
	require.True(t, ok)
	cfg := r.config

	// A folder with no description must read back as null, not "", otherwise it diffs against
	// a configuration that omits `description`.
	obj := folderv1.FolderKind().Schema.ZeroValue().(*folderv1.Folder)
	require.NoError(t, obj.SetSpec(folderv1.FolderSpec{Title: "Some folder"}))

	var model ResourceModel
	require.False(t, cfg.SpecSaver(ctx, obj, &model).HasError())

	attrs := model.Spec.Attributes()
	require.Equal(t, types.StringValue("Some folder"), attrs["title"])
	require.True(t, attrs["description"].IsNull(), "expected a null description, got %v", attrs["description"])

	description := "With words"
	require.NoError(t, obj.SetSpec(folderv1.FolderSpec{Title: "Some folder", Description: &description}))
	require.False(t, cfg.SpecSaver(ctx, obj, &model).HasError())
	require.Equal(t, types.StringValue(description), model.Spec.Attributes()["description"])
}
