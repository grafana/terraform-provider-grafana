# Read unified settings from a source stack and copy them to a target stack,
# overlaying some values. Secret values are not readable; pass them separately.

provider "grafana" {
  alias = "source"
  url   = var.source_url
  auth  = var.source_token
}

provider "grafana" {
  alias = "target"
  url   = var.target_url
  auth  = var.target_token
}

variable "overlays" {
  type    = map(map(any))
  default = {}
}

data "grafana_apps_plugin_settings" "source" {
  provider   = grafana.source
  plugin_ids = ["grafana-pocsettings-app"]
}

resource "grafana_apps_generic_resource" "settings" {
  provider = grafana.target
  for_each = data.grafana_apps_plugin_settings.source.items

  manifest = {
    apiVersion = each.value.api_version
    kind       = each.value.kind
    metadata   = { name = each.value.name }
    spec = {
      enabled = each.value.enabled
      jsonData = merge(
        jsondecode(each.value.unmanaged_json_data),
        lookup(var.overlays, each.key, {}),
      )
    }
  }
}
