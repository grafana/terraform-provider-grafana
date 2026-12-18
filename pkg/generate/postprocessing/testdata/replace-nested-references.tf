resource "grafana_contact_point" "cp" {
  name = "my-cp"
}

resource "grafana_rule_group" "rg" {
  name = "my-cp"
  rule {
    name = "first"
  }
  rule {
    name = "second"
    notification_settings {
      contact_point = "my-cp"
    }
  }
}

resource "grafana_apps_provisioning_connection_v0alpha1" "conn" {
  metadata {
    uid = "my-conn"
  }
}

resource "grafana_apps_provisioning_repository_v0alpha1" "repo" {
  spec {
    connection {
      name = "my-conn"
    }
  }
}

resource "grafana_team" "viewers" {
  name = "viewers"
}

resource "grafana_team" "admins" {
  name = "admins"
}

resource "grafana_dashboard_permission" "perm" {
  dashboard_uid = "dash"
  permissions {
    team_id    = "1"
    permission = "View"
  }
  permissions {
    team_id    = "2"
    permission = "Admin"
  }
}

resource "grafana_mute_timing" "weekend" {
  name = "weekend"
}

resource "grafana_notification_policy" "np" {
  group_by = ["..."]
  policy {
    mute_timings   = ["weekend", "unknown"]
    active_timings = ["unknown"]
  }
}
