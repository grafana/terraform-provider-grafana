package appplatform

import (
	"context"

	provisioningv0alpha1 "github.com/grafana/grafana/apps/provisioning/pkg/apis/provisioning/v0alpha1"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

func connectionPrivateKeyRefFromSpec(ctx context.Context, spec types.Object) (types.String, diag.Diagnostics) {
	if spec.IsNull() || spec.IsUnknown() {
		return types.StringNull(), nil
	}

	var data ConnectionSpecModel
	if d := spec.As(ctx, &data, basetypes.ObjectAsOptions{
		UnhandledNullAsEmpty:    true,
		UnhandledUnknownAsEmpty: true,
	}); d.HasError() {
		return types.StringNull(), d
	}
	if data.GitHub.IsNull() || data.GitHub.IsUnknown() {
		return types.StringNull(), nil
	}

	var github ConnectionGitHubModel
	if d := data.GitHub.As(ctx, &github, basetypes.ObjectAsOptions{
		UnhandledNullAsEmpty:    true,
		UnhandledUnknownAsEmpty: true,
	}); d.HasError() {
		return types.StringNull(), d
	}

	return github.PrivateKeySecureName, nil
}

// connectionSpecSecureRefs sends the private key name that the spec references.
// Grafana keeps a secure value that a request leaves out.
func connectionSpecSecureRefs(ctx context.Context, plan, prior types.Object, dst *ProvisioningConnection) diag.Diagnostics {
	next, diags := connectionPrivateKeyRefFromSpec(ctx, plan)
	if diags.HasError() {
		return diags
	}
	previous, diags := connectionPrivateKeyRefFromSpec(ctx, prior)
	if diags.HasError() {
		return diags
	}

	dst.Secure.PrivateKey = secureValueFromRef(dst.Secure.PrivateKey, next.ValueString(), previous.ValueString())

	return nil
}

// connectionPlanModifier checks the private key when the plan creates a connection.
// An existing connection may hold a key that the configuration never mentions,
// for example after an import. Thus the check does not run on updates.
func connectionPlanModifier(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if !req.State.Raw.IsNull() {
		return
	}
	if req.Plan.Raw.IsNull() {
		return
	}

	var spec types.Object
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("spec"), &spec)...)
	var secure types.Object
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("secure"), &secure)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(validateConnectionPrivateKeyOnCreate(ctx, spec, secure)...)
}

func validateConnectionPrivateKeyOnCreate(ctx context.Context, spec, secure types.Object) diag.Diagnostics {
	var diags diag.Diagnostics
	if spec.IsNull() || spec.IsUnknown() {
		return diags
	}

	var data ConnectionSpecModel
	if d := spec.As(ctx, &data, basetypes.ObjectAsOptions{
		UnhandledNullAsEmpty:    true,
		UnhandledUnknownAsEmpty: true,
	}); d.HasError() {
		return d
	}
	if data.Type.IsUnknown() {
		return diags
	}
	if data.Type.ValueString() != string(provisioningv0alpha1.GithubConnectionType) {
		return diags
	}
	if data.GitHub.IsNull() || data.GitHub.IsUnknown() {
		return diags
	}

	ref, d := connectionPrivateKeyRefFromSpec(ctx, spec)
	if d.HasError() {
		return d
	}
	if !ref.IsNull() {
		return diags
	}
	if secure.IsUnknown() {
		return diags
	}
	if !secure.IsNull() && hasSecureValueInput(secure.Attributes()["private_key"]) {
		return diags
	}

	diags.AddAttributeError(
		path.Root("spec").AtName("github").AtName("private_key_secure_name"),
		"Missing private key",
		"A GitHub connection needs a private key. Set `spec.github.private_key_secure_name` to the name of a `grafana_apps_secret_securevalue_v1beta1`.",
	)

	return diags
}

// connectionSecureConflictValidator rejects a reference in the spec that conflicts
// with the deprecated `secure` block.
type connectionSecureConflictValidator struct{}

func (v connectionSecureConflictValidator) Description(context.Context) string {
	return "Rejects a secure value reference that conflicts with the `secure` block."
}

func (v connectionSecureConflictValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v connectionSecureConflictValidator) ValidateResource(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var spec types.Object
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("spec"), &spec)...)
	var secure types.Object
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("secure"), &secure)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(validateConnectionSecureRefs(ctx, spec, secure)...)
}

func validateConnectionSecureRefs(ctx context.Context, spec, secure types.Object) diag.Diagnostics {
	ref, diags := connectionPrivateKeyRefFromSpec(ctx, spec)
	if diags.HasError() {
		return diags
	}
	if ref.IsNull() || secure.IsNull() || secure.IsUnknown() {
		return diags
	}

	if hasSecureValueInput(secure.Attributes()["private_key"]) {
		diags.AddAttributeError(
			path.Root("spec").AtName("github").AtName("private_key_secure_name"),
			"Conflicting private key configuration",
			"Set the private key with `spec.github.private_key_secure_name` or with the deprecated `secure.private_key`, not both.",
		)
	}

	return diags
}
