package generic

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/grafana/terraform-provider-grafana/v4/internal/common"
)

// Prototype data source for unified plugin settings (hackathon 19).
// It reads every app plugin's settings object through the per-plugin settings API
// (/apis/<pluginId>/v0alpha1/namespaces/<ns>/app/instance). Plugins are discovered
// from the plugins.grafana.app Meta kind unless plugin_ids is set.

const (
	pluginSettingsDataSourceName = "grafana_apps_plugin_settings"
	pluginSettingsVersion        = "v0alpha1"
	pluginSettingsKind           = "Settings"
	pluginSettingsInstance       = "instance"

	annoManagedKeys    = "settings.grafana.app/managed-keys"
	annoManagedSecrets = "settings.grafana.app/managed-secrets"
	annoManagedBy      = "grafana.app/managedBy"
	annoManagerID      = "grafana.app/managerId"
)

var PluginSettingsDataSource = common.NewDataSource(
	common.CategoryGrafanaApps,
	pluginSettingsDataSourceName,
	&pluginSettingsDataSource{},
)

var pluginSettingsItemType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"api_version":         types.StringType,
	"kind":                types.StringType,
	"name":                types.StringType,
	"enabled":             types.BoolType,
	"json_data":           types.StringType,
	"unmanaged_json_data": types.StringType,
	"managed_keys":        types.ListType{ElemType: types.StringType},
	"managed_secrets":     types.ListType{ElemType: types.StringType},
	"secure_keys":         types.ListType{ElemType: types.StringType},
	"managed_by":          types.StringType,
	"manager_id":          types.StringType,
}}

type pluginSettingsDataSource struct {
	client *common.Client
}

type pluginSettingsModel struct {
	PluginIDs   types.List   `tfsdk:"plugin_ids"`
	Namespace   types.String `tfsdk:"namespace"`
	Items       types.Map    `tfsdk:"items"`
	Unavailable types.List   `tfsdk:"unavailable"`
}

func (d *pluginSettingsDataSource) Metadata(_ context.Context, _ datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = pluginSettingsDataSourceName
}

func (d *pluginSettingsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "**Prototype.** Reads unified app plugin settings from the per-plugin App Platform settings API " +
			"(`/apis/<pluginId>/v0alpha1/namespaces/<ns>/app/instance`). Use it to copy settings to another stack, " +
			"for example with `grafana_apps_generic_resource`. Secret values are never returned, only their key names.",
		Attributes: map[string]schema.Attribute{
			"plugin_ids": schema.ListAttribute{
				Optional:    true,
				ElementType: types.StringType,
				Description: "App plugin IDs to read. When unset, all installed app plugins are discovered from `plugins.grafana.app` `Meta` objects.",
			},
			"namespace": schema.StringAttribute{
				Computed:    true,
				Description: "Namespace the settings were read from.",
			},
			"items": schema.MapAttribute{
				Computed:    true,
				ElementType: pluginSettingsItemType,
				Description: "Settings by plugin ID. `json_data` and `unmanaged_json_data` are JSON strings (use `jsondecode`); " +
					"`unmanaged_json_data` omits the keys listed in `managed_keys`, so it is safe to copy.",
			},
			"unavailable": schema.ListAttribute{
				Computed:    true,
				ElementType: types.StringType,
				Description: "Plugin IDs whose settings API was not reachable (not served, not found or forbidden).",
			},
		},
	}
}

func (d *pluginSettingsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*common.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected data source configure type", fmt.Sprintf("Expected *common.Client, got: %T.", req.ProviderData))
		return
	}
	if client.GrafanaAppPlatformAPI == nil {
		resp.Diagnostics.AddError("Grafana App Platform API client not configured",
			"The grafana provider must be configured with `url` and `auth` to use App Platform data sources.")
		return
	}
	d.client = client
}

func (d *pluginSettingsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var model pluginSettingsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}

	namespace, diags := (&genericResource{client: d.client}).resolveNamespace(ctx)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	var pluginIDs []string
	if !model.PluginIDs.IsNull() && !model.PluginIDs.IsUnknown() {
		resp.Diagnostics.Append(model.PluginIDs.ElementsAs(ctx, &pluginIDs, false)...)
		if resp.Diagnostics.HasError() {
			return
		}
	} else {
		ids, err := d.listAppPluginIDs(ctx, namespace)
		if err != nil {
			resp.Diagnostics.AddError("Failed to list app plugins", err.Error())
			return
		}
		pluginIDs = ids
	}

	items := map[string]attr.Value{}
	unavailable := []string{}
	for _, id := range pluginIDs {
		item, found, err := d.readSettings(ctx, namespace, id)
		if err != nil {
			resp.Diagnostics.AddError(fmt.Sprintf("Failed to read settings for %q", id), err.Error())
			return
		}
		if !found {
			unavailable = append(unavailable, id)
			continue
		}
		obj, diags := types.ObjectValue(pluginSettingsItemType.AttrTypes, item)
		resp.Diagnostics.Append(diags...)
		items[id] = obj
	}

	itemsValue, diags := types.MapValue(pluginSettingsItemType, items)
	resp.Diagnostics.Append(diags...)
	unavailableValue, diags := types.ListValueFrom(ctx, types.StringType, unavailable)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	model.Namespace = types.StringValue(namespace)
	model.Items = itemsValue
	model.Unavailable = unavailableValue
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

// listAppPluginIDs lists installed app plugins from plugins.grafana.app Meta objects.
func (d *pluginSettingsDataSource) listAppPluginIDs(ctx context.Context, namespace string) ([]string, error) {
	plural, err := d.client.GrafanaAppPlatformAPI.ResolvePlural(ctx, "plugins.grafana.app", pluginSettingsVersion, "Meta")
	if err != nil {
		return nil, err
	}
	body, status, err := d.get(ctx, fmt.Sprintf("/apis/plugins.grafana.app/%s/namespaces/%s/%s", pluginSettingsVersion, namespace, plural))
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("listing %s returned status %d: %s", plural, status, body)
	}

	var list struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Spec struct {
				PluginJSON struct {
					ID   string `json:"id"`
					Type string `json:"type"`
				} `json:"pluginJson"`
			} `json:"spec"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("failed to decode Meta list: %w", err)
	}

	ids := []string{}
	for _, m := range list.Items {
		if m.Spec.PluginJSON.Type != "app" {
			continue
		}
		id := m.Spec.PluginJSON.ID
		if id == "" {
			id = m.Metadata.Name
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}

// readSettings reads one plugin's settings object. found is false when the plugin's
// settings API is not served or the caller may not read it.
func (d *pluginSettingsDataSource) readSettings(ctx context.Context, namespace, pluginID string) (map[string]attr.Value, bool, error) {
	body, status, err := d.get(ctx, fmt.Sprintf("/apis/%s/%s/namespaces/%s/app/%s", pluginID, pluginSettingsVersion, namespace, pluginSettingsInstance))
	if err != nil {
		return nil, false, err
	}
	switch status {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusForbidden, http.StatusServiceUnavailable:
		return nil, false, nil
	default:
		return nil, false, fmt.Errorf("status %d: %s", status, body)
	}

	var obj struct {
		Metadata struct {
			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
		Spec struct {
			Enabled  bool           `json:"enabled"`
			JSONData map[string]any `json:"jsonData"`
		} `json:"spec"`
		Secure map[string]any `json:"secure"`
	}
	if err := json.Unmarshal(body, &obj); err != nil {
		return nil, false, fmt.Errorf("failed to decode settings: %w", err)
	}

	annotations := obj.Metadata.Annotations
	managedKeys := jsonStringArray(annotations[annoManagedKeys])
	managedSecrets := jsonStringArray(annotations[annoManagedSecrets])

	jsonData := obj.Spec.JSONData
	if jsonData == nil {
		jsonData = map[string]any{}
	}
	unmanaged := make(map[string]any, len(jsonData))
	for k, v := range jsonData {
		unmanaged[k] = v
	}
	for _, k := range managedKeys {
		delete(unmanaged, k)
	}

	secureKeys := make([]string, 0, len(obj.Secure))
	for k := range obj.Secure {
		secureKeys = append(secureKeys, k)
	}
	sort.Strings(secureKeys)

	jsonDataStr, err := json.Marshal(jsonData)
	if err != nil {
		return nil, false, err
	}
	unmanagedStr, err := json.Marshal(unmanaged)
	if err != nil {
		return nil, false, err
	}

	return map[string]attr.Value{
		"api_version":         types.StringValue(pluginID + "/" + pluginSettingsVersion),
		"kind":                types.StringValue(pluginSettingsKind),
		"name":                types.StringValue(pluginSettingsInstance),
		"enabled":             types.BoolValue(obj.Spec.Enabled),
		"json_data":           types.StringValue(string(jsonDataStr)),
		"unmanaged_json_data": types.StringValue(string(unmanagedStr)),
		"managed_keys":        stringList(managedKeys),
		"managed_secrets":     stringList(managedSecrets),
		"secure_keys":         stringList(secureKeys),
		"managed_by":          types.StringValue(annotations[annoManagedBy]),
		"manager_id":          types.StringValue(annotations[annoManagerID]),
	}, true, nil
}

// get performs a GET against the Grafana URL and returns the status instead of failing on non-2xx.
func (d *pluginSettingsDataSource) get(ctx context.Context, path string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.client.GrafanaSubpath(path), nil)
	if err != nil {
		return nil, 0, err
	}
	resp, err := d.client.GrafanaHTTPClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return body, resp.StatusCode, err
}

func jsonStringArray(s string) []string {
	out := []string{}
	if s == "" {
		return out
	}
	_ = json.Unmarshal([]byte(s), &out)
	return out
}

func stringList(values []string) types.List {
	elems := make([]attr.Value, 0, len(values))
	for _, v := range values {
		elems = append(elems, types.StringValue(v))
	}
	return types.ListValueMust(types.StringType, elems)
}
