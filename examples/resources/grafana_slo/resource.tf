resource "grafana_contact_point" "oncall" {
  name = "Terraform Testing - On-call"

  email {
    addresses = ["oncall@example.com"]
  }
}

resource "grafana_slo" "test" {
  name        = "Terraform Testing"
  description = "Terraform Description"
  query {
    freeform {
      query = "sum(rate(apiserver_request_total{code!=\"500\"}[$__rate_interval])) / sum(rate(apiserver_request_total[$__rate_interval]))"
    }
    type = "freeform"
  }
  objectives {
    value  = 0.995
    window = "30d"
  }
  destination_datasource {
    uid = "grafanacloud-prom"
  }
  label {
    key   = "slo"
    value = "terraform"
  }
  alerting {
    fastburn {
      annotation {
        key   = "name"
        value = "SLO Burn Rate Very High"
      }
      annotation {
        key   = "description"
        value = "Error budget is burning too fast"
      }
      enrichment {
        type = "assistantInvestigation"
      }
      # Send fast burn alerts to a contact point. To route them through a named
      # notification policy instead, set policy in place of contact_point.
      notification_settings {
        contact_point = grafana_contact_point.oncall.name
      }
    }

    slowburn {
      annotation {
        key   = "name"
        value = "SLO Burn Rate High"
      }
      annotation {
        key   = "description"
        value = "Error budget is burning too fast"
      }
      enrichment {
        type = "assistantInvestigation"
      }
      # With no notification_settings block, slow burn alerts use the default
      # notification policy.
    }
  }
}