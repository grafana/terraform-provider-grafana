package grafana

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"time"

	goapi "github.com/grafana/grafana-openapi-client-go/client"
	"github.com/grafana/grafana-openapi-client-go/client/folders"
	"github.com/grafana/grafana-openapi-client-go/client/search"
	"github.com/grafana/grafana-openapi-client-go/models"

	"github.com/grafana/terraform-provider-grafana/v5/internal/common"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/retry"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
)

var folderUIDValidation = validation.StringMatch(regexp.MustCompile(`^[a-zA-Z0-9\-\_]+$`), "folder UIDs can only be alphanumeric, dashes, or underscores")

func resourceFolder() *common.Resource {
	schema := &schema.Resource{

		Description: `
This resource uses Grafana's legacy folder API, which has no concept of folder ownership. To
assign a folder to a team ("team folders"), use ` + "`grafana_apps_folder_folder_v1`" + ` instead,
which manages folders through the App Platform API and supports ` + "`metadata.owner_references`" + `.
That resource's documentation includes a guide for moving an existing folder over without
recreating it.

To set the owning team without changing folder permissions on the legacy API, use the [grafana_folder_owner resource](https://registry.terraform.io/providers/grafana/grafana/latest/docs/resources/folder_owner).

* [Official documentation](https://grafana.com/docs/grafana/latest/dashboards/manage-dashboards/)
* [HTTP API](https://grafana.com/docs/grafana/latest/developer-resources/api-reference/http-api/folder/)
`,

		CreateContext: common.WithFolderMutex[schema.CreateContextFunc](CreateFolder),
		DeleteContext: common.WithFolderMutex[schema.DeleteContextFunc](DeleteFolder),
		ReadContext:   ReadFolder,
		UpdateContext: common.WithFolderMutex[schema.UpdateContextFunc](UpdateFolder),
		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughContext,
		},

		Schema: map[string]*schema.Schema{
			"org_id": orgIDAttribute(),
			"uid": {
				Type:         schema.TypeString,
				Computed:     true,
				Optional:     true,
				ForceNew:     true,
				Description:  "Unique identifier.",
				ValidateFunc: folderUIDValidation,
			},
			"title": {
				Type:        schema.TypeString,
				Required:    true,
				Description: "The title of the folder.",
			},
			"url": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The full URL of the folder.",
			},
			"prevent_destroy_if_not_empty": {
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     false,
				Description: "Prevent deletion of the folder if it is not empty (contains dashboards or alert rules). This feature requires Grafana 10.2 or later.",
			},
			"parent_folder_uid": {
				Type:     schema.TypeString,
				Optional: true,
				Description: "The uid of the parent folder. " +
					"If set, the folder will be nested. " +
					"If not set, the folder will be created in the root folder. " +
					"Note: This requires the nestedFolders feature flag to be enabled on your Grafana instance.",
			},
		},
	}

	return common.NewLegacySDKResource(
		common.CategoryGrafanaOSS,
		"grafana_folder",
		orgResourceIDString("uid"),
		schema,
	).WithLister(listerFunctionOrgResource(listFolders))
}

func listFolders(ctx context.Context, client *goapi.GrafanaHTTPAPI, orgID int64) ([]string, error) {
	return listDashboardOrFolder(client, orgID, "dash-folder")
}

func CreateFolder(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	client, orgID := OAPIClientFromNewOrgResource(meta, d)

	var body models.CreateFolderCommand
	if title := d.Get("title").(string); title != "" {
		body.Title = title
	}

	if uid, ok := d.GetOk("uid"); ok {
		body.UID = uid.(string)
	}

	if parentUID, ok := d.GetOk("parent_folder_uid"); ok {
		err := retry.RetryContext(ctx, 2*time.Minute, func() *retry.RetryError {
			parentFolder, err := client.Folders.GetFolderByUID(parentUID.(string))
			if err != nil {
				return retry.RetryableError(err)
			}

			body.ParentUID = parentFolder.Payload.UID
			return nil
		})

		if err != nil {
			return diag.Errorf("failed to find parent folder '%s': %s", parentUID, err)
		}
	}

	resp, err := client.Folders.CreateFolder(&body)
	if err != nil {
		return diag.Errorf("failed to create folder: %s", err)
	}

	folder := resp.GetPayload()
	d.SetId(MakeOrgResourceID(orgID, folder.UID))

	return ReadFolder(ctx, d, meta)
}

func UpdateFolder(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	client, orgID, idStr := OAPIClientFromExistingOrgResource(meta, d.Id())

	idStr, err := migrateFolderNumericID(client, d, orgID, idStr)
	if err != nil {
		return diag.FromErr(err)
	}

	response, err := client.Folders.GetFolderByUID(idStr)
	if err != nil {
		return diag.Errorf("failed to get folder %s: %s", idStr, err)
	}
	folder := response.Payload

	if d.HasChange("parent_folder_uid") {
		parentUID, ok := d.GetOk("parent_folder_uid")
		if !ok {
			// If the parent folder UID is not set, we can just clear it
			folder.ParentUID = ""
		} else {
			err := retry.RetryContext(ctx, 2*time.Minute, func() *retry.RetryError {
				parentFolder, err := client.Folders.GetFolderByUID(parentUID.(string))
				if err != nil {
					return retry.RetryableError(err)
				}
				folder.ParentUID = parentFolder.Payload.UID
				return nil
			})

			if err != nil {
				return diag.Errorf("failed to find parent folder '%s': %s", parentUID, err)
			}
		}
		body := models.MoveFolderCommand{
			ParentUID: folder.ParentUID,
		}
		if _, err := client.Folders.MoveFolder(folder.UID, &body); err != nil {
			return diag.FromErr(err)
		}
	}

	body := models.UpdateFolderCommand{
		Overwrite: true,
		Title:     d.Get("title").(string),
	}

	if _, err := client.Folders.UpdateFolder(folder.UID, &body); err != nil {
		return diag.FromErr(err)
	}

	return ReadFolder(ctx, d, meta)
}

func ReadFolder(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	metaClient := meta.(*common.Client)
	client, orgID, idStr := OAPIClientFromExistingOrgResource(meta, d.Id())

	idStr, err := migrateFolderNumericID(client, d, orgID, idStr)
	if err != nil {
		return diag.FromErr(err)
	}

	response, err := client.Folders.GetFolderByUID(idStr)
	if err, shouldReturn := common.CheckReadError("folder", d, err); shouldReturn {
		return err
	}
	folder := response.Payload

	d.SetId(MakeOrgResourceID(orgID, folder.UID))
	d.Set("org_id", strconv.FormatInt(orgID, 10))
	d.Set("title", folder.Title)
	d.Set("uid", folder.UID)
	d.Set("url", metaClient.GrafanaSubpath(folder.URL))
	d.Set("parent_folder_uid", folder.ParentUID)

	return nil
}

func DeleteFolder(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	client, orgID, uid := OAPIClientFromExistingOrgResource(meta, d.Id())

	uid, err := migrateFolderNumericID(client, d, orgID, uid)
	if err != nil {
		return diag.FromErr(err)
	}

	deleteParams := folders.NewDeleteFolderParams().WithFolderUID(uid)
	if d.Get("prevent_destroy_if_not_empty").(bool) {
		searchParams := search.NewSearchParams().WithFolderUIDs([]string{uid})
		searchResp, err := client.Search.Search(searchParams)
		if err != nil {
			return diag.Errorf("failed to search for dashboards in folder: %s", err)
		}
		if len(searchResp.GetPayload()) > 0 {
			var dashboardAndFolderNames []string
			for _, dashboard := range searchResp.GetPayload() {
				dashboardAndFolderNames = append(dashboardAndFolderNames, dashboard.Title)
			}
			return diag.Errorf("folder %s is not empty and prevent_destroy_if_not_empty is set. It contains the following dashboards and/or folders: %v", uid, dashboardAndFolderNames)
		}
	} else {
		// If we're not preventing destroys, then we can force delete folders that have alert rules
		force := true
		deleteParams.WithForceDeleteRules(&force)
	}

	_, err = client.Folders.DeleteFolder(deleteParams)
	diag, _ := common.CheckReadError("folder", d, err)
	return diag
}

func ValidateFolderConfigJSON(configI any, k string) ([]string, []error) {
	configJSON := configI.(string)
	configMap := map[string]any{}
	err := json.Unmarshal([]byte(configJSON), &configMap)
	if err != nil {
		return nil, []error{err}
	}
	return nil, nil
}

func NormalizeFolderConfigJSON(configI any) string {
	configJSON := configI.(string)

	configMap := map[string]any{}
	err := json.Unmarshal([]byte(configJSON), &configMap)
	if err != nil {
		// The validate function should've taken care of this.
		return ""
	}

	// Some properties are managed by this provider and are thus not
	// significant when included in the JSON.
	delete(configMap, "id")
	delete(configMap, "version")

	ret, err := json.Marshal(configMap)
	if err != nil {
		// Should never happen.
		return configJSON
	}

	return string(ret)
}

// migrateFolderNumericID migrates legacy numeric folder IDs to UIDs, and sets the resource ID in the Terraform state.
// GetFolderByID was removed in the Grafana v13 client, so we resolve
// numeric IDs by listing folders and matching on the deprecated ID field.
func migrateFolderNumericID(client *goapi.GrafanaHTTPAPI, d *schema.ResourceData, orgID int64, idStr string) (string, error) {
	numericalID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		// fallback to the id passed.
		return idStr, nil
	}

	uid, err := resolveFolderNumericID(client, numericalID)
	if err != nil {
		return "", err
	}

	d.SetId(MakeOrgResourceID(orgID, uid))

	return uid, nil
}

// resolveFolderNumericID attempts to resolve a numeric folder ID to a UID by listing all folders and matching on the numeric ID.
// This is because the API endpoint for getting a folder by ID was removed in Grafana v13.
// In theory this is run once per folder resource during the upgrade process, so the performance impact should be minimal.
func resolveFolderNumericID(client *goapi.GrafanaHTTPAPI, numericalID int64) (string, error) {
	var (
		page  int64 = 1
		limit int64 = 1000 // actual server limit is 100k
	)

	for {
		resp, err := client.Folders.GetFolders(folders.NewGetFoldersParams().WithPage(&page).WithLimit(&limit))
		if err != nil {
			return "", fmt.Errorf("failed to resolve numeric folder ID %d: %w", numericalID, err)
		}

		for _, f := range resp.Payload {
			if f.ID == numericalID {
				return f.UID, nil
			}
		}

		if len(resp.Payload) == 0 {
			break
		}

		page++
	}

	return "", fmt.Errorf("folder with numeric ID %d not found, it may have been deleted", numericalID)
}
