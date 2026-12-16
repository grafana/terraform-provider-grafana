variable "github_token" {
  type      = string
  sensitive = true
  ephemeral = true # Write-only values need Terraform 1.11 or later.
}

resource "grafana_apps_secret_securevalue_v1beta1" "github_token" {
  metadata {
    uid = "my-github-folder-repo-token"
  }

  spec {
    description = "GitHub token"
    value       = var.github_token
    # Git Sync reads the value, so it must be a decrypter.
    decrypters = ["provisioning.grafana.app"]
  }
}

resource "grafana_apps_provisioning_repository_v0alpha1" "github_token_secure_name" {
  metadata {
    uid = "my-github-folder-repo"
  }

  spec {
    title       = "My GitHub Folder Repository"
    description = "Folder-scoped GitHub repository that reads its token from a secure value"
    type        = "github"

    workflows = ["write", "branch"]

    # The name of the secure value, not the token itself.
    token_secure_name = grafana_apps_secret_securevalue_v1beta1.github_token.metadata[0].uid

    sync {
      enabled          = true
      target           = "folder"
      interval_seconds = 60
    }

    github {
      url    = "https://github.com/example/grafana-dashboards"
      branch = "main"
      path   = "grafanatftest"
    }
  }
}
