data "grafana_team" "my_team" {
  name = "my team"
}

data "grafana_oncall_team" "my_team" {
  name = data.grafana_team.my_team.name
}

resource "grafana_oncall_integration" "test-acc-integration" {
  provider = grafana.oncall
  name     = "my integration"
  type     = "grafana"

  // Optional: specify the team to which the integration belongs
  team_id = data.grafana_oncall_team.my_team.id

  default_route {
  }
}

# Also it's possible to manage integration templates.
# Check docs to see all available templates.
resource "grafana_oncall_integration" "integration_with_templates" {
  provider = grafana.oncall
  name     = "integration_with_templates"
  type     = "webhook"

  // Optional: specify the team to which the integration belongs
  team_id = data.grafana_oncall_team.my_team.id

  default_route {
  }
  templates {
    grouping_key = "{{ payload.group_id }}"
    slack {
      title     = "Slack title"
      message   = <<-EOT
          This is example of multiline template
          {{ payload.message }}
        EOT
      image_url = "{{ payload.image_url }}"
    }
  }
}

# You can add static labels and dynamic labels to an integration with 'labels' and 'dynamic_labels
# using the 'grafana_oncall_label' datasource
data "grafana_oncall_label" "test-label" {
  provider = grafana.oncall
  key      = "LabelKey"
  value    = "LabelValue"
}

data "grafana_oncall_label" "test-dynamic-label" {
  provider = grafana.oncall
  key      = "severity"
  value    = "{{ payload.get('severity', 'unknown') }}"
}

resource "grafana_oncall_integration" "test-acc-integration" {
  provider = grafana.oncall
  name     = "my integration"
  type     = "webhook"
  default_route {}
  labels         = [data.grafana_oncall_label.test-label]
  dynamic_labels = [data.grafana_oncall_label.test-dynamic-label]
}

# Unacknowledge alert groups 30 minutes after a user acknowledges them, so escalation starts again.
resource "grafana_oncall_integration" "integration_with_acknowledge_timeout" {
  provider            = grafana.oncall
  name                = "integration_with_acknowledge_timeout"
  type                = "webhook"
  acknowledge_timeout = 1800 # seconds, 60-86400
  default_route {}
}
