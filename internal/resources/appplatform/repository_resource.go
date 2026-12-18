package appplatform

import (
	"context"
	"fmt"

	sdkresource "github.com/grafana/grafana-app-sdk/resource"
	provisioningv0alpha1 "github.com/grafana/grafana/apps/provisioning/pkg/apis/provisioning/v0alpha1"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stypes "k8s.io/apimachinery/pkg/types"
)

const (
	repositoryAPIGroup   = provisioningv0alpha1.GROUP
	repositoryAPIVersion = provisioningv0alpha1.VERSION
	repositoryKind       = "Repository"
)

type ProvisioningRepository struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	Spec              provisioningv0alpha1.RepositorySpec `json:"spec"`
	secureSubresourceSupport[provisioningv0alpha1.SecureValues]
}

type ProvisioningRepositoryList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata"`
	Items           []ProvisioningRepository `json:"items"`
}

func (o *ProvisioningRepository) GetSpec() any {
	return o.Spec
}

func (o *ProvisioningRepository) SetSpec(spec any) error {
	cast, ok := spec.(provisioningv0alpha1.RepositorySpec)
	if !ok {
		return fmt.Errorf("cannot set spec type %#v, not of type provisioningv0alpha1.RepositorySpec", spec)
	}
	o.Spec = cast
	return nil
}

func (o *ProvisioningRepository) GetStaticMetadata() sdkresource.StaticMetadata {
	return sdkresource.StaticMetadata{
		Name:      o.ObjectMeta.Name,
		Namespace: o.ObjectMeta.Namespace,
		Group:     repositoryAPIGroup,
		Version:   repositoryAPIVersion,
		Kind:      repositoryKind,
	}
}

func (o *ProvisioningRepository) SetStaticMetadata(metadata sdkresource.StaticMetadata) {
	o.Name = metadata.Name
	o.Namespace = metadata.Namespace
}

func (o *ProvisioningRepository) GetCommonMetadata() sdkresource.CommonMetadata {
	return sdkresource.CommonMetadata{
		UID:               string(o.UID),
		ResourceVersion:   o.ResourceVersion,
		Generation:        o.Generation,
		Labels:            o.Labels,
		CreationTimestamp: o.CreationTimestamp.Time,
		Finalizers:        o.Finalizers,
	}
}

func (o *ProvisioningRepository) SetCommonMetadata(metadata sdkresource.CommonMetadata) {
	o.UID = k8stypes.UID(metadata.UID)
	o.ResourceVersion = metadata.ResourceVersion
	o.Generation = metadata.Generation
	o.Labels = metadata.Labels
	o.CreationTimestamp = metav1.NewTime(metadata.CreationTimestamp)
	o.Finalizers = metadata.Finalizers
}

func (o *ProvisioningRepository) Copy() sdkresource.Object {
	return sdkresource.CopyObject(o)
}

func (o *ProvisioningRepository) DeepCopyObject() runtime.Object {
	return o.Copy()
}

func (o *ProvisioningRepositoryList) GetItems() []sdkresource.Object {
	items := make([]sdkresource.Object, len(o.Items))
	for i := 0; i < len(o.Items); i++ {
		items[i] = &o.Items[i]
	}
	return items
}

func (o *ProvisioningRepositoryList) SetItems(items []sdkresource.Object) {
	o.Items = make([]ProvisioningRepository, len(items))
	for i := 0; i < len(items); i++ {
		o.Items[i] = *items[i].(*ProvisioningRepository)
	}
}

func (o *ProvisioningRepositoryList) Copy() sdkresource.ListObject {
	cpy := &ProvisioningRepositoryList{
		TypeMeta: o.TypeMeta,
		Items:    make([]ProvisioningRepository, len(o.Items)),
	}
	o.ListMeta.DeepCopyInto(&cpy.ListMeta)
	for i := 0; i < len(o.Items); i++ {
		if item, ok := o.Items[i].Copy().(*ProvisioningRepository); ok {
			cpy.Items[i] = *item
		}
	}
	return cpy
}

func (o *ProvisioningRepositoryList) DeepCopyObject() runtime.Object {
	return o.Copy()
}

func RepositoryKind() sdkresource.Kind {
	return sdkresource.Kind{
		Schema: sdkresource.NewSimpleSchema(
			repositoryAPIGroup,
			repositoryAPIVersion,
			&ProvisioningRepository{},
			&ProvisioningRepositoryList{},
			sdkresource.WithKind(repositoryKind),
			sdkresource.WithPlural("repositories"),
		),
		Codecs: map[sdkresource.KindEncoding]sdkresource.Codec{
			sdkresource.KindEncodingJSON: sdkresource.NewJSONCodec(),
		},
	}
}

var repositorySyncType = types.ObjectType{
	AttrTypes: map[string]attr.Type{
		"enabled":          types.BoolType,
		"target":           types.StringType,
		"interval_seconds": types.Int64Type,
	},
}

var repositoryGitHubType = types.ObjectType{
	AttrTypes: map[string]attr.Type{
		"url":                         types.StringType,
		"branch":                      types.StringType,
		"path":                        types.StringType,
		"generate_dashboard_previews": types.BoolType,
	},
}

var repositoryGitHubEnterpriseType = types.ObjectType{
	AttrTypes: map[string]attr.Type{
		"server_url":                  types.StringType,
		"url":                         types.StringType,
		"branch":                      types.StringType,
		"path":                        types.StringType,
		"generate_dashboard_previews": types.BoolType,
	},
}

var repositoryGitType = types.ObjectType{
	AttrTypes: map[string]attr.Type{
		"url":        types.StringType,
		"branch":     types.StringType,
		"token_user": types.StringType,
		"path":       types.StringType,
	},
}

var repositoryBitbucketType = types.ObjectType{
	AttrTypes: map[string]attr.Type{
		"url":        types.StringType,
		"branch":     types.StringType,
		"token_user": types.StringType,
		"path":       types.StringType,
	},
}

var repositoryGitLabType = types.ObjectType{
	AttrTypes: map[string]attr.Type{
		"url":    types.StringType,
		"branch": types.StringType,
		"path":   types.StringType,
	},
}

var repositoryLocalType = types.ObjectType{
	AttrTypes: map[string]attr.Type{
		"path": types.StringType,
	},
}

var repositoryConnectionType = types.ObjectType{
	AttrTypes: map[string]attr.Type{
		"name": types.StringType,
	},
}

var repositoryWebhookType = types.ObjectType{
	AttrTypes: map[string]attr.Type{
		"base_url": types.StringType,
	},
}

var repositoryBranchType = types.ObjectType{
	AttrTypes: map[string]attr.Type{
		"name_template":    types.StringType,
		"enforce_template": types.BoolType,
	},
}

var repositoryPullRequestType = types.ObjectType{
	AttrTypes: map[string]attr.Type{
		"title_template":   types.StringType,
		"enforce_template": types.BoolType,
	},
}

var repositoryCommitType = types.ObjectType{
	AttrTypes: map[string]attr.Type{
		"single_resource_message_template": types.StringType,
		"enforce_template":                 types.BoolType,
		"signer_name":                      types.StringType,
		"signer_email":                     types.StringType,
		"signing_method":                   types.StringType,
		"signing_key_secure_name":          types.StringType,
		"smime_certificate":                types.StringType,
	},
}

var repositorySpecType = types.ObjectType{
	AttrTypes: map[string]attr.Type{
		"title":             types.StringType,
		"description":       types.StringType,
		"workflows":         types.ListType{ElemType: types.StringType},
		"sync":              repositorySyncType,
		"type":              types.StringType,
		"github":            repositoryGitHubType,
		"github_enterprise": repositoryGitHubEnterpriseType,
		"git":               repositoryGitType,
		"bitbucket":         repositoryBitbucketType,
		"gitlab":            repositoryGitLabType,
		"local":             repositoryLocalType,
		"connection":        repositoryConnectionType,
		"webhook":           repositoryWebhookType,
		"branch":            repositoryBranchType,
		"pull_request":      repositoryPullRequestType,
		"commit":            repositoryCommitType,
		"token_secure_name": types.StringType,
	},
}

type RepositorySpecModel struct {
	Title            types.String `tfsdk:"title"`
	Description      types.String `tfsdk:"description"`
	Workflows        types.List   `tfsdk:"workflows"`
	Sync             types.Object `tfsdk:"sync"`
	Type             types.String `tfsdk:"type"`
	GitHub           types.Object `tfsdk:"github"`
	GitHubEnterprise types.Object `tfsdk:"github_enterprise"`
	Git              types.Object `tfsdk:"git"`
	Bitbucket        types.Object `tfsdk:"bitbucket"`
	GitLab           types.Object `tfsdk:"gitlab"`
	Local            types.Object `tfsdk:"local"`
	Connection       types.Object `tfsdk:"connection"`
	Webhook          types.Object `tfsdk:"webhook"`
	Branch           types.Object `tfsdk:"branch"`
	PullRequest      types.Object `tfsdk:"pull_request"`
	Commit           types.Object `tfsdk:"commit"`
	TokenSecureName  types.String `tfsdk:"token_secure_name"`
}

type RepositorySyncModel struct {
	Enabled         types.Bool   `tfsdk:"enabled"`
	Target          types.String `tfsdk:"target"`
	IntervalSeconds types.Int64  `tfsdk:"interval_seconds"`
}

type RepositoryGitHubModel struct {
	URL                       types.String `tfsdk:"url"`
	Branch                    types.String `tfsdk:"branch"`
	Path                      types.String `tfsdk:"path"`
	GenerateDashboardPreviews types.Bool   `tfsdk:"generate_dashboard_previews"`
}

type RepositoryGitHubEnterpriseModel struct {
	ServerURL                 types.String `tfsdk:"server_url"`
	URL                       types.String `tfsdk:"url"`
	Branch                    types.String `tfsdk:"branch"`
	Path                      types.String `tfsdk:"path"`
	GenerateDashboardPreviews types.Bool   `tfsdk:"generate_dashboard_previews"`
}

type RepositoryGitModel struct {
	URL       types.String `tfsdk:"url"`
	Branch    types.String `tfsdk:"branch"`
	TokenUser types.String `tfsdk:"token_user"`
	Path      types.String `tfsdk:"path"`
}

type RepositoryBitbucketModel struct {
	URL       types.String `tfsdk:"url"`
	Branch    types.String `tfsdk:"branch"`
	TokenUser types.String `tfsdk:"token_user"`
	Path      types.String `tfsdk:"path"`
}

type RepositoryGitLabModel struct {
	URL    types.String `tfsdk:"url"`
	Branch types.String `tfsdk:"branch"`
	Path   types.String `tfsdk:"path"`
}

type RepositoryLocalModel struct {
	Path types.String `tfsdk:"path"`
}

type RepositoryConnectionModel struct {
	Name types.String `tfsdk:"name"`
}

type RepositoryWebhookModel struct {
	BaseURL types.String `tfsdk:"base_url"`
}

type RepositoryBranchModel struct {
	NameTemplate    types.String `tfsdk:"name_template"`
	EnforceTemplate types.Bool   `tfsdk:"enforce_template"`
}

type RepositoryPullRequestModel struct {
	TitleTemplate   types.String `tfsdk:"title_template"`
	EnforceTemplate types.Bool   `tfsdk:"enforce_template"`
}

type RepositoryCommitModel struct {
	SingleResourceMessageTemplate types.String `tfsdk:"single_resource_message_template"`
	EnforceTemplate               types.Bool   `tfsdk:"enforce_template"`
	SignerName                    types.String `tfsdk:"signer_name"`
	SignerEmail                   types.String `tfsdk:"signer_email"`
	SigningMethod                 types.String `tfsdk:"signing_method"`
	SigningKeySecureName          types.String `tfsdk:"signing_key_secure_name"`
	SMIMECertificate              types.String `tfsdk:"smime_certificate"`
}

func Repository() NamedResource {
	return NewNamedResource[*ProvisioningRepository, *ProvisioningRepositoryList](
		common.CategoryGrafanaApps,
		ResourceConfig[*ProvisioningRepository]{
			Kind: RepositoryKind(),
			// A repository's parent organization cannot be deleted while the repository still
			// exists, and repository deletion is asynchronous (finalizers run cleanup). Block
			// Delete until the repository is truly gone so `terraform destroy` does not race
			// ahead to delete the owning organization and hit "Failed to delete organization".
			WaitForDeletion: true,
			Schema: ResourceSpecSchema{
				Description: "Manages Grafana Git Sync repositories.",
				MarkdownDescription: `
Manages Grafana Git Sync repositories for provisioning dashboards and related resources.
`,
				SpecAttributes: map[string]schema.Attribute{
					"title": schema.StringAttribute{
						Required:    true,
						Description: "Display name shown in the UI.",
					},
					"description": schema.StringAttribute{
						Optional:    true,
						Description: "Repository description.",
					},
					"token_secure_name": schema.StringAttribute{
						Optional:    true,
						Description: "Name of the `grafana_apps_secret_securevalue_v1beta1` that holds the access token. The secure value must list `provisioning.grafana.app` in `decrypters`. Not allowed together with `connection`, because Grafana creates the token from the connection.",
					},
					"type": schema.StringAttribute{
						Required:    true,
						Description: "Repository provider type: local, github, githubEnterprise, git, bitbucket, or gitlab.",
						Validators: []validator.String{
							stringvalidator.OneOf(
								string(provisioningv0alpha1.LocalRepositoryType),
								string(provisioningv0alpha1.GitHubRepositoryType),
								string(provisioningv0alpha1.GitHubEnterpriseRepositoryType),
								string(provisioningv0alpha1.GitRepositoryType),
								string(provisioningv0alpha1.BitbucketRepositoryType),
								string(provisioningv0alpha1.GitLabRepositoryType),
							),
						},
					},
					"workflows": schema.ListAttribute{
						Optional:    true,
						Description: "Allowed change workflows: write, branch.",
						ElementType: types.StringType,
						Validators: []validator.List{
							listvalidator.ValueStringsAre(
								stringvalidator.OneOf(
									string(provisioningv0alpha1.WriteWorkflow),
									string(provisioningv0alpha1.BranchWorkflow),
								),
							),
						},
					},
				},
				SpecBlocks: map[string]schema.Block{
					"sync": schema.SingleNestedBlock{
						Description: "Sync configuration.",
						Attributes: map[string]schema.Attribute{
							"enabled": schema.BoolAttribute{
								Required:    true,
								Description: "Whether sync is enabled.",
							},
							"target": schema.StringAttribute{
								Required:    true,
								Description: "Sync target: instance, folder, or folderless.",
								Validators: []validator.String{
									stringvalidator.OneOf(
										string(provisioningv0alpha1.SyncTargetTypeInstance),
										string(provisioningv0alpha1.SyncTargetTypeFolder),
										string(provisioningv0alpha1.SyncTargetTypeFolderless),
									),
								},
							},
							"interval_seconds": schema.Int64Attribute{
								Optional:    true,
								Description: "Sync interval in seconds.",
							},
						},
					},
					"github": schema.SingleNestedBlock{
						Description: "GitHub repository configuration.",
						Attributes: map[string]schema.Attribute{
							"url": schema.StringAttribute{
								Optional:    true,
								Description: "Repository URL.",
							},
							"branch": schema.StringAttribute{
								Optional:    true,
								Description: "Branch to sync.",
							},
							"path": schema.StringAttribute{
								Optional:    true,
								Description: "Optional subdirectory path.",
							},
							"generate_dashboard_previews": schema.BoolAttribute{
								Optional:    true,
								Description: "Whether to generate dashboard previews.",
							},
						},
					},
					"github_enterprise": schema.SingleNestedBlock{
						Description: "GitHub Enterprise Server repository configuration.",
						Attributes: map[string]schema.Attribute{
							"server_url": schema.StringAttribute{
								Optional:    true,
								Description: "Base URL of the self-managed GitHub Enterprise Server instance.",
							},
							"url": schema.StringAttribute{
								Optional:    true,
								Description: "Repository URL.",
							},
							"branch": schema.StringAttribute{
								Optional:    true,
								Description: "Branch to sync.",
							},
							"path": schema.StringAttribute{
								Optional:    true,
								Description: "Optional subdirectory path.",
							},
							"generate_dashboard_previews": schema.BoolAttribute{
								Optional:    true,
								Description: "Whether to generate dashboard previews.",
							},
						},
					},
					"git": schema.SingleNestedBlock{
						Description: "Generic git repository configuration.",
						Attributes: map[string]schema.Attribute{
							"url": schema.StringAttribute{
								Optional:    true,
								Description: "Repository URL.",
							},
							"branch": schema.StringAttribute{
								Optional:    true,
								Description: "Branch to sync.",
							},
							"token_user": schema.StringAttribute{
								Optional:    true,
								Description: "Username for PAT auth.",
							},
							"path": schema.StringAttribute{
								Optional:    true,
								Description: "Optional subdirectory path.",
							},
						},
					},
					"bitbucket": schema.SingleNestedBlock{
						Description: "Bitbucket repository configuration.",
						Attributes: map[string]schema.Attribute{
							"url": schema.StringAttribute{
								Optional:    true,
								Description: "Repository URL.",
							},
							"branch": schema.StringAttribute{
								Optional:    true,
								Description: "Branch to sync.",
							},
							"token_user": schema.StringAttribute{
								Optional:    true,
								Description: "Username for PAT auth.",
							},
							"path": schema.StringAttribute{
								Optional:    true,
								Description: "Optional subdirectory path.",
							},
						},
					},
					"gitlab": schema.SingleNestedBlock{
						Description: "GitLab repository configuration.",
						Attributes: map[string]schema.Attribute{
							"url": schema.StringAttribute{
								Optional:    true,
								Description: "Repository URL.",
							},
							"branch": schema.StringAttribute{
								Optional:    true,
								Description: "Branch to sync.",
							},
							"path": schema.StringAttribute{
								Optional:    true,
								Description: "Optional subdirectory path.",
							},
						},
					},
					"local": schema.SingleNestedBlock{
						Description: "Local filesystem repository configuration.",
						Attributes: map[string]schema.Attribute{
							"path": schema.StringAttribute{
								Optional:    true,
								Description: "Filesystem path.",
							},
						},
					},
					"connection": schema.SingleNestedBlock{
						Description: "Connection resource reference.",
						Attributes: map[string]schema.Attribute{
							"name": schema.StringAttribute{
								Optional:    true,
								Description: "Connection resource name.",
							},
						},
					},
					"webhook": schema.SingleNestedBlock{
						Description: "Webhook delivery configuration.",
						Attributes: map[string]schema.Attribute{
							"base_url": schema.StringAttribute{
								Optional:    true,
								Description: "Optional public webhook base URL override used when incoming webhook delivery must target a different host than the Grafana UI URL.",
							},
						},
					},
					"branch": schema.SingleNestedBlock{
						Description: "Branch naming options for the branch workflow.",
						Attributes: map[string]schema.Attribute{
							"name_template": schema.StringAttribute{
								Optional:    true,
								Description: "Template for the branch name created in the branch workflow.",
							},
							"enforce_template": schema.BoolAttribute{
								Optional:    true,
								Description: "When true, the branch name field in Save drawers is read-only.",
							},
						},
					},
					"pull_request": schema.SingleNestedBlock{
						Description: "Pull request options for the branch workflow.",
						Attributes: map[string]schema.Attribute{
							"title_template": schema.StringAttribute{
								Optional:    true,
								Description: "Template for pull request titles.",
							},
							"enforce_template": schema.BoolAttribute{
								Optional:    true,
								Description: "When true, the pull request title field in Save drawers is read-only.",
							},
						},
					},
					"commit": schema.SingleNestedBlock{
						Description: "Commit message and signing options.",
						Attributes: map[string]schema.Attribute{
							"single_resource_message_template": schema.StringAttribute{
								Optional:    true,
								Description: "Template for commit messages produced by single-resource UI operations.",
							},
							"enforce_template": schema.BoolAttribute{
								Optional:    true,
								Description: "When true, the commit message field in Save drawers is pre-filled from the template and rendered read-only.",
							},
							"signer_name": schema.StringAttribute{
								Optional:    true,
								Description: "Name used as the commit signer. Defaults to \"Grafana\" when empty.",
							},
							"signer_email": schema.StringAttribute{
								Optional:    true,
								Description: "Email used as the commit signer. Defaults to \"noreply@grafana.com\" when empty.",
							},
							"signing_method": schema.StringAttribute{
								Optional:    true,
								Description: "Method used to sign commits with the key in `signing_key_secure_name`: gpg, ssh, or smime. When empty, commits are not signed.",
								Validators: []validator.String{
									stringvalidator.OneOf(
										string(provisioningv0alpha1.GPGSigningMethod),
										string(provisioningv0alpha1.SSHSigningMethod),
										string(provisioningv0alpha1.SMIMESigningMethod),
									),
								},
							},
							"signing_key_secure_name": schema.StringAttribute{
								Optional:    true,
								Description: "Name of the `grafana_apps_secret_securevalue_v1beta1` that holds the private key used to sign commits. The secure value must list `provisioning.grafana.app` in `decrypters`. The format of the key is selected by `signing_method`.",
							},
							"smime_certificate": schema.StringAttribute{
								Optional:    true,
								Description: "PEM-encoded X.509 certificate paired with the signing key when `signing_method` is smime. This is public, not a secret.",
							},
						},
					},
				},
				SecureValueAttributes: map[string]SecureValueAttribute{
					"token": {
						Optional:    true,
						Description: "Token for repository authentication.",
					},
					"webhook_secret": {
						Optional:    true,
						APIName:     "webhookSecret",
						Description: "Webhook secret.",
					},
					"commit_signing_key": {
						Optional:    true,
						APIName:     "commitSigningKey",
						Description: "Private key used to sign commits the repository writes back. The format is selected by `spec.commit.signing_method`.",
					},
				},
				SecureDeprecationMessage: "Use `spec.token_secure_name` and `spec.commit.signing_key_secure_name` to reference a `grafana_apps_secret_securevalue_v1beta1`. The `secure` block and `secure_version` will be removed in the next major version.",
			},
			SpecParser:       parseRepositorySpec,
			SpecSaver:        saveRepositorySpec,
			SecureParser:     DefaultSecureParser[*ProvisioningRepository],
			SpecSecureRefs:   repositorySpecSecureRefs,
			ConfigValidators: []resource.ConfigValidator{repositorySecureConflictValidator{}},
		},
	)
}

func parseRepositorySpec(ctx context.Context, src types.Object, dst *ProvisioningRepository) diag.Diagnostics {
	var data RepositorySpecModel
	if d := src.As(ctx, &data, basetypes.ObjectAsOptions{
		UnhandledNullAsEmpty:    true,
		UnhandledUnknownAsEmpty: true,
	}); d.HasError() {
		return d
	}

	validationDiags := validateRepositorySpecModel(data)
	if validationDiags.HasError() {
		return validationDiags
	}

	spec := provisioningv0alpha1.RepositorySpec{
		Title: data.Title.ValueString(),
		Type:  provisioningv0alpha1.RepositoryType(data.Type.ValueString()),
	}

	if d := parseRepositoryMetadata(ctx, data, &spec); d.HasError() {
		return d
	}

	syncSpec, syncDiags := parseRepositorySync(ctx, data.Sync)
	if syncDiags.HasError() {
		return syncDiags
	}
	spec.Sync = syncSpec

	if d := parseRepositoryProviders(ctx, data, &spec); d.HasError() {
		return d
	}

	if d := parseRepositoryOptions(ctx, data, &spec); d.HasError() {
		return d
	}

	if err := dst.SetSpec(spec); err != nil {
		return diag.Diagnostics{
			diag.NewErrorDiagnostic("failed to set spec", err.Error()),
		}
	}

	return diag.Diagnostics{}
}

func parseRepositoryMetadata(ctx context.Context, data RepositorySpecModel, dst *provisioningv0alpha1.RepositorySpec) diag.Diagnostics {
	if !data.Description.IsNull() && !data.Description.IsUnknown() {
		dst.Description = data.Description.ValueString()
	}

	if data.Workflows.IsNull() || data.Workflows.IsUnknown() {
		return nil
	}

	var workflows []string
	if d := data.Workflows.ElementsAs(ctx, &workflows, false); d.HasError() {
		return d
	}
	dst.Workflows = make([]provisioningv0alpha1.Workflow, 0, len(workflows))
	for _, workflow := range workflows {
		dst.Workflows = append(dst.Workflows, provisioningv0alpha1.Workflow(workflow))
	}

	return nil
}

func parseRepositoryProviders(ctx context.Context, data RepositorySpecModel, dst *provisioningv0alpha1.RepositorySpec) diag.Diagnostics {
	if !data.GitHub.IsNull() && !data.GitHub.IsUnknown() {
		cfg, d := parseRepositoryGitHub(ctx, data.GitHub)
		if d.HasError() {
			return d
		}
		dst.GitHub = &cfg
	}

	if !data.GitHubEnterprise.IsNull() && !data.GitHubEnterprise.IsUnknown() {
		cfg, d := parseRepositoryGitHubEnterprise(ctx, data.GitHubEnterprise)
		if d.HasError() {
			return d
		}
		dst.GitHubEnterprise = &cfg
	}

	if !data.Git.IsNull() && !data.Git.IsUnknown() {
		cfg, d := parseRepositoryGit(ctx, data.Git)
		if d.HasError() {
			return d
		}
		dst.Git = &cfg
	}

	if !data.Bitbucket.IsNull() && !data.Bitbucket.IsUnknown() {
		cfg, d := parseRepositoryBitbucket(ctx, data.Bitbucket)
		if d.HasError() {
			return d
		}
		dst.Bitbucket = &cfg
	}

	if !data.GitLab.IsNull() && !data.GitLab.IsUnknown() {
		cfg, d := parseRepositoryGitLab(ctx, data.GitLab)
		if d.HasError() {
			return d
		}
		dst.GitLab = &cfg
	}

	if !data.Local.IsNull() && !data.Local.IsUnknown() {
		cfg, d := parseRepositoryLocal(ctx, data.Local)
		if d.HasError() {
			return d
		}
		dst.Local = &cfg
	}

	return nil
}

func parseRepositoryOptions(ctx context.Context, data RepositorySpecModel, dst *provisioningv0alpha1.RepositorySpec) diag.Diagnostics {
	if !data.Connection.IsNull() && !data.Connection.IsUnknown() {
		cfg, d := parseRepositoryConnection(ctx, data.Connection)
		if d.HasError() {
			return d
		}
		dst.Connection = &cfg
	}

	if !data.Webhook.IsNull() && !data.Webhook.IsUnknown() {
		cfg, d := parseRepositoryWebhook(ctx, data.Webhook)
		if d.HasError() {
			return d
		}
		dst.Webhook = &cfg
	}

	if !data.Branch.IsNull() && !data.Branch.IsUnknown() {
		cfg, d := parseRepositoryBranch(ctx, data.Branch)
		if d.HasError() {
			return d
		}
		dst.Branch = &cfg
	}

	if !data.PullRequest.IsNull() && !data.PullRequest.IsUnknown() {
		cfg, d := parseRepositoryPullRequest(ctx, data.PullRequest)
		if d.HasError() {
			return d
		}
		dst.PullRequest = &cfg
	}

	if !data.Commit.IsNull() && !data.Commit.IsUnknown() {
		cfg, d := parseRepositoryCommit(ctx, data.Commit)
		if d.HasError() {
			return d
		}
		dst.Commit = &cfg
	}

	return nil
}

func validateRepositorySpecModel(data RepositorySpecModel) diag.Diagnostics {
	var diags diag.Diagnostics

	if data.Sync.IsNull() || data.Sync.IsUnknown() {
		diags.AddError(
			"Invalid repository spec",
			"`sync` block is required.",
		)
	}

	providerBlocks := map[provisioningv0alpha1.RepositoryType]types.Object{
		provisioningv0alpha1.LocalRepositoryType:            data.Local,
		provisioningv0alpha1.GitHubRepositoryType:           data.GitHub,
		provisioningv0alpha1.GitHubEnterpriseRepositoryType: data.GitHubEnterprise,
		provisioningv0alpha1.GitRepositoryType:              data.Git,
		provisioningv0alpha1.BitbucketRepositoryType:        data.Bitbucket,
		provisioningv0alpha1.GitLabRepositoryType:           data.GitLab,
	}

	configuredCount := 0
	for _, block := range providerBlocks {
		if block.IsNull() || block.IsUnknown() {
			continue
		}
		configuredCount++
	}

	if configuredCount != 1 {
		diags.AddError(
			"Invalid repository provider configuration",
			"Exactly one provider block must be configured: `local`, `github`, `github_enterprise`, `git`, `bitbucket`, or `gitlab`.",
		)
	}

	selectedType := provisioningv0alpha1.RepositoryType(data.Type.ValueString())
	selectedBlock, found := providerBlocks[selectedType]
	if !found {
		diags.AddError(
			"Invalid repository provider type",
			fmt.Sprintf("unsupported `type` value %q", selectedType),
		)
		return diags
	}
	if selectedBlock.IsNull() || selectedBlock.IsUnknown() {
		diags.AddError(
			"Invalid repository provider configuration",
			fmt.Sprintf("`type = %q` requires the `%s` block to be configured.", selectedType, selectedType),
		)
	}

	return diags
}

func parseRepositorySync(ctx context.Context, src types.Object) (provisioningv0alpha1.SyncOptions, diag.Diagnostics) {
	var data RepositorySyncModel
	if d := src.As(ctx, &data, basetypes.ObjectAsOptions{
		UnhandledNullAsEmpty:    true,
		UnhandledUnknownAsEmpty: true,
	}); d.HasError() {
		return provisioningv0alpha1.SyncOptions{}, d
	}

	res := provisioningv0alpha1.SyncOptions{
		Enabled: data.Enabled.ValueBool(),
		Target:  provisioningv0alpha1.SyncTargetType(data.Target.ValueString()),
	}
	if !data.IntervalSeconds.IsNull() && !data.IntervalSeconds.IsUnknown() {
		res.IntervalSeconds = data.IntervalSeconds.ValueInt64()
	}

	return res, nil
}

func parseRepositoryGitHub(ctx context.Context, src types.Object) (provisioningv0alpha1.GitHubRepositoryConfig, diag.Diagnostics) {
	var data RepositoryGitHubModel
	if d := src.As(ctx, &data, basetypes.ObjectAsOptions{
		UnhandledNullAsEmpty:    true,
		UnhandledUnknownAsEmpty: true,
	}); d.HasError() {
		return provisioningv0alpha1.GitHubRepositoryConfig{}, d
	}

	res := provisioningv0alpha1.GitHubRepositoryConfig{
		URL:    data.URL.ValueString(),
		Branch: data.Branch.ValueString(),
	}
	if !data.Path.IsNull() && !data.Path.IsUnknown() {
		res.Path = data.Path.ValueString()
	}
	if !data.GenerateDashboardPreviews.IsNull() && !data.GenerateDashboardPreviews.IsUnknown() {
		res.GenerateDashboardPreviews = data.GenerateDashboardPreviews.ValueBool()
	}

	return res, nil
}

func parseRepositoryGitHubEnterprise(ctx context.Context, src types.Object) (provisioningv0alpha1.GitHubEnterpriseRepositoryConfig, diag.Diagnostics) {
	var data RepositoryGitHubEnterpriseModel
	if d := src.As(ctx, &data, basetypes.ObjectAsOptions{
		UnhandledNullAsEmpty:    true,
		UnhandledUnknownAsEmpty: true,
	}); d.HasError() {
		return provisioningv0alpha1.GitHubEnterpriseRepositoryConfig{}, d
	}

	res := provisioningv0alpha1.GitHubEnterpriseRepositoryConfig{
		URL:    data.URL.ValueString(),
		Branch: data.Branch.ValueString(),
	}
	if !data.ServerURL.IsNull() && !data.ServerURL.IsUnknown() {
		res.ServerURL = data.ServerURL.ValueString()
	}
	if !data.Path.IsNull() && !data.Path.IsUnknown() {
		res.Path = data.Path.ValueString()
	}
	if !data.GenerateDashboardPreviews.IsNull() && !data.GenerateDashboardPreviews.IsUnknown() {
		res.GenerateDashboardPreviews = data.GenerateDashboardPreviews.ValueBool()
	}

	return res, nil
}

func parseRepositoryGit(ctx context.Context, src types.Object) (provisioningv0alpha1.GitRepositoryConfig, diag.Diagnostics) {
	var data RepositoryGitModel
	if d := src.As(ctx, &data, basetypes.ObjectAsOptions{
		UnhandledNullAsEmpty:    true,
		UnhandledUnknownAsEmpty: true,
	}); d.HasError() {
		return provisioningv0alpha1.GitRepositoryConfig{}, d
	}

	res := provisioningv0alpha1.GitRepositoryConfig{
		URL:    data.URL.ValueString(),
		Branch: data.Branch.ValueString(),
	}
	if !data.TokenUser.IsNull() && !data.TokenUser.IsUnknown() {
		res.TokenUser = data.TokenUser.ValueString()
	}
	if !data.Path.IsNull() && !data.Path.IsUnknown() {
		res.Path = data.Path.ValueString()
	}

	return res, nil
}

func parseRepositoryBitbucket(ctx context.Context, src types.Object) (provisioningv0alpha1.BitbucketRepositoryConfig, diag.Diagnostics) {
	var data RepositoryBitbucketModel
	if d := src.As(ctx, &data, basetypes.ObjectAsOptions{
		UnhandledNullAsEmpty:    true,
		UnhandledUnknownAsEmpty: true,
	}); d.HasError() {
		return provisioningv0alpha1.BitbucketRepositoryConfig{}, d
	}

	res := provisioningv0alpha1.BitbucketRepositoryConfig{
		URL:    data.URL.ValueString(),
		Branch: data.Branch.ValueString(),
	}
	if !data.TokenUser.IsNull() && !data.TokenUser.IsUnknown() {
		res.TokenUser = data.TokenUser.ValueString()
	}
	if !data.Path.IsNull() && !data.Path.IsUnknown() {
		res.Path = data.Path.ValueString()
	}

	return res, nil
}

func parseRepositoryGitLab(ctx context.Context, src types.Object) (provisioningv0alpha1.GitLabRepositoryConfig, diag.Diagnostics) {
	var data RepositoryGitLabModel
	if d := src.As(ctx, &data, basetypes.ObjectAsOptions{
		UnhandledNullAsEmpty:    true,
		UnhandledUnknownAsEmpty: true,
	}); d.HasError() {
		return provisioningv0alpha1.GitLabRepositoryConfig{}, d
	}

	res := provisioningv0alpha1.GitLabRepositoryConfig{
		URL:    data.URL.ValueString(),
		Branch: data.Branch.ValueString(),
	}
	if !data.Path.IsNull() && !data.Path.IsUnknown() {
		res.Path = data.Path.ValueString()
	}

	return res, nil
}

func parseRepositoryLocal(ctx context.Context, src types.Object) (provisioningv0alpha1.LocalRepositoryConfig, diag.Diagnostics) {
	var data RepositoryLocalModel
	if d := src.As(ctx, &data, basetypes.ObjectAsOptions{
		UnhandledNullAsEmpty:    true,
		UnhandledUnknownAsEmpty: true,
	}); d.HasError() {
		return provisioningv0alpha1.LocalRepositoryConfig{}, d
	}

	return provisioningv0alpha1.LocalRepositoryConfig{Path: data.Path.ValueString()}, nil
}

func parseRepositoryConnection(ctx context.Context, src types.Object) (provisioningv0alpha1.ConnectionInfo, diag.Diagnostics) {
	var data RepositoryConnectionModel
	if d := src.As(ctx, &data, basetypes.ObjectAsOptions{
		UnhandledNullAsEmpty:    true,
		UnhandledUnknownAsEmpty: true,
	}); d.HasError() {
		return provisioningv0alpha1.ConnectionInfo{}, d
	}

	return provisioningv0alpha1.ConnectionInfo{Name: data.Name.ValueString()}, nil
}

func parseRepositoryWebhook(ctx context.Context, src types.Object) (provisioningv0alpha1.WebhookConfig, diag.Diagnostics) {
	var data RepositoryWebhookModel
	if d := src.As(ctx, &data, basetypes.ObjectAsOptions{
		UnhandledNullAsEmpty:    true,
		UnhandledUnknownAsEmpty: true,
	}); d.HasError() {
		return provisioningv0alpha1.WebhookConfig{}, d
	}

	res := provisioningv0alpha1.WebhookConfig{}
	if !data.BaseURL.IsNull() && !data.BaseURL.IsUnknown() {
		res.BaseURL = data.BaseURL.ValueString()
	}

	return res, nil
}

func parseRepositoryBranch(ctx context.Context, src types.Object) (provisioningv0alpha1.BranchOptions, diag.Diagnostics) {
	var data RepositoryBranchModel
	if d := src.As(ctx, &data, basetypes.ObjectAsOptions{
		UnhandledNullAsEmpty:    true,
		UnhandledUnknownAsEmpty: true,
	}); d.HasError() {
		return provisioningv0alpha1.BranchOptions{}, d
	}

	res := provisioningv0alpha1.BranchOptions{}
	if !data.NameTemplate.IsNull() && !data.NameTemplate.IsUnknown() {
		res.NameTemplate = data.NameTemplate.ValueString()
	}
	if !data.EnforceTemplate.IsNull() && !data.EnforceTemplate.IsUnknown() {
		res.EnforceTemplate = data.EnforceTemplate.ValueBool()
	}

	return res, nil
}

func parseRepositoryPullRequest(ctx context.Context, src types.Object) (provisioningv0alpha1.PullRequestOptions, diag.Diagnostics) {
	var data RepositoryPullRequestModel
	if d := src.As(ctx, &data, basetypes.ObjectAsOptions{
		UnhandledNullAsEmpty:    true,
		UnhandledUnknownAsEmpty: true,
	}); d.HasError() {
		return provisioningv0alpha1.PullRequestOptions{}, d
	}

	res := provisioningv0alpha1.PullRequestOptions{}
	if !data.TitleTemplate.IsNull() && !data.TitleTemplate.IsUnknown() {
		res.TitleTemplate = data.TitleTemplate.ValueString()
	}
	if !data.EnforceTemplate.IsNull() && !data.EnforceTemplate.IsUnknown() {
		res.EnforceTemplate = data.EnforceTemplate.ValueBool()
	}

	return res, nil
}

func parseRepositoryCommit(ctx context.Context, src types.Object) (provisioningv0alpha1.CommitOptions, diag.Diagnostics) {
	var data RepositoryCommitModel
	if d := src.As(ctx, &data, basetypes.ObjectAsOptions{
		UnhandledNullAsEmpty:    true,
		UnhandledUnknownAsEmpty: true,
	}); d.HasError() {
		return provisioningv0alpha1.CommitOptions{}, d
	}

	res := provisioningv0alpha1.CommitOptions{}
	if !data.SingleResourceMessageTemplate.IsNull() && !data.SingleResourceMessageTemplate.IsUnknown() {
		res.SingleResourceMessageTemplate = data.SingleResourceMessageTemplate.ValueString()
	}
	if !data.EnforceTemplate.IsNull() && !data.EnforceTemplate.IsUnknown() {
		res.EnforceTemplate = data.EnforceTemplate.ValueBool()
	}
	if !data.SignerName.IsNull() && !data.SignerName.IsUnknown() {
		res.SignerName = data.SignerName.ValueString()
	}
	if !data.SignerEmail.IsNull() && !data.SignerEmail.IsUnknown() {
		res.SignerEmail = data.SignerEmail.ValueString()
	}
	if !data.SigningMethod.IsNull() && !data.SigningMethod.IsUnknown() {
		res.SigningMethod = provisioningv0alpha1.SigningMethod(data.SigningMethod.ValueString())
	}
	if !data.SMIMECertificate.IsNull() && !data.SMIMECertificate.IsUnknown() {
		res.SMIMECertificate = data.SMIMECertificate.ValueString()
	}

	return res, nil
}

func saveRepositorySpec(ctx context.Context, src *ProvisioningRepository, dst *ResourceModel) diag.Diagnostics {
	values := make(map[string]attr.Value)

	values["title"] = types.StringValue(src.Spec.Title)
	if src.Spec.Description != "" {
		values["description"] = types.StringValue(src.Spec.Description)
	} else {
		values["description"] = types.StringNull()
	}
	values["type"] = types.StringValue(string(src.Spec.Type))

	if len(src.Spec.Workflows) > 0 {
		workflowValues := make([]string, 0, len(src.Spec.Workflows))
		for _, workflow := range src.Spec.Workflows {
			workflowValues = append(workflowValues, string(workflow))
		}
		workflows, d := types.ListValueFrom(ctx, types.StringType, workflowValues)
		if d.HasError() {
			return d
		}
		values["workflows"] = workflows
	} else {
		values["workflows"] = types.ListNull(types.StringType)
	}

	syncModel := RepositorySyncModel{
		Enabled: types.BoolValue(src.Spec.Sync.Enabled),
		Target:  types.StringValue(string(src.Spec.Sync.Target)),
	}
	if src.Spec.Sync.IntervalSeconds > 0 {
		syncModel.IntervalSeconds = types.Int64Value(src.Spec.Sync.IntervalSeconds)
	} else {
		syncModel.IntervalSeconds = types.Int64Null()
	}
	syncValue, d := types.ObjectValueFrom(ctx, repositorySyncType.AttrTypes, syncModel)
	if d.HasError() {
		return d
	}
	values["sync"] = syncValue

	githubValue, d := saveRepositoryGitHubSpec(ctx, src.Spec.GitHub)
	if d.HasError() {
		return d
	}
	values["github"] = githubValue

	githubEnterpriseValue, d := saveRepositoryGitHubEnterpriseSpec(ctx, src.Spec.GitHubEnterprise)
	if d.HasError() {
		return d
	}
	values["github_enterprise"] = githubEnterpriseValue

	gitValue, d := saveRepositoryGitSpec(ctx, src.Spec.Git)
	if d.HasError() {
		return d
	}
	values["git"] = gitValue

	bitbucketValue, d := saveRepositoryBitbucketSpec(ctx, src.Spec.Bitbucket)
	if d.HasError() {
		return d
	}
	values["bitbucket"] = bitbucketValue

	gitlabValue, d := saveRepositoryGitLabSpec(ctx, src.Spec.GitLab)
	if d.HasError() {
		return d
	}
	values["gitlab"] = gitlabValue

	localValue, d := saveRepositoryLocalSpec(ctx, src.Spec.Local)
	if d.HasError() {
		return d
	}
	values["local"] = localValue

	connectionValue, d := saveRepositoryConnectionSpec(ctx, src.Spec.Connection)
	if d.HasError() {
		return d
	}
	values["connection"] = connectionValue

	webhookValue, d := saveRepositoryWebhookSpec(ctx, src.Spec.Webhook)
	if d.HasError() {
		return d
	}
	values["webhook"] = webhookValue

	branchValue, d := saveRepositoryBranchSpec(ctx, src.Spec.Branch)
	if d.HasError() {
		return d
	}
	values["branch"] = branchValue

	pullRequestValue, d := saveRepositoryPullRequestSpec(ctx, src.Spec.PullRequest)
	if d.HasError() {
		return d
	}
	values["pull_request"] = pullRequestValue

	commitValue, d := saveRepositoryCommitSpec(ctx, src.Spec.Commit)
	if d.HasError() {
		return d
	}
	values["commit"] = commitValue

	// Import leaves the references null. A stored name may come from the deprecated
	// `secure` block, and a later plan would then remove it.
	values["token_secure_name"] = types.StringNull()

	spec, d := types.ObjectValue(repositorySpecType.AttrTypes, values)
	if d.HasError() {
		return d
	}
	dst.Spec = spec

	return nil
}

func saveRepositoryGitHubSpec(ctx context.Context, src *provisioningv0alpha1.GitHubRepositoryConfig) (types.Object, diag.Diagnostics) {
	if src == nil {
		return types.ObjectNull(repositoryGitHubType.AttrTypes), nil
	}

	data := RepositoryGitHubModel{
		URL:    types.StringValue(src.URL),
		Branch: types.StringValue(src.Branch),
	}
	if src.Path != "" {
		data.Path = types.StringValue(src.Path)
	} else {
		data.Path = types.StringNull()
	}
	data.GenerateDashboardPreviews = types.BoolValue(src.GenerateDashboardPreviews)

	return types.ObjectValueFrom(ctx, repositoryGitHubType.AttrTypes, data)
}

func saveRepositoryGitHubEnterpriseSpec(ctx context.Context, src *provisioningv0alpha1.GitHubEnterpriseRepositoryConfig) (types.Object, diag.Diagnostics) {
	if src == nil {
		return types.ObjectNull(repositoryGitHubEnterpriseType.AttrTypes), nil
	}

	data := RepositoryGitHubEnterpriseModel{
		URL:    types.StringValue(src.URL),
		Branch: types.StringValue(src.Branch),
	}
	if src.ServerURL != "" {
		data.ServerURL = types.StringValue(src.ServerURL)
	} else {
		data.ServerURL = types.StringNull()
	}
	if src.Path != "" {
		data.Path = types.StringValue(src.Path)
	} else {
		data.Path = types.StringNull()
	}
	data.GenerateDashboardPreviews = types.BoolValue(src.GenerateDashboardPreviews)

	return types.ObjectValueFrom(ctx, repositoryGitHubEnterpriseType.AttrTypes, data)
}

func saveRepositoryGitSpec(ctx context.Context, src *provisioningv0alpha1.GitRepositoryConfig) (types.Object, diag.Diagnostics) {
	if src == nil {
		return types.ObjectNull(repositoryGitType.AttrTypes), nil
	}

	data := RepositoryGitModel{
		URL:    types.StringValue(src.URL),
		Branch: types.StringValue(src.Branch),
	}
	if src.TokenUser != "" {
		data.TokenUser = types.StringValue(src.TokenUser)
	} else {
		data.TokenUser = types.StringNull()
	}
	if src.Path != "" {
		data.Path = types.StringValue(src.Path)
	} else {
		data.Path = types.StringNull()
	}

	return types.ObjectValueFrom(ctx, repositoryGitType.AttrTypes, data)
}

func saveRepositoryBitbucketSpec(ctx context.Context, src *provisioningv0alpha1.BitbucketRepositoryConfig) (types.Object, diag.Diagnostics) {
	if src == nil {
		return types.ObjectNull(repositoryBitbucketType.AttrTypes), nil
	}

	data := RepositoryBitbucketModel{
		URL:    types.StringValue(src.URL),
		Branch: types.StringValue(src.Branch),
	}
	if src.TokenUser != "" {
		data.TokenUser = types.StringValue(src.TokenUser)
	} else {
		data.TokenUser = types.StringNull()
	}
	if src.Path != "" {
		data.Path = types.StringValue(src.Path)
	} else {
		data.Path = types.StringNull()
	}

	return types.ObjectValueFrom(ctx, repositoryBitbucketType.AttrTypes, data)
}

func saveRepositoryGitLabSpec(ctx context.Context, src *provisioningv0alpha1.GitLabRepositoryConfig) (types.Object, diag.Diagnostics) {
	if src == nil {
		return types.ObjectNull(repositoryGitLabType.AttrTypes), nil
	}

	data := RepositoryGitLabModel{
		URL:    types.StringValue(src.URL),
		Branch: types.StringValue(src.Branch),
	}
	if src.Path != "" {
		data.Path = types.StringValue(src.Path)
	} else {
		data.Path = types.StringNull()
	}

	return types.ObjectValueFrom(ctx, repositoryGitLabType.AttrTypes, data)
}

func saveRepositoryLocalSpec(ctx context.Context, src *provisioningv0alpha1.LocalRepositoryConfig) (types.Object, diag.Diagnostics) {
	if src == nil {
		return types.ObjectNull(repositoryLocalType.AttrTypes), nil
	}

	return types.ObjectValueFrom(ctx, repositoryLocalType.AttrTypes, RepositoryLocalModel{
		Path: types.StringValue(src.Path),
	})
}

func saveRepositoryConnectionSpec(ctx context.Context, src *provisioningv0alpha1.ConnectionInfo) (types.Object, diag.Diagnostics) {
	if src == nil {
		return types.ObjectNull(repositoryConnectionType.AttrTypes), nil
	}

	return types.ObjectValueFrom(ctx, repositoryConnectionType.AttrTypes, RepositoryConnectionModel{
		Name: types.StringValue(src.Name),
	})
}

func saveRepositoryWebhookSpec(ctx context.Context, src *provisioningv0alpha1.WebhookConfig) (types.Object, diag.Diagnostics) {
	if src == nil {
		return types.ObjectNull(repositoryWebhookType.AttrTypes), nil
	}

	data := RepositoryWebhookModel{}
	if src.BaseURL != "" {
		data.BaseURL = types.StringValue(src.BaseURL)
	} else {
		data.BaseURL = types.StringNull()
	}

	return types.ObjectValueFrom(ctx, repositoryWebhookType.AttrTypes, data)
}

func saveRepositoryBranchSpec(ctx context.Context, src *provisioningv0alpha1.BranchOptions) (types.Object, diag.Diagnostics) {
	if src == nil {
		return types.ObjectNull(repositoryBranchType.AttrTypes), nil
	}

	data := RepositoryBranchModel{
		EnforceTemplate: types.BoolValue(src.EnforceTemplate),
	}
	if src.NameTemplate != "" {
		data.NameTemplate = types.StringValue(src.NameTemplate)
	} else {
		data.NameTemplate = types.StringNull()
	}

	return types.ObjectValueFrom(ctx, repositoryBranchType.AttrTypes, data)
}

func saveRepositoryPullRequestSpec(ctx context.Context, src *provisioningv0alpha1.PullRequestOptions) (types.Object, diag.Diagnostics) {
	if src == nil {
		return types.ObjectNull(repositoryPullRequestType.AttrTypes), nil
	}

	data := RepositoryPullRequestModel{
		EnforceTemplate: types.BoolValue(src.EnforceTemplate),
	}
	if src.TitleTemplate != "" {
		data.TitleTemplate = types.StringValue(src.TitleTemplate)
	} else {
		data.TitleTemplate = types.StringNull()
	}

	return types.ObjectValueFrom(ctx, repositoryPullRequestType.AttrTypes, data)
}

func saveRepositoryCommitSpec(ctx context.Context, src *provisioningv0alpha1.CommitOptions) (types.Object, diag.Diagnostics) {
	if src == nil {
		return types.ObjectNull(repositoryCommitType.AttrTypes), nil
	}

	data := RepositoryCommitModel{
		EnforceTemplate:      types.BoolValue(src.EnforceTemplate),
		SigningKeySecureName: types.StringNull(),
	}
	if src.SingleResourceMessageTemplate != "" {
		data.SingleResourceMessageTemplate = types.StringValue(src.SingleResourceMessageTemplate)
	} else {
		data.SingleResourceMessageTemplate = types.StringNull()
	}
	if src.SignerName != "" {
		data.SignerName = types.StringValue(src.SignerName)
	} else {
		data.SignerName = types.StringNull()
	}
	if src.SignerEmail != "" {
		data.SignerEmail = types.StringValue(src.SignerEmail)
	} else {
		data.SignerEmail = types.StringNull()
	}
	if src.SigningMethod != "" {
		data.SigningMethod = types.StringValue(string(src.SigningMethod))
	} else {
		data.SigningMethod = types.StringNull()
	}
	if src.SMIMECertificate != "" {
		data.SMIMECertificate = types.StringValue(src.SMIMECertificate)
	} else {
		data.SMIMECertificate = types.StringNull()
	}

	return types.ObjectValueFrom(ctx, repositoryCommitType.AttrTypes, data)
}
