package common

import (
	"context"
	"fmt"

	"github.com/grafana/authlib/claims"
	"github.com/hashicorp/terraform-plugin-framework/diag"
)

// AppPlatformNamespace resolves the provider's target namespace. Cloud discovery
// takes precedence over org_id (which defaults to 1 even for Cloud stacks).
func (c *Client) AppPlatformNamespace(ctx context.Context) (string, diag.Diagnostics) {
	return c.AppPlatformNamespaceWithOrg(ctx, func(context.Context) (int64, error) { return c.GrafanaOrgID, nil })
}

// AppPlatformNamespaceWithOrg resolves the self-hosted organization only if no Cloud stack was selected.
func (c *Client) AppPlatformNamespaceWithOrg(ctx context.Context, selfHostedOrg func(context.Context) (int64, error)) (string, diag.Diagnostics) {
	var diags diag.Diagnostics
	if c == nil || c.GrafanaAppPlatformAPI == nil {
		diags.AddError("Failed to resolve namespace", "provider client is not configured")
		return "", diags
	}

	stackID, discoveryErr := c.GrafanaAppPlatformAPI.DiscoverGrafanaStackID(ctx)
	switch {
	case discoveryErr == nil && stackID > 0:
		if c.GrafanaStackID > 0 && c.GrafanaStackID != stackID {
			diags.AddError("Stack ID mismatch", fmt.Sprintf("The provider `stack_id` is %d but the Grafana instance reports stack %d via `/bootdata`. Remove the provider `stack_id` to use autodiscovery, or correct it to match the instance.", c.GrafanaStackID, stackID))
			return "", diags
		}
		return claims.CloudNamespaceFormatter(stackID), diags
	case c.GrafanaStackID > 0:
		return claims.CloudNamespaceFormatter(c.GrafanaStackID), diags
	}
	org, err := selfHostedOrg(ctx)
	switch {
	case err != nil:
		diags.AddError("Failed to resolve namespace", err.Error())
	case org > 0:
		return claims.OrgNamespaceFormatter(org), diags
	default:
		diags.AddError("Failed to resolve namespace", fmt.Sprintf("Failed to autodiscover the Grafana Cloud stack namespace from `/bootdata`: %v. Set either provider-level `org_id` or `stack_id` explicitly.", discoveryErr))
	}
	return "", diags
}
