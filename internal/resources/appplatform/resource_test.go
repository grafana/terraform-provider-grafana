package appplatform

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/grafana/authlib/claims"
	sdkresource "github.com/grafana/grafana-app-sdk/resource"
	"github.com/grafana/grafana/apps/playlist/pkg/apis/playlist/v0alpha1"
	apicommon "github.com/grafana/grafana/pkg/apimachinery/apis/common/v0alpha1"
	"github.com/grafana/grafana/pkg/apimachinery/utils"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	tfresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	k8sschema "k8s.io/apimachinery/pkg/runtime/schema"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
)

func makeMockResource(name, uid string) sdkresource.Object {
	obj := v0alpha1.PlaylistKind().Schema.ZeroValue()
	obj.SetName(name)
	obj.SetUID(k8stypes.UID(uid))
	return obj
}

// secureParserTestObject has a Secure field compatible with utils.MetaAccessor.SetSecureValues.
type secureParserTestObject struct {
	AppO11yConfig
	Secure apicommon.InlineSecureValues `json:"secure,omitempty"`
}

var _ sdkresource.Object = (*secureParserTestObject)(nil)

type secureParserStructuredValues struct {
	Token         apicommon.InlineSecureValue `json:"token,omitzero,omitempty"`
	ClientSecret  apicommon.InlineSecureValue `json:"clientSecret,omitzero,omitempty"`
	WebhookSecret apicommon.InlineSecureValue `json:"webhookSecret,omitzero,omitempty"`
}

type secureParserStructuredTestObject struct {
	AppO11yConfig
	Secure secureParserStructuredValues `json:"secure,omitempty"`
}

var _ sdkresource.Object = (*secureParserStructuredTestObject)(nil)

type mockResourceData struct {
	values map[string]interface{}
	calls  []string
}

func (m *mockResourceData) GetAttribute(_ context.Context, p path.Path, target interface{}) diag.Diagnostics {
	var diags diag.Diagnostics

	key := p.String()
	m.calls = append(m.calls, key)

	val, ok := m.values[key]
	if !ok {
		diags.AddError("missing mock value", key)
		return diags
	}

	targetValue := reflect.ValueOf(target)
	if targetValue.Kind() != reflect.Pointer || targetValue.IsNil() {
		diags.AddError("invalid mock target", "target must be a non-nil pointer")
		return diags
	}

	src := reflect.ValueOf(val)
	dst := targetValue.Elem()
	if src.Type().AssignableTo(dst.Type()) {
		dst.Set(src)
		return diags
	}
	if src.Type().ConvertibleTo(dst.Type()) {
		dst.Set(src.Convert(dst.Type()))
		return diags
	}

	diags.AddError("incompatible mock target type", key)
	return diags
}

type mockStateData struct {
	values map[string]interface{}
	calls  []string
}

func (m *mockStateData) SetAttribute(_ context.Context, p path.Path, val interface{}) diag.Diagnostics {
	if m.values == nil {
		m.values = make(map[string]interface{})
	}
	key := p.String()
	m.calls = append(m.calls, key)
	m.values[key] = val
	return nil
}

func resourceModelFieldTags(t *testing.T) []string {
	t.Helper()

	rt := reflect.TypeOf(ResourceModel{})
	tags := make([]string, 0, rt.NumField())

	for i := 0; i < rt.NumField(); i++ {
		tag := rt.Field(i).Tag.Get("tfsdk")
		require.NotEmpty(t, tag, "ResourceModel field %s must have tfsdk tag", rt.Field(i).Name)
		tags = append(tags, tag)
	}

	sort.Strings(tags)
	return tags
}

func secureInputObject(name, create attr.Value) types.Map {
	return types.MapValueMust(
		types.StringType,
		map[string]attr.Value{
			"name":   name,
			"create": create,
		},
	)
}

func TestSaveResourceToModel(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name                  string
		annotations           map[string]string
		expectAnnotationsNull bool
	}{
		{
			name:                  "basic ID field",
			expectAnnotationsNull: true,
		},
		{
			name: "with annotations",
			annotations: map[string]string{
				"custom.annotation": "value",
				"team":              "platform",
			},
			expectAnnotationsNull: false,
		},
		{
			name:                  "empty annotations map",
			annotations:           map[string]string{},
			expectAnnotationsNull: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testUUID := "test-uuid-12345"
			src := makeMockResource("test-name", testUUID)

			if tt.annotations != nil {
				meta, err := utils.MetaAccessor(src)
				require.NoError(t, err)
				meta.SetAnnotations(tt.annotations)
			}

			dst := &ResourceModel{
				Metadata: types.ObjectValueMust(
					metadataAttrTypes,
					map[string]attr.Value{
						"uuid":        types.StringNull(),
						"uid":         types.StringNull(),
						"org_id":      types.Int64Null(),
						"folder_uid":  types.StringNull(),
						"version":     types.StringNull(),
						"url":         types.StringNull(),
						"annotations": types.MapNull(types.StringType),
					},
				),
			}

			diags := SaveResourceToModel(ctx, src, dst)
			require.False(t, diags.HasError())
			require.Equal(t, testUUID, dst.ID.ValueString())

			var metadata ResourceMetadataModel
			dst.Metadata.As(ctx, &metadata, basetypes.ObjectAsOptions{
				UnhandledNullAsEmpty:    true,
				UnhandledUnknownAsEmpty: true,
			})

			if tt.expectAnnotationsNull {
				require.True(t, metadata.Annotations.IsNull())
			} else {
				require.False(t, metadata.Annotations.IsNull())

				annotations := make(map[string]string)
				metadata.Annotations.ElementsAs(ctx, &annotations, false)

				for key, expectedValue := range tt.annotations {
					require.Equal(t, expectedValue, annotations[key])
				}
			}
		})
	}
}

func TestGetModelFromMetadata(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name                  string
		annotations           map[string]string
		expectAnnotationsNull bool
	}{
		{
			name: "with annotations",
			annotations: map[string]string{
				"custom.annotation": "value",
			},
			expectAnnotationsNull: false,
		},
		{
			name:                  "nil annotations",
			annotations:           nil,
			expectAnnotationsNull: true,
		},
		{
			name:                  "empty annotations map",
			annotations:           map[string]string{},
			expectAnnotationsNull: true,
		},
		{
			name: "server-computed access annotations are filtered out",
			annotations: map[string]string{
				"grafana.com/access/canDelete": "true",
				"grafana.com/access/canWrite":  "true",
				"custom.annotation":            "value",
			},
			expectAnnotationsNull: false,
		},
		{
			name: "only access annotations set",
			annotations: map[string]string{
				"grafana.com/access/canDelete": "true",
			},
			expectAnnotationsNull: true,
		},
		{
			name: "provenance annotation is filtered out",
			annotations: map[string]string{
				"grafana.com/provenance": "api",
				"custom.annotation":      "value",
			},
			expectAnnotationsNull: false,
		},
		{
			name: "only provenance annotation set",
			annotations: map[string]string{
				"grafana.com/provenance": "api",
			},
			expectAnnotationsNull: true,
		},
		{
			name: "per-write update annotations are filtered out",
			annotations: map[string]string{
				"grafana.app/updatedBy":        "user:abc",
				"grafana.app/updatedTimestamp": "2026-09-16T12:22:38Z",
				"grafana.app/createdBy":        "user:abc",
				"grafana.app/managedBy":        "terraform",
			},
			expectAnnotationsNull: false,
		},
		{
			name: "only per-write update annotations set",
			annotations: map[string]string{
				"grafana.app/updatedBy":        "user:abc",
				"grafana.app/updatedTimestamp": "2026-09-16T12:22:38Z",
			},
			expectAnnotationsNull: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := makeMockResource("test-name", "test-uuid")

			if tt.annotations != nil {
				meta, err := utils.MetaAccessor(src)
				require.NoError(t, err)
				meta.SetAnnotations(tt.annotations)
			}

			dst := &ResourceMetadataModel{}
			diags := GetModelFromMetadata(ctx, src, dst)
			require.False(t, diags.HasError())

			if tt.expectAnnotationsNull {
				require.True(t, dst.Annotations.IsNull())
			} else {
				require.False(t, dst.Annotations.IsNull())

				annotations := make(map[string]string)
				dst.Annotations.ElementsAs(ctx, &annotations, false)

				filtered := func(key string) bool {
					return strings.HasPrefix(key, "grafana.com/access/") ||
						key == "grafana.com/provenance" ||
						key == "grafana.app/updatedBy" ||
						key == "grafana.app/updatedTimestamp"
				}

				for key := range annotations {
					require.False(t, filtered(key), "annotation %q should be filtered out", key)
				}

				for key, expectedValue := range tt.annotations {
					if filtered(key) {
						continue
					}
					require.Equal(t, expectedValue, annotations[key])
				}
			}
		})
	}
}

func TestGetModelFromMetadata_FolderUID(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name           string
		srcFolder      string
		dstFolder      types.String
		expectNull     bool
		expectedFolder string
	}{
		{
			name:           "populates folder_uid from live object on import (empty dst)",
			srcFolder:      "folder-abc",
			dstFolder:      types.StringNull(),
			expectNull:     false,
			expectedFolder: "folder-abc",
		},
		{
			name:       "leaves folder_uid null when object has no folder",
			srcFolder:  "",
			dstFolder:  types.StringNull(),
			expectNull: true,
		},
		{
			name:           "refreshes folder_uid from live object when already set",
			srcFolder:      "folder-new",
			dstFolder:      types.StringValue("folder-old"),
			expectNull:     false,
			expectedFolder: "folder-new",
		},
		{
			name:       "sets folder_uid to null if not present on the source",
			srcFolder:  "",
			dstFolder:  types.StringValue("foo"),
			expectNull: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := makeMockResource("test-name", "test-uuid")
			if tt.srcFolder != "" {
				meta, err := utils.MetaAccessor(src)
				require.NoError(t, err)
				meta.SetFolder(tt.srcFolder)
			}

			dst := &ResourceMetadataModel{FolderUID: tt.dstFolder}
			diags := GetModelFromMetadata(ctx, src, dst)
			require.False(t, diags.HasError())

			if tt.expectNull {
				require.True(t, dst.FolderUID.IsNull(), "expected folder_uid to be null")
			} else {
				require.False(t, dst.FolderUID.IsNull(), "expected folder_uid to be set")
				require.Equal(t, tt.expectedFolder, dst.FolderUID.ValueString())
			}
		})
	}
}

func TestNamespaceForClient(t *testing.T) {
	tests := []struct {
		name            string
		orgID           int64
		stackID         int64
		expectNamespace string
		expectErr       string
	}{
		{
			name:            "stack only",
			stackID:         1,
			expectNamespace: claims.CloudNamespaceFormatter(1),
		},
		{
			name:            "stack_id preferred over org_id",
			orgID:           2,
			stackID:         3,
			expectNamespace: claims.CloudNamespaceFormatter(3),
		},
		{
			name:            "org_id only",
			orgID:           4,
			expectNamespace: claims.OrgNamespaceFormatter(4),
		},
		{
			name:      "no identifiers",
			expectErr: errNamespaceMissingIDs,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ns, errMsg := namespaceForClient(tt.orgID, tt.stackID)
			require.Equal(t, tt.expectNamespace, ns)
			require.Equal(t, tt.expectErr, errMsg)
		})
	}
}

func TestSplitImportID(t *testing.T) {
	tests := []struct {
		name      string
		id        string
		expectOrg int64
		expectUID string
	}{
		{name: "plain uid", id: "my-repo", expectOrg: 0, expectUID: "my-repo"},
		{name: "org-scoped uid", id: "2:my-repo", expectOrg: 2, expectUID: "my-repo"},
		{name: "zero org falls back to full id", id: "0:my-repo", expectOrg: 0, expectUID: "0:my-repo"},
		{name: "negative org falls back to full id", id: "-1:my-repo", expectOrg: 0, expectUID: "-1:my-repo"},
		{name: "non-numeric prefix is part of uid", id: "team:my-repo", expectOrg: 0, expectUID: "team:my-repo"},
		{name: "only first colon splits", id: "3:my:repo", expectOrg: 3, expectUID: "my:repo"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			orgID, uid := splitImportID(tt.id)
			require.Equal(t, tt.expectOrg, orgID)
			require.Equal(t, tt.expectUID, uid)
		})
	}
}

func TestOrgIDFromMetadata(t *testing.T) {
	metaWithOrg := func(org attr.Value) types.Object {
		return types.ObjectValueMust(metadataAttrTypes, map[string]attr.Value{
			"uuid":        types.StringNull(),
			"uid":         types.StringValue("x"),
			"org_id":      org,
			"folder_uid":  types.StringNull(),
			"version":     types.StringNull(),
			"url":         types.StringNull(),
			"annotations": types.MapNull(types.StringType),
		})
	}

	tests := []struct {
		name     string
		metadata types.Object
		expect   int64
	}{
		{name: "null object", metadata: types.ObjectNull(metadataAttrTypes), expect: 0},
		{name: "unknown object", metadata: types.ObjectUnknown(metadataAttrTypes), expect: 0},
		{name: "null org_id", metadata: metaWithOrg(types.Int64Null()), expect: 0},
		{name: "unknown org_id", metadata: metaWithOrg(types.Int64Unknown()), expect: 0},
		{name: "set org_id", metadata: metaWithOrg(types.Int64Value(7)), expect: 7},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.expect, orgIDFromMetadata(tt.metadata))
		})
	}
}

func TestValidateOrgOverride(t *testing.T) {
	tests := []struct {
		name           string
		providerStack  int64
		canOverride    bool
		expectContains string
	}{
		{name: "override allowed, no error", canOverride: true},
		{name: "override forbidden: no stack ID (anonymous access or API key)", canOverride: false, expectContains: "basic auth"},
		{name: "override forbidden: stack ID (cloud)", providerStack: 2, canOverride: false, expectContains: "Grafana Cloud stack"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diags := validateOrgOverride(tt.canOverride, tt.providerStack)
			require.Equal(t, !tt.canOverride, diags.HasError())
			if tt.expectContains != "" {
				require.Contains(t, diags.Errors()[0].Detail(), tt.expectContains)
			}
		})
	}
}

func TestClientForOrgRejectsUnsupportedOverride(t *testing.T) {
	r := &Resource[*v0alpha1.Playlist, *v0alpha1.PlaylistList]{canOverrideOrg: false, providerStackID: 5}
	_, diags := r.clientForOrg(2)
	require.True(t, diags.HasError())

	// Without an override (orgID <= 0) it returns the provider-default client and no error,
	// regardless of auth mode.
	cli, diags := r.clientForOrg(0)
	require.False(t, diags.HasError())
	require.Nil(t, cli) // defaultClient is unset in this unit context
}

func TestClientForOrgAcceptsSupportedOverride(t *testing.T) {
	// Supported override: basic auth against a self-hosted instance. canOverrideOrg is only
	// ever true for a self-hosted provider (stack_id == 0); see createGrafanaAppPlatformClient.
	r := &Resource[*v0alpha1.Playlist, *v0alpha1.PlaylistList]{canOverrideOrg: true, providerStackID: 0}
	_, diags := r.clientForOrg(2)
	require.False(t, diags.HasError())
}

func TestSchemaIncludesSecureBlockWhenConfigured(t *testing.T) {
	r := NewResource[*v0alpha1.Playlist, *v0alpha1.PlaylistList](ResourceConfig[*v0alpha1.Playlist]{
		Kind: v0alpha1.PlaylistKind(),
		Schema: ResourceSpecSchema{
			Description: "test resource with secure schema",
			SpecAttributes: map[string]schema.Attribute{
				"title": schema.StringAttribute{
					Required: true,
				},
			},
			SecureValueAttributes: map[string]SecureValueAttribute{
				"token": {
					Optional: true,
				},
			},
		},
		SpecParser: func(ctx context.Context, src types.Object, dst *v0alpha1.Playlist) diag.Diagnostics {
			return nil
		},
		SpecSaver: func(ctx context.Context, src *v0alpha1.Playlist, dst *ResourceModel) diag.Diagnostics {
			return nil
		},
		SecureParser: func(ctx context.Context, secure types.Object, attrs map[string]SecureValueAttribute, dst *v0alpha1.Playlist) diag.Diagnostics {
			return nil
		},
	})

	var res tfresource.SchemaResponse
	r.Schema(context.Background(), tfresource.SchemaRequest{}, &res)

	require.False(t, res.Diagnostics.HasError())
	_, hasSecureBlock := res.Schema.Blocks["secure"]
	require.True(t, hasSecureBlock)
	_, hasSecureVersion := res.Schema.Attributes["secure_version"]
	require.True(t, hasSecureVersion)

	secureBlock, ok := res.Schema.Blocks["secure"].(schema.SingleNestedBlock)
	require.True(t, ok)

	secureAttr, ok := secureBlock.Attributes["token"].(schema.MapAttribute)
	require.True(t, ok)
	require.True(t, secureAttr.WriteOnly)
	require.True(t, secureAttr.Optional)
	require.False(t, secureAttr.Required)
	require.Equal(t, types.StringType, secureAttr.ElementType)
}

func TestAllCurrentAppPlatformResourcesExcludeSecureByDefault(t *testing.T) {
	resources := []NamedResource{
		Dashboard(),
		PlaylistV0Alpha1(),
		PlaylistV1(),
		AlertRuleV0Alpha1(),
		AlertRuleV1Beta1(),
		AlertEnrichment(),
		RecordingRuleV0Alpha1(),
		RecordingRuleV1Beta1(),
		RuleSequenceV1Beta1(),
		AppO11yConfigResource(),
		K8sO11yConfigResource(),
		DBO11yConfigResource(),
		ServiceModelComponentResource(),
	}

	for _, named := range resources {
		t.Run(named.Name, func(t *testing.T) {
			var res tfresource.SchemaResponse
			named.Resource.Schema(context.Background(), tfresource.SchemaRequest{}, &res)

			require.False(t, res.Diagnostics.HasError())
			_, hasSecureBlock := res.Schema.Blocks["secure"]
			require.False(t, hasSecureBlock)
			_, hasSecureVersion := res.Schema.Attributes["secure_version"]
			require.False(t, hasSecureVersion)
		})
	}
}

func TestSchemaValidationFailsForInvalidSecureValueAttributeRequiredOptionalCombo(t *testing.T) {
	r := NewResource[*v0alpha1.Playlist, *v0alpha1.PlaylistList](ResourceConfig[*v0alpha1.Playlist]{
		Kind: v0alpha1.PlaylistKind(),
		Schema: ResourceSpecSchema{
			Description: "test resource with invalid secure value attribute",
			SecureValueAttributes: map[string]SecureValueAttribute{
				"token": {
					Required: true,
					Optional: true,
				},
			},
		},
		SpecParser: func(ctx context.Context, src types.Object, dst *v0alpha1.Playlist) diag.Diagnostics {
			return nil
		},
		SpecSaver: func(ctx context.Context, src *v0alpha1.Playlist, dst *ResourceModel) diag.Diagnostics {
			return nil
		},
		SecureParser: func(ctx context.Context, secure types.Object, attrs map[string]SecureValueAttribute, dst *v0alpha1.Playlist) diag.Diagnostics {
			return nil
		},
	})

	var res tfresource.SchemaResponse
	r.Schema(context.Background(), tfresource.SchemaRequest{}, &res)

	require.True(t, res.Diagnostics.HasError())
	require.Contains(t, res.Diagnostics[0].Detail(), `cannot be both required and optional`)
}

func TestBuildSecureValueSchemaAttributesDefaultsOptional(t *testing.T) {
	attrs, diags := buildSecureValueSchemaAttributes(map[string]SecureValueAttribute{
		"token": {},
	})

	require.False(t, diags.HasError())

	tokenAttr, ok := attrs["token"].(schema.MapAttribute)
	require.True(t, ok)
	require.True(t, tokenAttr.Optional)
	require.False(t, tokenAttr.Required)
}

func TestBuildSecureValueSchemaAttributesRejectsDuplicateAPIName(t *testing.T) {
	_, diags := buildSecureValueSchemaAttributes(map[string]SecureValueAttribute{
		"client_secret": {
			Optional: true,
			APIName:  "clientSecret",
		},
		"github_client_secret": {
			Optional: true,
			APIName:  "clientSecret",
		},
	})

	require.True(t, diags.HasError())
	require.Contains(t, diags[0].Detail(), "map to the same APIName")
	require.Contains(t, diags[0].Detail(), `"client_secret" and "github_client_secret"`)
}

func TestBuildSecureValueSchemaAttributesRejectsBlankAPIName(t *testing.T) {
	_, diags := buildSecureValueSchemaAttributes(map[string]SecureValueAttribute{
		"token": {
			Optional: true,
			APIName:  " ",
		},
	})

	require.True(t, diags.HasError())
	require.Contains(t, diags[0].Detail(), "empty APIName")
}

func TestSchemaValidationFailsWhenSecureParserIsMissing(t *testing.T) {
	r := NewResource[*v0alpha1.Playlist, *v0alpha1.PlaylistList](ResourceConfig[*v0alpha1.Playlist]{
		Kind: v0alpha1.PlaylistKind(),
		Schema: ResourceSpecSchema{
			Description: "test resource with missing secure parser",
			SecureValueAttributes: map[string]SecureValueAttribute{
				"token": {
					Optional: true,
				},
			},
		},
		SpecParser: func(ctx context.Context, src types.Object, dst *v0alpha1.Playlist) diag.Diagnostics {
			return nil
		},
		SpecSaver: func(ctx context.Context, src *v0alpha1.Playlist, dst *ResourceModel) diag.Diagnostics {
			return nil
		},
	})

	var res tfresource.SchemaResponse
	r.Schema(context.Background(), tfresource.SchemaRequest{}, &res)

	require.True(t, res.Diagnostics.HasError())
	require.Contains(t, res.Diagnostics[0].Detail(), "SecureValueAttributes is configured, but SecureParser is nil")
}

func TestSchemaValidationFailsWhenSecureParserWithoutSecureValueAttributes(t *testing.T) {
	r := NewResource[*v0alpha1.Playlist, *v0alpha1.PlaylistList](ResourceConfig[*v0alpha1.Playlist]{
		Kind: v0alpha1.PlaylistKind(),
		Schema: ResourceSpecSchema{
			Description: "test resource with unexpected secure parser",
			SpecAttributes: map[string]schema.Attribute{
				"title": schema.StringAttribute{Required: true},
			},
		},
		SpecParser: func(ctx context.Context, src types.Object, dst *v0alpha1.Playlist) diag.Diagnostics {
			return nil
		},
		SpecSaver: func(ctx context.Context, src *v0alpha1.Playlist, dst *ResourceModel) diag.Diagnostics {
			return nil
		},
		SecureParser: func(ctx context.Context, secure types.Object, attrs map[string]SecureValueAttribute, dst *v0alpha1.Playlist) diag.Diagnostics {
			return nil
		},
	})

	var res tfresource.SchemaResponse
	r.Schema(context.Background(), tfresource.SchemaRequest{}, &res)

	require.True(t, res.Diagnostics.HasError())
	require.Contains(t, res.Diagnostics[0].Detail(), "SecureParser is configured, but SecureValueAttributes is empty")
}

func TestDefaultSecureParserSetsInlineSecureValues(t *testing.T) {
	attrs := map[string]SecureValueAttribute{
		"token":         {Optional: true},
		"client_secret": {Optional: true, APIName: "clientSecret"},
	}

	secureObj := types.ObjectValueMust(
		map[string]attr.Type{
			"token":         secureValueObjectType(),
			"client_secret": secureValueObjectType(),
		},
		map[string]attr.Value{
			"token":         secureInputObject(types.StringNull(), types.StringValue("token-123")),
			"client_secret": secureInputObject(types.StringNull(), types.StringValue("secret-456")),
		},
	)

	dst := &secureParserTestObject{}
	parser := SecureParser[*secureParserTestObject](DefaultSecureParser[*secureParserTestObject])

	diags := parser(context.Background(), secureObj, attrs, dst)
	require.False(t, diags.HasError())

	require.Equal(t, apicommon.NewSecretValue("token-123"), dst.Secure["token"].Create)
	require.Equal(t, apicommon.NewSecretValue("secret-456"), dst.Secure["clientSecret"].Create)
	_, hasSnakeCaseKey := dst.Secure["client_secret"]
	require.False(t, hasSnakeCaseKey)
}

func TestDefaultSecureParserSetsStructSecureValues(t *testing.T) {
	attrs := map[string]SecureValueAttribute{
		"token":          {Optional: true},
		"client_secret":  {Optional: true, APIName: "clientSecret"},
		"webhook_secret": {Optional: true, APIName: "webhookSecret"},
	}

	secureObj := types.ObjectValueMust(
		map[string]attr.Type{
			"token":          secureValueObjectType(),
			"client_secret":  secureValueObjectType(),
			"webhook_secret": secureValueObjectType(),
		},
		map[string]attr.Value{
			"token":          secureInputObject(types.StringNull(), types.StringValue("token-123")),
			"client_secret":  secureInputObject(types.StringNull(), types.StringValue("secret-456")),
			"webhook_secret": secureInputObject(types.StringNull(), types.StringValue("hook-789")),
		},
	)

	dst := &secureParserStructuredTestObject{}
	parser := SecureParser[*secureParserStructuredTestObject](DefaultSecureParser[*secureParserStructuredTestObject])
	diags := parser(context.Background(), secureObj, attrs, dst)

	require.False(t, diags.HasError())
	require.Equal(t, apicommon.NewSecretValue("token-123"), dst.Secure.Token.Create)
	require.Equal(t, apicommon.NewSecretValue("secret-456"), dst.Secure.ClientSecret.Create)
	require.Equal(t, apicommon.NewSecretValue("hook-789"), dst.Secure.WebhookSecret.Create)
}

func TestDefaultSecureParserDoesNotApplyImplicitCaseConversion(t *testing.T) {
	attrs := map[string]SecureValueAttribute{
		"client_secret": {Optional: true},
	}

	secureObj := types.ObjectValueMust(
		map[string]attr.Type{
			"client_secret": secureValueObjectType(),
		},
		map[string]attr.Value{
			"client_secret": secureInputObject(types.StringNull(), types.StringValue("secret-456")),
		},
	)

	dst := &secureParserTestObject{}
	parser := SecureParser[*secureParserTestObject](DefaultSecureParser[*secureParserTestObject])
	diags := parser(context.Background(), secureObj, attrs, dst)

	require.False(t, diags.HasError())
	require.Equal(t, apicommon.NewSecretValue("secret-456"), dst.Secure["client_secret"].Create)
	_, hasCamelCaseKey := dst.Secure["clientSecret"]
	require.False(t, hasCamelCaseKey)
}

func TestDefaultSecureParserSupportsNameReferenceSecureValues(t *testing.T) {
	attrs := map[string]SecureValueAttribute{
		"token":         {Optional: true},
		"client_secret": {Optional: true, APIName: "clientSecret"},
	}

	secureObj := types.ObjectValueMust(
		map[string]attr.Type{
			"token":         secureValueObjectType(),
			"client_secret": secureValueObjectType(),
		},
		map[string]attr.Value{
			"token":         secureInputObject(types.StringValue("existing-token"), types.StringNull()),
			"client_secret": secureInputObject(types.StringNull(), types.StringValue("secret-456")),
		},
	)

	dst := &secureParserTestObject{}
	parser := SecureParser[*secureParserTestObject](DefaultSecureParser[*secureParserTestObject])
	diags := parser(context.Background(), secureObj, attrs, dst)

	require.False(t, diags.HasError())
	require.Equal(t, "existing-token", dst.Secure["token"].Name)
	require.Equal(t, apicommon.NewSecretValue("secret-456"), dst.Secure["clientSecret"].Create)
}

func TestDefaultSecureParserRejectsInvalidNameReferenceObject(t *testing.T) {
	secureObj := types.ObjectValueMust(
		map[string]attr.Type{
			"token": secureValueObjectType(),
		},
		map[string]attr.Value{
			"token": secureInputObject(types.StringValue("existing-token"), types.StringValue("new-token")),
		},
	)

	dst := &secureParserTestObject{}
	parser := SecureParser[*secureParserTestObject](DefaultSecureParser[*secureParserTestObject])
	diags := parser(context.Background(), secureObj, map[string]SecureValueAttribute{
		"token": {Optional: true},
	}, dst)

	require.True(t, diags.HasError())
	require.Contains(t, diags[0].Detail(), "must set exactly one")
}

func TestDefaultSecureParserRejectsEmptyCreateValue(t *testing.T) {
	secureObj := types.ObjectValueMust(
		map[string]attr.Type{
			"token": secureValueObjectType(),
		},
		map[string]attr.Value{
			"token": secureInputObject(types.StringNull(), types.StringValue("")),
		},
	)

	dst := &secureParserTestObject{}
	parser := SecureParser[*secureParserTestObject](DefaultSecureParser[*secureParserTestObject])
	diags := parser(context.Background(), secureObj, map[string]SecureValueAttribute{
		"token": {Optional: true},
	}, dst)

	require.True(t, diags.HasError())
	require.Contains(t, diags[0].Detail(), "`create` must not be empty")
}

func TestDefaultSecureParserHandlesNullObject(t *testing.T) {
	parser := SecureParser[*secureParserStructuredTestObject](DefaultSecureParser[*secureParserStructuredTestObject])

	dst := &secureParserStructuredTestObject{}
	diags := parser(context.Background(), types.ObjectNull(map[string]attr.Type{
		"token": secureValueObjectType(),
	}), map[string]SecureValueAttribute{
		"token": {Optional: true},
	}, dst)

	require.False(t, diags.HasError())
	require.Equal(t, apicommon.InlineSecureValue{}, dst.Secure.Token)
}

func TestDefaultSecureParserHandlesUnknownObject(t *testing.T) {
	parser := SecureParser[*secureParserStructuredTestObject](DefaultSecureParser[*secureParserStructuredTestObject])

	dst := &secureParserStructuredTestObject{}
	diags := parser(context.Background(), types.ObjectUnknown(map[string]attr.Type{
		"token": secureValueObjectType(),
	}), map[string]SecureValueAttribute{
		"token": {Optional: true},
	}, dst)

	require.False(t, diags.HasError())
	require.Equal(t, apicommon.InlineSecureValue{}, dst.Secure.Token)
}

func TestDefaultSecureParserHandlesEmptySecureBlockObject(t *testing.T) {
	parser := SecureParser[*secureParserStructuredTestObject](DefaultSecureParser[*secureParserStructuredTestObject])

	secureObj := types.ObjectValueMust(
		map[string]attr.Type{
			"token":         secureValueObjectType(),
			"client_secret": secureValueObjectType(),
		},
		map[string]attr.Value{
			"token":         secureInputObject(types.StringNull(), types.StringNull()),
			"client_secret": secureInputObject(types.StringNull(), types.StringNull()),
		},
	)

	dst := &secureParserStructuredTestObject{}
	diags := parser(context.Background(), secureObj, map[string]SecureValueAttribute{
		"token":         {Optional: true},
		"client_secret": {Optional: true},
	}, dst)

	require.False(t, diags.HasError())
	require.Equal(t, apicommon.InlineSecureValue{}, dst.Secure.Token)
	require.Equal(t, apicommon.InlineSecureValue{}, dst.Secure.ClientSecret)
}

func TestDefaultSecureParserRejectsResourceWithoutSecureField(t *testing.T) {
	parser := SecureParser[*AppO11yConfig](DefaultSecureParser[*AppO11yConfig])

	secureObj := types.ObjectValueMust(
		map[string]attr.Type{
			"token": secureValueObjectType(),
		},
		map[string]attr.Value{
			"token": secureInputObject(types.StringNull(), types.StringValue("token-123")),
		},
	)

	dst := &AppO11yConfig{}
	diags := parser(context.Background(), secureObj, map[string]SecureValueAttribute{
		"token": {Optional: true},
	}, dst)

	require.True(t, diags.HasError())
	require.Contains(t, diags[0].Detail(), "does not have a settable Secure field")
}

func TestDefaultSecureParserRejectsUnknownStructSecureKey(t *testing.T) {
	parser := SecureParser[*secureParserStructuredTestObject](DefaultSecureParser[*secureParserStructuredTestObject])

	secureObj := types.ObjectValueMust(
		map[string]attr.Type{
			"unknown_secret": secureValueObjectType(),
		},
		map[string]attr.Value{
			"unknown_secret": secureInputObject(types.StringNull(), types.StringValue("value")),
		},
	)

	dst := &secureParserStructuredTestObject{}
	diags := parser(context.Background(), secureObj, map[string]SecureValueAttribute{
		"unknown_secret": {Optional: true},
	}, dst)

	require.True(t, diags.HasError())
	require.Contains(t, diags[0].Detail(), "invalid secure value key")
}

func TestSetMapSecureValuesRejectsIncompatibleValueType(t *testing.T) {
	mapValue := reflect.New(reflect.TypeOf(map[string]string(nil))).Elem()
	err := setMapSecureValues(
		mapValue,
		apicommon.InlineSecureValues{
			"client_secret": {
				Create: apicommon.NewSecretValue("secret-456"),
			},
		},
	)

	require.Error(t, err)
	require.Contains(t, err.Error(), "secure map value type")
}

func TestSetMapSecureValuesRejectsIncompatibleKeyType(t *testing.T) {
	mapValue := reflect.New(reflect.TypeOf(map[int]apicommon.InlineSecureValue(nil))).Elem()
	err := setMapSecureValues(
		mapValue,
		apicommon.InlineSecureValues{
			"client_secret": {
				Create: apicommon.NewSecretValue("secret-456"),
			},
		},
	)

	require.Error(t, err)
	require.Contains(t, err.Error(), "secure map key type")
}

func TestParseSecureValuesReturnsErrorWhenParserMissing(t *testing.T) {
	r := &Resource[*v0alpha1.Playlist, *v0alpha1.PlaylistList]{
		config: ResourceConfig[*v0alpha1.Playlist]{
			Schema: ResourceSpecSchema{
				SecureValueAttributes: map[string]SecureValueAttribute{
					"token": {
						Optional: true,
					},
				},
			},
		},
	}

	_, diags := r.parseSecureValues(context.Background(), tfsdk.Config{}, &v0alpha1.Playlist{})
	require.True(t, diags.HasError())
	require.Contains(t, diags[0].Detail(), "SecureValueAttributes is configured, but SecureParser is nil")
}

func TestGetResourceModelFromDataReadsResourceModelFields(t *testing.T) {
	ctx := context.Background()

	metadata := types.ObjectValueMust(
		map[string]attr.Type{
			"uid": types.StringType,
		},
		map[string]attr.Value{
			"uid": types.StringValue("uid-123"),
		},
	)
	spec := types.ObjectValueMust(
		map[string]attr.Type{
			"title": types.StringType,
		},
		map[string]attr.Value{
			"title": types.StringValue("playlist"),
		},
	)
	options := types.ObjectValueMust(
		map[string]attr.Type{
			"overwrite": types.BoolType,
		},
		map[string]attr.Value{
			"overwrite": types.BoolValue(true),
		},
	)

	src := &mockResourceData{
		values: map[string]interface{}{
			"id":       types.StringValue("id-123"),
			"metadata": metadata,
			"spec":     spec,
			"options":  options,
		},
	}

	data, diags := getResourceModelFromData(ctx, src)
	require.False(t, diags.HasError())

	expectedCalls := resourceModelFieldTags(t)
	actualCalls := append([]string(nil), src.calls...)
	sort.Strings(actualCalls)
	require.Equal(t, expectedCalls, actualCalls)

	require.Equal(t, "id-123", data.ID.ValueString())
	require.True(t, data.Metadata.Equal(metadata))
	require.True(t, data.Spec.Equal(spec))
	require.True(t, data.Options.Equal(options))
}

func TestSetSecureStateWritesResourceModelAndSecureFields(t *testing.T) {
	ctx := context.Background()

	metadata := types.ObjectValueMust(
		map[string]attr.Type{
			"uid": types.StringType,
		},
		map[string]attr.Value{
			"uid": types.StringValue("uid-123"),
		},
	)
	spec := types.ObjectValueMust(
		map[string]attr.Type{
			"title": types.StringType,
		},
		map[string]attr.Value{
			"title": types.StringValue("playlist"),
		},
	)
	options := types.ObjectValueMust(
		map[string]attr.Type{
			"overwrite": types.BoolType,
		},
		map[string]attr.Value{
			"overwrite": types.BoolValue(true),
		},
	)

	r := &Resource[*v0alpha1.Playlist, *v0alpha1.PlaylistList]{
		config: ResourceConfig[*v0alpha1.Playlist]{
			Schema: ResourceSpecSchema{
				SecureValueAttributes: map[string]SecureValueAttribute{
					"token": {
						Optional: true,
					},
				},
			},
		},
	}

	data := ResourceModel{
		ID:       types.StringValue("id-123"),
		Metadata: metadata,
		Spec:     spec,
		Options:  options,
	}

	state := &mockStateData{}
	secureVersion := types.Int64Value(7)
	secureConfigured := types.ObjectValueMust(
		map[string]attr.Type{
			"token": secureValueObjectType(),
		},
		map[string]attr.Value{
			"token": types.MapNull(types.StringType),
		},
	)
	diags := r.setSecureState(ctx, state, data, secureConfigured, secureVersion)
	require.False(t, diags.HasError())

	expectedCalls := append(resourceModelFieldTags(t), "secure", "secure_version")
	actualCalls := append([]string(nil), state.calls...)
	sort.Strings(expectedCalls)
	sort.Strings(actualCalls)
	require.Equal(t, expectedCalls, actualCalls)

	idValue, ok := state.values["id"].(types.String)
	require.True(t, ok)
	require.True(t, idValue.Equal(data.ID))

	metadataValue, ok := state.values["metadata"].(types.Object)
	require.True(t, ok)
	require.True(t, metadataValue.Equal(data.Metadata))

	specValue, ok := state.values["spec"].(types.Object)
	require.True(t, ok)
	require.True(t, specValue.Equal(data.Spec))

	optionsValue, ok := state.values["options"].(types.Object)
	require.True(t, ok)
	require.True(t, optionsValue.Equal(data.Options))

	secureValue, ok := state.values["secure"].(types.Object)
	require.True(t, ok)
	require.False(t, secureValue.IsNull())
	tokenType, hasToken := secureValue.AttributeTypes(ctx)["token"]
	require.True(t, hasToken)
	_, isMap := tokenType.(types.MapType)
	require.True(t, isMap)
	tokenValue, tokenExists := secureValue.Attributes()["token"]
	require.True(t, tokenExists)
	require.True(t, tokenValue.IsNull())

	secureVersionValue, ok := state.values["secure_version"].(types.Int64)
	require.True(t, ok)
	require.True(t, secureVersionValue.Equal(secureVersion))
}

func TestSetStateWritesOnlyResourceModelFieldsWithoutSecureSchema(t *testing.T) {
	ctx := context.Background()

	r := &Resource[*v0alpha1.Playlist, *v0alpha1.PlaylistList]{
		config: ResourceConfig[*v0alpha1.Playlist]{},
	}

	data := ResourceModel{
		ID: types.StringValue("id-123"),
		Metadata: types.ObjectValueMust(map[string]attr.Type{
			"uid": types.StringType,
		}, map[string]attr.Value{
			"uid": types.StringValue("uid-123"),
		}),
		Spec: types.ObjectValueMust(map[string]attr.Type{
			"title": types.StringType,
		}, map[string]attr.Value{
			"title": types.StringValue("playlist"),
		}),
		Options: types.ObjectValueMust(map[string]attr.Type{
			"overwrite": types.BoolType,
		}, map[string]attr.Value{
			"overwrite": types.BoolValue(true),
		}),
	}

	state := &mockStateData{}
	diags := r.setState(ctx, state, data, types.Int64Value(123))
	require.False(t, diags.HasError())

	expectedCalls := resourceModelFieldTags(t)
	actualCalls := append([]string(nil), state.calls...)
	sort.Strings(expectedCalls)
	sort.Strings(actualCalls)
	require.Equal(t, expectedCalls, actualCalls)

	_, hasSecure := state.values["secure"]
	_, hasSecureVersion := state.values["secure_version"]
	require.False(t, hasSecure)
	require.False(t, hasSecureVersion)
}

func TestSetSecureStateWritesNullSecureVersion(t *testing.T) {
	ctx := context.Background()

	r := &Resource[*v0alpha1.Playlist, *v0alpha1.PlaylistList]{
		config: ResourceConfig[*v0alpha1.Playlist]{
			Schema: ResourceSpecSchema{
				SecureValueAttributes: map[string]SecureValueAttribute{
					"token": {Optional: true},
				},
			},
		},
	}

	data := ResourceModel{
		ID: types.StringValue("id-123"),
		Metadata: types.ObjectValueMust(map[string]attr.Type{
			"uid": types.StringType,
		}, map[string]attr.Value{
			"uid": types.StringValue("uid-123"),
		}),
		Spec: types.ObjectValueMust(map[string]attr.Type{
			"title": types.StringType,
		}, map[string]attr.Value{
			"title": types.StringValue("playlist"),
		}),
		Options: types.ObjectValueMust(map[string]attr.Type{
			"overwrite": types.BoolType,
		}, map[string]attr.Value{
			"overwrite": types.BoolValue(true),
		}),
	}

	state := &mockStateData{}
	diags := r.setSecureState(ctx, state, data, r.nullSecureObject(), types.Int64Null())
	require.False(t, diags.HasError())

	secureVersionValue, ok := state.values["secure_version"].(types.Int64)
	require.True(t, ok)
	require.True(t, secureVersionValue.IsNull())

	secureValue, ok := state.values["secure"].(types.Object)
	require.True(t, ok)
	require.True(t, secureValue.IsNull())
}

func TestValidateSecureVersionRequirementRequiresVersionWhenSecureConfigured(t *testing.T) {
	secureObj := types.ObjectValueMust(
		map[string]attr.Type{
			"token": secureValueObjectType(),
		},
		map[string]attr.Value{
			"token": secureInputObject(types.StringNull(), types.StringValue("token-123")),
		},
	)

	diags := validateSecureVersionRequirement(secureObj, types.Int64Null())
	require.True(t, diags.HasError())
	require.Contains(t, diags[0].Detail(), "Set `secure_version = 1`")
}

func TestValidateSecureVersionRequirementAllowsOmittedSecureBlock(t *testing.T) {
	diags := validateSecureVersionRequirement(types.ObjectNull(map[string]attr.Type{
		"token": secureValueObjectType(),
	}), types.Int64Null())

	require.False(t, diags.HasError())
}

func TestValidateSecureVersionRequirementTreatsUnknownSecureValuesAsConfigured(t *testing.T) {
	secureObj := types.ObjectValueMust(
		map[string]attr.Type{
			"token": secureValueObjectType(),
		},
		map[string]attr.Value{
			"token": types.MapUnknown(types.StringType),
		},
	)

	diags := validateSecureVersionRequirement(secureObj, types.Int64Null())
	require.True(t, diags.HasError())
	require.Contains(t, diags[0].Detail(), "Set `secure_version = 1`")
}

func TestSecureVersionChanged(t *testing.T) {
	t.Run("same value", func(t *testing.T) {
		require.False(t, secureVersionChanged(types.Int64Value(7), types.Int64Value(7)))
	})

	t.Run("different value", func(t *testing.T) {
		require.True(t, secureVersionChanged(types.Int64Value(8), types.Int64Value(7)))
	})

	t.Run("both null", func(t *testing.T) {
		require.False(t, secureVersionChanged(types.Int64Null(), types.Int64Null()))
	})

	t.Run("null to set", func(t *testing.T) {
		require.True(t, secureVersionChanged(types.Int64Value(1), types.Int64Null()))
	})

	t.Run("unknown", func(t *testing.T) {
		require.True(t, secureVersionChanged(types.Int64Unknown(), types.Int64Value(1)))
		require.True(t, secureVersionChanged(types.Int64Value(1), types.Int64Unknown()))
	})
}

// errBoom is a sentinel non-retryable error used across the retry tests.
var errBoom = errors.New("boom")

// noSleepBackoff exercises the retry control flow without real waits: Duration 0 (with
// Steps n) means wait.ExponentialBackoffWithContext never sleeps, so tests stay fast and
// deterministic regardless of the jitter the production policies use.
func noSleepBackoff(steps int) wait.Backoff {
	return wait.Backoff{Steps: steps}
}

func TestPollUntilDeleted(t *testing.T) {
	notFound := apierrors.NewNotFound(k8sschema.GroupResource{Group: "grafana.app", Resource: "tests"}, "test")
	serverErr := apierrors.NewInternalError(errBoom)

	t.Run("returns immediately when the object is already gone", func(t *testing.T) {
		attempts := 0
		err := pollUntilDeleted(context.Background(), noSleepBackoff(4), func(context.Context) error {
			attempts++
			return notFound
		}, "test resource", "obj")

		require.NoError(t, err)
		require.Equal(t, 1, attempts)
	})

	t.Run("keeps polling while the object still exists then succeeds", func(t *testing.T) {
		attempts := 0
		err := pollUntilDeleted(context.Background(), noSleepBackoff(4), func(context.Context) error {
			attempts++
			if attempts < 3 {
				return nil // still terminating
			}
			return notFound
		}, "test resource", "obj")

		require.NoError(t, err)
		require.Equal(t, 3, attempts)
	})

	t.Run("keeps polling through transient server errors then succeeds", func(t *testing.T) {
		attempts := 0
		err := pollUntilDeleted(context.Background(), noSleepBackoff(4), func(context.Context) error {
			attempts++
			if attempts < 3 {
				return serverErr // transient 5xx read blip
			}
			return notFound
		}, "test resource", "obj")

		require.NoError(t, err)
		require.Equal(t, 3, attempts)
	})

	t.Run("surfaces a permanent read error without waiting", func(t *testing.T) {
		attempts := 0
		err := pollUntilDeleted(context.Background(), noSleepBackoff(4), func(context.Context) error {
			attempts++
			return errBoom
		}, "test resource", "obj")

		require.ErrorIs(t, err, errBoom)
		require.Equal(t, 1, attempts)
	})

	t.Run("times out with a descriptive error when the budget is exhausted", func(t *testing.T) {
		attempts := 0
		err := pollUntilDeleted(context.Background(), noSleepBackoff(3), func(context.Context) error {
			attempts++
			return nil // never deleted
		}, "test resource", "obj")

		require.Error(t, err)
		require.Contains(t, err.Error(), `timed out waiting for test resource "obj" to be deleted`)
		require.Equal(t, 3, attempts)
	})

	t.Run("respects context cancellation while waiting", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		attempts := 0

		errCh := make(chan error, 1)
		go func() {
			// A real Duration forces an actual sleep between polls, which the cancellation
			// must interrupt (and surface as the context error, not a timeout).
			errCh <- pollUntilDeleted(ctx, wait.Backoff{Duration: time.Second, Steps: 3}, func(context.Context) error {
				attempts++
				return nil // still terminating
			}, "test resource", "obj")
		}()

		time.Sleep(10 * time.Millisecond)
		cancel()

		err := <-errCh
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, 1, attempts)
	})
}

func TestApplySchemaBasedSecureRemovalsKeepsKeysLeftOutOfPresentBlock(t *testing.T) {
	attrs := map[string]SecureValueAttribute{
		"token":               {Optional: true},
		"client_secret":       {Optional: true, APIName: "clientSecret"},
		"do_not_remove_token": {Optional: true, APIName: "doNotRemoveToken"},
	}

	secureObj := types.ObjectValueMust(
		map[string]attr.Type{
			"token":               secureValueObjectType(),
			"client_secret":       secureValueObjectType(),
			"do_not_remove_token": secureValueObjectType(),
		},
		map[string]attr.Value{
			"token":               types.MapNull(types.StringType),
			"client_secret":       secureInputObject(types.StringNull(), types.StringValue("secret-456")),
			"do_not_remove_token": types.MapNull(types.StringType),
		},
	)

	dst := &secureParserTestObject{}
	parser := SecureParser[*secureParserTestObject](DefaultSecureParser[*secureParserTestObject])
	diags := parser(context.Background(), secureObj, attrs, dst)
	require.False(t, diags.HasError())
	require.Equal(t, apicommon.NewSecretValue("secret-456"), dst.Secure["clientSecret"].Create)

	existing := apicommon.InlineSecureValue{Name: "existing-token"}
	dst.Secure["doNotRemoveToken"] = existing

	require.NoError(t, applySchemaBasedSecureRemovals(dst, secureObj, attrs))
	require.False(t, dst.Secure["token"].Remove)
	require.Equal(t, existing, dst.Secure["doNotRemoveToken"])
	require.Equal(t, apicommon.NewSecretValue("secret-456"), dst.Secure["clientSecret"].Create)
}

func removeMarker(value string) types.Map {
	return types.MapValueMust(types.StringType, map[string]attr.Value{"remove": types.StringValue(value)})
}

func TestDefaultSecureParserRemovesKeyMarkedForRemoval(t *testing.T) {
	attrs := map[string]SecureValueAttribute{
		"token":          {Optional: true},
		"client_secret":  {Optional: true, APIName: "clientSecret"},
		"webhook_secret": {Optional: true, APIName: "webhookSecret"},
	}

	secureObj := types.ObjectValueMust(
		map[string]attr.Type{
			"token":          secureValueObjectType(),
			"client_secret":  secureValueObjectType(),
			"webhook_secret": secureValueObjectType(),
		},
		map[string]attr.Value{
			"token":          types.MapNull(types.StringType),
			"client_secret":  secureInputObject(types.StringNull(), types.StringValue("secret-456")),
			"webhook_secret": removeMarker("true"),
		},
	)

	dst := &secureParserTestObject{}
	diags := DefaultSecureParser[*secureParserTestObject](context.Background(), secureObj, attrs, dst)
	require.False(t, diags.HasError())
	require.NoError(t, applySchemaBasedSecureRemovals(dst, secureObj, attrs))
	require.True(t, dst.Secure["webhookSecret"].Remove)
	require.Equal(t, apicommon.NewSecretValue("secret-456"), dst.Secure["clientSecret"].Create)
	require.NotContains(t, dst.Secure, "token")
}

func TestDefaultSecureParserIgnoresEmptyValue(t *testing.T) {
	attrs := map[string]SecureValueAttribute{"webhook_secret": {Optional: true, APIName: "webhookSecret"}}
	secureObj := types.ObjectValueMust(
		map[string]attr.Type{"webhook_secret": secureValueObjectType()},
		map[string]attr.Value{"webhook_secret": types.MapValueMust(types.StringType, map[string]attr.Value{})},
	)

	dst := &secureParserTestObject{}
	diags := DefaultSecureParser[*secureParserTestObject](context.Background(), secureObj, attrs, dst)
	require.False(t, diags.HasError())
	require.NoError(t, applySchemaBasedSecureRemovals(dst, secureObj, attrs))
	require.NotContains(t, dst.Secure, "webhookSecret")
}

func TestDefaultSecureParserDoesNotRemoveKeyWhenRemoveIsFalse(t *testing.T) {
	attrs := map[string]SecureValueAttribute{
		"token":          {Optional: true},
		"webhook_secret": {Optional: true, APIName: "webhookSecret"},
	}

	t.Run("remove false alone keeps the key", func(t *testing.T) {
		secureObj := types.ObjectValueMust(
			map[string]attr.Type{"webhook_secret": secureValueObjectType()},
			map[string]attr.Value{"webhook_secret": removeMarker("false")},
		)

		dst := &secureParserTestObject{}
		diags := DefaultSecureParser[*secureParserTestObject](context.Background(), secureObj, attrs, dst)
		require.False(t, diags.HasError())
		require.NoError(t, applySchemaBasedSecureRemovals(dst, secureObj, attrs))
		require.NotContains(t, dst.Secure, "webhookSecret")
	})

	t.Run("remove false with create still sets the value", func(t *testing.T) {
		secureObj := types.ObjectValueMust(
			map[string]attr.Type{"webhook_secret": secureValueObjectType()},
			map[string]attr.Value{"webhook_secret": types.MapValueMust(types.StringType, map[string]attr.Value{
				"remove": types.StringValue("false"),
				"create": types.StringValue("secret-789"),
			})},
		)

		dst := &secureParserTestObject{}
		diags := DefaultSecureParser[*secureParserTestObject](context.Background(), secureObj, attrs, dst)
		require.False(t, diags.HasError())
		require.False(t, dst.Secure["webhookSecret"].Remove)
		require.Equal(t, apicommon.NewSecretValue("secret-789"), dst.Secure["webhookSecret"].Create)
	})
}

func TestDefaultSecureParserRejectsInvalidRemove(t *testing.T) {
	attrs := map[string]SecureValueAttribute{"webhook_secret": {Optional: true, APIName: "webhookSecret"}}
	secureType := map[string]attr.Type{"webhook_secret": secureValueObjectType()}

	tests := map[string]attr.Value{
		"remove is not true or false": removeMarker("yes"),
		"remove with create": types.MapValueMust(types.StringType, map[string]attr.Value{
			"remove": types.StringValue("true"),
			"create": types.StringValue("secret"),
		}),
		"remove with name": types.MapValueMust(types.StringType, map[string]attr.Value{
			"remove": types.StringValue("true"),
			"name":   types.StringValue("existing"),
		}),
	}
	for name, value := range tests {
		t.Run(name, func(t *testing.T) {
			secureObj := types.ObjectValueMust(secureType, map[string]attr.Value{"webhook_secret": value})
			diags := DefaultSecureParser[*secureParserTestObject](context.Background(), secureObj, attrs, &secureParserTestObject{})
			require.True(t, diags.HasError())
		})
	}
}

func TestApplySchemaBasedSecureRemovalsRemovesAllSchemaKeysWhenSecureBlockOmitted(t *testing.T) {
	dst := &secureParserTestObject{}
	secureObj := types.ObjectNull(map[string]attr.Type{
		"token":         secureValueObjectType(),
		"client_secret": secureValueObjectType(),
	})

	err := applySchemaBasedSecureRemovals(dst, secureObj, map[string]SecureValueAttribute{
		"token":         {Optional: true},
		"client_secret": {Optional: true, APIName: "clientSecret"},
	})
	require.NoError(t, err)
	require.True(t, dst.Secure["token"].Remove)
	require.True(t, dst.Secure["clientSecret"].Remove)
}
