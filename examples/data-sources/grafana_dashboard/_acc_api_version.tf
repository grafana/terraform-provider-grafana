resource "grafana_dashboard" "source" {
  config_json = jsonencode({
    apiVersion = "dashboard.grafana.app/v2"
    kind       = "Dashboard"
    metadata   = { name = "test-ds-dashboard-v2" }
    spec = {
      title       = "Tabs"
      annotations = []
      cursorSync  = "Off"
      links       = []
      preload     = false
      tags        = []
      variables   = []
      timeSettings = {
        autoRefresh          = ""
        autoRefreshIntervals = ["5s", "1m"]
        fiscalYearStartMonth = 0
        from                 = "now-6h"
        hideTimepicker       = false
        to                   = "now"
      }
      elements = {
        "panel-1" = {
          kind = "Panel"
          spec = {
            id          = 1
            title       = "Requests"
            description = ""
            links       = []
            data = {
              kind = "QueryGroup"
              spec = {
                queries = [{
                  kind = "PanelQuery"
                  spec = {
                    refId  = "A"
                    hidden = false
                    query = {
                      kind    = "DataQuery"
                      group   = "grafana-testdata-datasource"
                      version = "v0"
                      spec    = { scenarioId = "random_walk" }
                    }
                  }
                }]
                queryOptions    = {}
                transformations = []
              }
            }
            vizConfig = {
              kind    = "VizConfig"
              group   = "timeseries"
              version = ""
              spec = {
                options     = {}
                fieldConfig = { defaults = {}, overrides = [] }
              }
            }
          }
        }
      }
      layout = {
        kind = "TabsLayout"
        spec = {
          tabs = [{
            kind = "TabsLayoutTab"
            spec = {
              title = "Tab 1"
              layout = {
                kind = "GridLayout"
                spec = {
                  items = [{
                    kind = "GridLayoutItem"
                    spec = {
                      x       = 0
                      y       = 0
                      width   = 12
                      height  = 8
                      element = { kind = "ElementReference", name = "panel-1" }
                    }
                  }]
                }
              }
            }
          }]
        }
      }
    }
  })
}

data "grafana_dashboard" "classic" {
  uid = grafana_dashboard.source.uid
}

data "grafana_dashboard" "v2" {
  uid         = grafana_dashboard.source.uid
  api_version = "v2"
}

locals {
  source = jsondecode(data.grafana_dashboard.v2.config_json)
}

resource "grafana_dashboard" "copy" {
  config_json = jsonencode(merge(local.source, {
    metadata = { name = "test-ds-dashboard-v2-copy" }
    spec     = merge(local.source.spec, { title = "Copy of ${data.grafana_dashboard.v2.title}" })
  }))
}
