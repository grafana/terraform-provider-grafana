resource "grafana_apps_folder_folder_v1" "example" {
  metadata {
    uid = "example-folder"
  }

  spec {
    title       = "Example Folder"
    description = "Managed by Terraform"
  }
}

# Nest a folder by pointing metadata.folder_uid at its parent.
resource "grafana_apps_folder_folder_v1" "nested" {
  metadata {
    uid        = "example-nested-folder"
    folder_uid = grafana_apps_folder_folder_v1.example.metadata.uid
  }

  spec {
    title = "Example Nested Folder"
  }
}
