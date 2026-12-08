package grafana

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/grafana/terraform-provider-grafana/v5/internal/common"
)

func grafanaClientResourceValidation(d *schema.ResourceData, m any) error {
	if m.(*common.Client).GrafanaAPI == nil {
		return fmt.Errorf("the Grafana client is required for this resource. Set the auth and url provider attributes")
	}
	return nil
}

func grafanaOrgIDResourceValidation(d *schema.ResourceData, m any) error {
	orgID, ok := d.GetOk("org_id")
	orgIDStr, orgIDOk := orgID.(string)
	if ok && orgIDOk && orgIDStr != "" && orgIDStr != "0" && m.(*common.Client).GrafanaAPIConfig.APIKey != "" {
		return fmt.Errorf("org_id is only supported with basic auth. API keys are already org-scoped")
	}
	return nil
}

func addValidationToSchema(r *schema.Resource) {
	if r == nil {
		return
	}
	createFn := r.CreateContext
	readFn := r.ReadContext
	updateFn := r.UpdateContext
	deleteFn := r.DeleteContext

	r.ReadContext = func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
		if err := grafanaClientResourceValidation(d, m); err != nil {
			return diag.FromErr(err)
		}
		return readFn(ctx, d, m)
	}
	if updateFn != nil {
		r.UpdateContext = func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			if err := grafanaClientResourceValidation(d, m); err != nil {
				return diag.FromErr(err)
			}
			return updateFn(ctx, d, m)
		}
	}
	if deleteFn != nil {
		r.DeleteContext = func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			if err := grafanaClientResourceValidation(d, m); err != nil {
				return diag.FromErr(err)
			}
			return deleteFn(ctx, d, m)
		}
	}
	if createFn != nil {
		r.CreateContext = func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			if err := grafanaClientResourceValidation(d, m); err != nil {
				return diag.FromErr(err)
			}
			// Only check `org_id` on create. Some resources will have it set by the API on reads, even in a token (org-scoped) context
			if err := grafanaOrgIDResourceValidation(d, m); err != nil {
				return diag.FromErr(err)
			}
			return createFn(ctx, d, m)
		}
	}
}

func addValidationToDataSources(dataSources ...*common.DataSource) []*common.DataSource {
	for _, d := range dataSources {
		addValidationToSchema(d.Schema)
	}
	return dataSources
}

func addValidationToResources(resources ...*common.Resource) []*common.Resource {
	for _, r := range resources {
		addValidationToSchema(r.Schema)
	}
	return resources
}

var DataSources = addValidationToDataSources(
	datasourceDashboard(),
	datasourceDashboards(),
	datasourceDatasource(),
	datasourceFolder(),
	datasourceFolderPermission(),
	datasourceFolders(),
	datasourceLibraryPanel(),
	datasourceLibraryPanels(),
	datasourceUser(),
	datasourceUsers(),
	datasourceOrganizationUser(),
	datasourceRole(),
	datasourceServiceAccount(),
	datasourceTeam(),
	datasourceTeams(),
	datasourceOrganization(),
	datasourceOrganizationPreferences(),
)

var Resources = addValidationToResources(
	makeResourceFolderPermissionItem(),
	makeResourceDashboardPermissionItem(),
	makeResourceDatasourcePermissionItem(),
	makeResourceDataSourceConfigLBACRules(),
	makeResourceRoleAssignmentItem(),
	makeResourceServiceAccountPermissionItem(),
	makeResourceAnnotation(),
	resourceContactPoint(),
	resourceDashboard(),
	resourcePublicDashboard(),
	makeResourceDashboardPermission(),
	resourceDataSource(),
	resourceDataSourceConfig(),
	resourceDataSourceCacheConfig(),
	resourceDatasourcePermission(),
	resourceFolder(),
	makeResourceFolderOwner(),
	makeResourceFolderPermission(),
	resourceLibraryPanel(),
	resourceMessageTemplate(),
	resourceMuteTiming(),
	resourceNotificationPolicy(),
	resourceOrganization(),
	resourceOrganizationPreferences(),
	resourcePlaylist(),
	makeResourceReport(),
	resourceRole(),
	resourceRoleAssignment(),
	resourceRuleGroup(),
	makeResourceTeam(),
	resourceTeamExternalGroup(),
	resourceServiceAccountToken(),
	resourceServiceAccountRotatingToken(),
	resourceServiceAccount(),
	resourceServiceAccountPermission(),
	resourceSSOSettings(),
	makeResourceSCIMConfig(),
	resourceUser(),
)
