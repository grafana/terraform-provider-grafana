resource "grafana_team" "security" {
  name = "Security"
}

resource "grafana_folder" "security" {
  title = "Security dashboards"
}

resource "grafana_folder_owner" "security" {
  folder_uid = grafana_folder.security.uid
  team_uid   = grafana_team.security.team_uid
}
