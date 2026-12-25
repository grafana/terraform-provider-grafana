package grafana

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"

	goapi "github.com/grafana/grafana-openapi-client-go/client"
	"github.com/grafana/grafana-openapi-client-go/client/search"
	"github.com/grafana/grafana-openapi-client-go/models"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"

	"github.com/grafana/terraform-provider-grafana/v5/internal/common"
)

const dashboardAPIGroup = "dashboard.grafana.app"

var dashboardAPIVersionRegexp = regexp.MustCompile(`^v[0-9]+((alpha|beta)[0-9]+)?$`)

func datasourceDashboard() *common.DataSource {
	schema := &schema.Resource{
		Description: `
* [Official documentation](https://grafana.com/docs/grafana/latest/dashboards/)
* [Dashboard HTTP API](https://grafana.com/docs/grafana/latest/developers/http_api/dashboard/)
`,
		ReadContext: dataSourceDashboardRead,
		Schema: map[string]*schema.Schema{
			"org_id": orgIDAttribute(),
			"dashboard_id": {
				Type:         schema.TypeInt,
				Optional:     true,
				Default:      -1,
				ExactlyOneOf: []string{"dashboard_id", "uid"},
				Description:  "The numerical ID of the Grafana dashboard. Specify either this or `uid`.",
			},
			"uid": {
				Type:         schema.TypeString,
				Optional:     true,
				Default:      "",
				ExactlyOneOf: []string{"dashboard_id", "uid"},
				Description:  "The uid of the Grafana dashboard. Specify either this or `dashboard_id`.",
			},
			"api_version": {
				Type:         schema.TypeString,
				Optional:     true,
				ValidateFunc: validation.StringMatch(dashboardAPIVersionRegexp, "must be a version such as `v2` or `v2beta1`"),
				Description: "The dashboard API version to read the dashboard in, such as `v2`. " +
					"Set this for dashboards that use tabs or other features of the v2 schema: the classic model, which is returned by default, can't represent them. " +
					"When set, `config_json` has the Kubernetes-style shape (`apiVersion`, `kind`, `metadata` and `spec`), which the `grafana_dashboard` resource accepts on Grafana 13 and later. " +
					"The Grafana instance must serve the given version.",
			},
			"config_json": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The complete dashboard model JSON. Its shape depends on `api_version`.",
			},
			"version": {
				Type:        schema.TypeInt,
				Computed:    true,
				Description: "The numerical version of the Grafana dashboard.",
			},
			"title": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The title of the Grafana dashboard.",
			},
			"folder_uid": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The UID of the folder where the Grafana dashboard is found.",
			},
			"is_starred": {
				Type:        schema.TypeBool,
				Computed:    true,
				Description: "Whether or not the Grafana dashboard is starred. Starred Dashboards will show up on your own Home Dashboard by default, and are a convenient way to mark Dashboards that you’re interested in.",
			},
			"slug": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "URL slug of the dashboard (deprecated).",
			},
			"url": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The full URL of the dashboard.",
			},
		},
	}
	return common.NewLegacySDKDataSource(common.CategoryGrafanaOSS, "grafana_dashboard", schema)
}

func dataSourceDashboardRead(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	metaClient := meta.(*common.Client)
	client, orgID := OAPIClientFromNewOrgResource(meta, d)

	// get UID from ID if specified
	id := d.Get("dashboard_id").(int)
	uid := d.Get("uid").(string)
	var isStarred bool
	if uid == "" {
		if id < 1 {
			return diag.FromErr(fmt.Errorf("must specify either `dashboard_id` or `uid`"))
		}
		// The search hit already carries the starred flag, so no second lookup here.
		hit, err := getDashboardByID(client, int64(id))
		if err != nil {
			return diag.FromErr(err)
		}
		uid, isStarred = hit.UID, hit.IsStarred
	} else {
		isStarred = dashboardIsStarred(ctx, client, uid)
	}

	apiVersion := d.Get("api_version").(string)
	resp, err := readDashboardByUID(ctx, client, uid, apiVersion)
	if err != nil {
		return diag.FromErr(err)
	}
	dashboard := resp.GetPayload()
	model := dashboard.Dashboard.(map[string]any)
	configJSON := model
	if apiVersion != "" {
		// Older Grafana versions ignore the parameter and return the classic model.
		if got := dashboard.Meta.APIVersion; got != apiVersion {
			return diag.Errorf("requested dashboard %q in API version %q, but Grafana returned version %q: check that this Grafana version serves %q", uid, apiVersion, got, apiVersion)
		}
		configJSON = kubernetesStyleDashboard(apiVersion, uid, model)
	}

	d.SetId(MakeOrgResourceID(orgID, uid))
	d.Set("uid", model["uid"].(string))
	d.Set("dashboard_id", int64(model["id"].(float64)))
	configJSONBytes, err := json.Marshal(configJSON)
	if err != nil {
		return diag.FromErr(err)
	}
	d.Set("config_json", string(configJSONBytes))
	d.Set("version", int64(model["version"].(float64)))
	d.Set("title", model["title"].(string))
	d.Set("folder_uid", dashboard.Meta.FolderUID)
	d.Set("is_starred", isStarred)
	d.Set("slug", dashboard.Meta.Slug)
	d.Set("url", metaClient.GrafanaSubpath(dashboard.Meta.URL))

	return nil
}

// kubernetesStyleDashboard wraps a dashboard returned by the dashboard API into the
// shape that the grafana_dashboard resource takes for API versions such as v2.
// The API adds id, uid and version to the spec. They are not part of it.
func kubernetesStyleDashboard(apiVersion, uid string, model map[string]any) map[string]any {
	spec := make(map[string]any, len(model))
	for k, v := range model {
		if k != "id" && k != "uid" && k != "version" {
			spec[k] = v
		}
	}
	return map[string]any{
		"apiVersion": dashboardAPIGroup + "/" + apiVersion,
		"kind":       "Dashboard",
		"metadata":   map[string]any{"name": uid},
		"spec":       spec,
	}
}

// dashboardIsStarred reports whether the authenticated user starred the dashboard.
// The dashboard API stopped returning this in Grafana 13, so it comes from the
// search API, which still reports it per hit. A search that fails or does not see
// the dashboard is logged and reported as "not starred": this one attribute is not
// worth failing the whole read over.
func dashboardIsStarred(ctx context.Context, client *goapi.GrafanaHTTPAPI, uid string) bool {
	searchType := "dash-db"
	params := search.NewSearchParams().WithContext(ctx).WithType(&searchType).WithDashboardUIDs([]string{uid})
	resp, err := client.Search.Search(params)
	if err != nil {
		tflog.Warn(ctx, "failed to search for dashboard, reporting is_starred as false", map[string]any{"uid": uid, "error": err.Error()})
		return false
	}
	for _, d := range resp.GetPayload() {
		if d.UID == uid {
			return d.IsStarred
		}
	}

	tflog.Warn(ctx, "dashboard is missing from search results, reporting is_starred as false", map[string]any{"uid": uid})
	return false
}

func getDashboardByID(client *goapi.GrafanaHTTPAPI, id int64) (*models.Hit, error) {
	searchType := "dash-db"
	params := search.NewSearchParams().WithType(&searchType).WithDashboardIds([]int64{id})
	resp, err := client.Search.Search(params)
	if err != nil {
		return nil, err
	}
	for _, d := range resp.GetPayload() {
		if d.ID == id {
			return d, nil
		}
	}
	return nil, fmt.Errorf("no dashboard with id %d", id)
}
