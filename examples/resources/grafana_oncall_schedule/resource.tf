data "grafana_oncall_slack_channel" "example_slack_channel" {
  name = "example_slack_channel"
}
data "grafana_oncall_user_group" "example_user_group" {
  slack_handle = "example_slack_handle"
}

data "grafana_team" "my_team" {
  name = "my team"
}

data "grafana_oncall_team" "my_team" {
  name = data.grafana_team.my_team.name
}

// ICal based schedule
resource "grafana_oncall_schedule" "example_schedule" {
  name               = "Example Ical Schedule"
  type               = "ical"
  ical_url_primary   = "https://example.com/example_ical.ics"
  ical_url_overrides = "https://example.com/example_overrides_ical.ics"

  // Optional: specify the team to which the schedule belongs
  team_id = data.grafana_oncall_team.my_team.id

  slack {
    channel_id    = data.grafana_oncall_slack_channel.example_slack_channel.slack_id
    user_group_id = data.grafana_oncall_user_group.example_user_group.slack_id
  }
}

// Shift based schedule
resource "grafana_oncall_schedule" "example_schedule" {
  name      = "Example Calendar Schedule"
  type      = "calendar"
  time_zone = "America/New_York"

  // Optional: specify the team to which the schedule belongs
  team_id = data.grafana_oncall_team.my_team.id

  shifts = [
  ]
  ical_url_overrides = "https://example.com/example_overrides_ical.ics"
}

// Web based schedule
resource "grafana_oncall_schedule" "example_schedule" {
  name = "Example Web Schedule"
  type = "web"

  // Omit labels to preserve existing schedule labels, including those set in the UI.
  // To remove all labels, replace the block below with labels = [].
  labels {
    key   = "env"
    value = "prod"
  }

  // Optional: defaults to UTC
  time_zone = "America/New_York"

  // Optional: specify the team to which the schedule belongs
  team_id = data.grafana_oncall_team.my_team.id

  slack {
    channel_id = data.grafana_oncall_slack_channel.example_slack_channel.slack_id
  }

  // Optional: Slack notification settings. They only take effect when the schedule has a Slack channel.
  notify_oncall_shift_freq = 1     // 0 = never, 1 = each shift
  mention_oncall_start     = true  // mention users on-call for the current shift
  mention_oncall_next      = false // mention users on-call for the next shift
  notify_empty_oncall      = 3     // 0 = notify channel, 1 = mention previous shift, 2 = post without mentions, 3 = do nothing
  enabled_reports          = [1]   // 1 = gaps report, 2 = empty shifts report, [] = none
}
