package appplatform

import (
	"context"
	"testing"

	apicommon "github.com/grafana/grafana/pkg/apimachinery/apis/common/v0alpha1"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/require"
)

func repositorySpecWithRefs(token, signingKey string, withConnection bool) types.Object {
	nullable := func(value string) types.String {
		if value == "" {
			return types.StringNull()
		}
		return types.StringValue(value)
	}

	commit := types.ObjectNull(repositoryCommitType.AttrTypes)
	if signingKey != "" {
		commit = types.ObjectValueMust(repositoryCommitType.AttrTypes, map[string]attr.Value{
			"single_resource_message_template": types.StringNull(),
			"enforce_template":                 types.BoolNull(),
			"signer_name":                      types.StringNull(),
			"signer_email":                     types.StringNull(),
			"signing_method":                   types.StringValue("ssh"),
			"signing_key_secure_name":          types.StringValue(signingKey),
			"smime_certificate":                types.StringNull(),
		})
	}

	connection := types.ObjectNull(repositoryConnectionType.AttrTypes)
	if withConnection {
		connection = types.ObjectValueMust(repositoryConnectionType.AttrTypes, map[string]attr.Value{
			"name": types.StringValue("my-connection"),
		})
	}

	return types.ObjectValueMust(repositorySpecType.AttrTypes, map[string]attr.Value{
		"title":             types.StringValue("repo"),
		"description":       types.StringNull(),
		"workflows":         types.ListNull(types.StringType),
		"sync":              types.ObjectNull(repositorySyncType.AttrTypes),
		"type":              types.StringValue("github"),
		"github":            types.ObjectNull(repositoryGitHubType.AttrTypes),
		"github_enterprise": types.ObjectNull(repositoryGitHubEnterpriseType.AttrTypes),
		"git":               types.ObjectNull(repositoryGitType.AttrTypes),
		"bitbucket":         types.ObjectNull(repositoryBitbucketType.AttrTypes),
		"gitlab":            types.ObjectNull(repositoryGitLabType.AttrTypes),
		"local":             types.ObjectNull(repositoryLocalType.AttrTypes),
		"connection":        connection,
		"webhook":           types.ObjectNull(repositoryWebhookType.AttrTypes),
		"branch":            types.ObjectNull(repositoryBranchType.AttrTypes),
		"pull_request":      types.ObjectNull(repositoryPullRequestType.AttrTypes),
		"commit":            commit,
		"token_secure_name": nullable(token),
	})
}

func TestRepositorySpecSecureRefsSetsNamesOnCreate(t *testing.T) {
	plan := repositorySpecWithRefs("github-pat", "signing-key", false)
	prior := types.ObjectNull(repositorySpecType.AttrTypes)

	repo := &ProvisioningRepository{}
	diags := repositorySpecSecureRefs(context.Background(), plan, prior, repo)
	require.False(t, diags.HasError())
	require.Equal(t, "github-pat", repo.Secure.Token.Name)
	require.Equal(t, "signing-key", repo.Secure.CommitSigningKey.Name)
	require.True(t, repo.Secure.WebhookSecret.IsZero())
}

func TestRepositorySpecSecureRefsRemovesNameThatThePlanDropped(t *testing.T) {
	prior := repositorySpecWithRefs("github-pat", "signing-key", false)
	plan := repositorySpecWithRefs("github-pat", "", false)

	repo := &ProvisioningRepository{}
	diags := repositorySpecSecureRefs(context.Background(), plan, prior, repo)
	require.False(t, diags.HasError())
	require.True(t, repo.Secure.CommitSigningKey.Remove)
	require.Equal(t, "github-pat", repo.Secure.Token.Name)
}

func TestRepositorySpecSecureRefsReplacesChangedName(t *testing.T) {
	prior := repositorySpecWithRefs("", "old-key", false)
	plan := repositorySpecWithRefs("", "new-key", false)

	repo := &ProvisioningRepository{}
	diags := repositorySpecSecureRefs(context.Background(), plan, prior, repo)
	require.False(t, diags.HasError())
	require.Equal(t, apicommon.InlineSecureValue{Name: "new-key"}, repo.Secure.CommitSigningKey)
}

func TestRepositorySpecSecureRefsKeepsValuesTheSpecNeverReferenced(t *testing.T) {
	prior := repositorySpecWithRefs("", "", true)
	plan := repositorySpecWithRefs("", "", true)

	repo := &ProvisioningRepository{}
	repo.Secure.Token = apicommon.InlineSecureValue{Name: "set-by-the-secure-block"}
	diags := repositorySpecSecureRefs(context.Background(), plan, prior, repo)
	require.False(t, diags.HasError())
	require.Equal(t, "set-by-the-secure-block", repo.Secure.Token.Name)
	require.True(t, repo.Secure.CommitSigningKey.IsZero())
}

func TestValidateRepositorySecureRefs(t *testing.T) {
	secureType := map[string]attr.Type{
		"token":              secureValueObjectType(),
		"webhook_secret":     secureValueObjectType(),
		"commit_signing_key": secureValueObjectType(),
	}
	secureWith := func(key string, value attr.Value) types.Object {
		values := map[string]attr.Value{
			"token":              types.MapNull(types.StringType),
			"webhook_secret":     types.MapNull(types.StringType),
			"commit_signing_key": types.MapNull(types.StringType),
		}
		values[key] = value
		return types.ObjectValueMust(secureType, values)
	}
	noSecure := types.ObjectNull(secureType)

	tests := map[string]struct {
		spec    types.Object
		secure  types.Object
		wantErr bool
	}{
		"token reference with a connection": {
			spec:    repositorySpecWithRefs("github-pat", "", true),
			secure:  noSecure,
			wantErr: true,
		},
		"token reference with the secure token": {
			spec:    repositorySpecWithRefs("github-pat", "", false),
			secure:  secureWith("token", secureInputObject(types.StringValue("other"), types.StringNull())),
			wantErr: true,
		},
		"signing key reference with the secure signing key": {
			spec:    repositorySpecWithRefs("", "signing-key", false),
			secure:  secureWith("commit_signing_key", secureInputObject(types.StringValue("other"), types.StringNull())),
			wantErr: true,
		},
		"signing key reference with the secure token": {
			spec:   repositorySpecWithRefs("", "signing-key", false),
			secure: secureWith("token", secureInputObject(types.StringValue("other"), types.StringNull())),
		},
		"signing key reference with a connection": {
			spec:   repositorySpecWithRefs("", "signing-key", true),
			secure: noSecure,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			diags := validateRepositorySecureRefs(context.Background(), tt.spec, tt.secure)
			require.Equal(t, tt.wantErr, diags.HasError())
		})
	}
}

func connectionSpecWithPrivateKeyRef(ref string) types.Object {
	privateKey := types.StringNull()
	if ref != "" {
		privateKey = types.StringValue(ref)
	}

	return types.ObjectValueMust(connectionSpecType.AttrTypes, map[string]attr.Value{
		"title":       types.StringValue("connection"),
		"description": types.StringNull(),
		"type":        types.StringValue("github"),
		"url":         types.StringNull(),
		"github": types.ObjectValueMust(connectionGitHubType.AttrTypes, map[string]attr.Value{
			"app_id":                  types.StringValue("1"),
			"installation_id":         types.StringValue("2"),
			"private_key_secure_name": privateKey,
		}),
	})
}

func TestConnectionSpecSecureRefs(t *testing.T) {
	ctx := context.Background()
	none := types.ObjectNull(connectionSpecType.AttrTypes)

	t.Run("sets the name on create", func(t *testing.T) {
		conn := &ProvisioningConnection{}
		diags := connectionSpecSecureRefs(ctx, connectionSpecWithPrivateKeyRef("app-key"), none, conn)
		require.False(t, diags.HasError())
		require.Equal(t, "app-key", conn.Secure.PrivateKey.Name)
		require.True(t, conn.Secure.Token.IsZero())
	})

	t.Run("removes a name that the plan dropped", func(t *testing.T) {
		conn := &ProvisioningConnection{}
		diags := connectionSpecSecureRefs(ctx, connectionSpecWithPrivateKeyRef(""), connectionSpecWithPrivateKeyRef("app-key"), conn)
		require.False(t, diags.HasError())
		require.True(t, conn.Secure.PrivateKey.Remove)
	})
}

func TestValidateConnectionPrivateKeyOnCreate(t *testing.T) {
	secureType := map[string]attr.Type{
		"private_key": secureValueObjectType(),
		"token":       secureValueObjectType(),
	}
	secureWithKey := types.ObjectValueMust(secureType, map[string]attr.Value{
		"private_key": secureInputObject(types.StringNull(), types.StringValue("pem")),
		"token":       types.MapNull(types.StringType),
	})
	secureWithoutKey := types.ObjectValueMust(secureType, map[string]attr.Value{
		"private_key": types.MapNull(types.StringType),
		"token":       types.MapNull(types.StringType),
	})
	noSecure := types.ObjectNull(secureType)

	tests := map[string]struct {
		spec    types.Object
		secure  types.Object
		wantErr bool
	}{
		"no key anywhere":            {spec: connectionSpecWithPrivateKeyRef(""), secure: noSecure, wantErr: true},
		"empty secure block":         {spec: connectionSpecWithPrivateKeyRef(""), secure: secureWithoutKey, wantErr: true},
		"reference in the spec":      {spec: connectionSpecWithPrivateKeyRef("app-key"), secure: noSecure},
		"key in the secure block":    {spec: connectionSpecWithPrivateKeyRef(""), secure: secureWithKey},
		"secure block not yet known": {spec: connectionSpecWithPrivateKeyRef(""), secure: types.ObjectUnknown(secureType)},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			diags := validateConnectionPrivateKeyOnCreate(context.Background(), tt.spec, tt.secure)
			require.Equal(t, tt.wantErr, diags.HasError())
		})
	}
}

func TestValidateConnectionSecureRefsRejectsSecurePrivateKey(t *testing.T) {
	secure := types.ObjectValueMust(
		map[string]attr.Type{
			"private_key": secureValueObjectType(),
			"token":       secureValueObjectType(),
		},
		map[string]attr.Value{
			"private_key": secureInputObject(types.StringNull(), types.StringValue("pem")),
			"token":       types.MapNull(types.StringType),
		},
	)

	diags := validateConnectionSecureRefs(context.Background(), connectionSpecWithPrivateKeyRef("app-key"), secure)
	require.True(t, diags.HasError())
}
