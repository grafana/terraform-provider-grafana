package appplatform

import (
	"context"

	apicommon "github.com/grafana/grafana/pkg/apimachinery/apis/common/v0alpha1"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

// repositorySecureRefs holds the secure value names that the spec references.
type repositorySecureRefs struct {
	token      string
	signingKey string
}

func repositorySecureRefsFromSpec(ctx context.Context, spec types.Object) (repositorySecureRefs, diag.Diagnostics) {
	var refs repositorySecureRefs
	if spec.IsNull() || spec.IsUnknown() {
		return refs, nil
	}

	var data RepositorySpecModel
	if d := spec.As(ctx, &data, basetypes.ObjectAsOptions{
		UnhandledNullAsEmpty:    true,
		UnhandledUnknownAsEmpty: true,
	}); d.HasError() {
		return refs, d
	}
	refs.token = data.TokenSecureName.ValueString()

	if data.Commit.IsNull() || data.Commit.IsUnknown() {
		return refs, nil
	}

	var commit RepositoryCommitModel
	if d := data.Commit.As(ctx, &commit, basetypes.ObjectAsOptions{
		UnhandledNullAsEmpty:    true,
		UnhandledUnknownAsEmpty: true,
	}); d.HasError() {
		return refs, d
	}
	refs.signingKey = commit.SigningKeySecureName.ValueString()

	return refs, nil
}

// repositorySpecSecureRefs sends the secure value names that the spec references.
// Grafana keeps a secure value that a request leaves out.
// Thus a name that the plan dropped must be removed on purpose.
func repositorySpecSecureRefs(ctx context.Context, plan, prior types.Object, dst *ProvisioningRepository) diag.Diagnostics {
	next, diags := repositorySecureRefsFromSpec(ctx, plan)
	if diags.HasError() {
		return diags
	}
	previous, diags := repositorySecureRefsFromSpec(ctx, prior)
	if diags.HasError() {
		return diags
	}

	dst.Secure.Token = secureValueFromRef(dst.Secure.Token, next.token, previous.token)
	dst.Secure.CommitSigningKey = secureValueFromRef(dst.Secure.CommitSigningKey, next.signingKey, previous.signingKey)

	return nil
}

func secureValueFromRef(current apicommon.InlineSecureValue, next, previous string) apicommon.InlineSecureValue {
	switch {
	case next != "":
		return apicommon.InlineSecureValue{Name: next}
	case previous != "":
		return apicommon.InlineSecureValue{Remove: true}
	default:
		return current
	}
}

// repositorySecureConflictValidator rejects a reference in the spec that conflicts
// with the deprecated `secure` block or with a connection.
type repositorySecureConflictValidator struct{}

func (v repositorySecureConflictValidator) Description(context.Context) string {
	return "Rejects a secure value reference that conflicts with the `secure` block or with `connection`."
}

func (v repositorySecureConflictValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v repositorySecureConflictValidator) ValidateResource(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var spec types.Object
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("spec"), &spec)...)
	var secure types.Object
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("secure"), &secure)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(validateRepositorySecureRefs(ctx, spec, secure)...)
}

func validateRepositorySecureRefs(ctx context.Context, spec, secure types.Object) diag.Diagnostics {
	var diags diag.Diagnostics
	if spec.IsNull() || spec.IsUnknown() {
		return diags
	}

	var data RepositorySpecModel
	if d := spec.As(ctx, &data, basetypes.ObjectAsOptions{
		UnhandledNullAsEmpty:    true,
		UnhandledUnknownAsEmpty: true,
	}); d.HasError() {
		return d
	}

	signingKeySet := false
	if !data.Commit.IsNull() && !data.Commit.IsUnknown() {
		var commit RepositoryCommitModel
		if d := data.Commit.As(ctx, &commit, basetypes.ObjectAsOptions{
			UnhandledNullAsEmpty:    true,
			UnhandledUnknownAsEmpty: true,
		}); d.HasError() {
			return d
		}
		signingKeySet = !commit.SigningKeySecureName.IsNull()
	}
	tokenSet := !data.TokenSecureName.IsNull()

	if tokenSet && !data.Connection.IsNull() {
		diags.AddAttributeError(
			path.Root("spec").AtName("token_secure_name"),
			"Conflicting token configuration",
			"`token_secure_name` cannot be set together with `connection`. Grafana creates the token from the connection.",
		)
	}

	if secure.IsNull() || secure.IsUnknown() {
		return diags
	}

	if tokenSet && hasSecureValueInput(secure.Attributes()["token"]) {
		diags.AddAttributeError(
			path.Root("spec").AtName("token_secure_name"),
			"Conflicting token configuration",
			"Set the token with `spec.token_secure_name` or with the deprecated `secure.token`, not both.",
		)
	}
	if signingKeySet && hasSecureValueInput(secure.Attributes()["commit_signing_key"]) {
		diags.AddAttributeError(
			path.Root("spec").AtName("commit").AtName("signing_key_secure_name"),
			"Conflicting signing key configuration",
			"Set the signing key with `spec.commit.signing_key_secure_name` or with the deprecated `secure.commit_signing_key`, not both.",
		)
	}

	return diags
}
