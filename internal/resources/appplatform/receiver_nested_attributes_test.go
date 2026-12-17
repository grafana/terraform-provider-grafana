package appplatform_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/grafana/terraform-provider-grafana/v5/internal/testutils"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	terraformresource "github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
)

// receiverWebhookConfig is a receiver with one webhook integration whose body is settings.
func receiverWebhookConfig(settings string) string {
	return `
provider "grafana" {
  url  = "http://localhost:3000"
  auth = "admin:admin"
}

resource "grafana_apps_notifications_receiver_v1beta1" "test" {
  metadata {
    uid = "nested-attributes"
  }
  spec {
    title = "nested-attributes"
    webhook_v1 {
      uid = "webhook"
      url = "https://example.com/hook"
` + settings + `
    }
  }
}
`
}

// receiverUpgradeConfig is a receiver that sets every webhook settings object, plus a webhook that
// sets none. assign is "" for the block syntax of provider 4.x and "=" for the attribute syntax.
func receiverUpgradeConfig(suffix, assign string) string {
	return fmt.Sprintf(`
resource "grafana_apps_notifications_receiver_v1beta1" "test" {
  metadata {
    uid = "upgrade-%[1]s"
  }
  spec {
    title = "upgrade-%[1]s"
    webhook_v1 {
      uid = "upgrade-%[1]s-full"
      url = "https://example.com/hook"

      payload %[2]s {
        template = "{{ .Message }}"
      }
      tls_config %[2]s {
        insecure_skip_verify = true
      }
      hmac_config %[2]s {
        secret = "hmac-secret"
        header = "X-Signature"
      }
      http_config %[2]s {
        oauth2 %[2]s {
          token_url     = "https://example.com/oauth/token"
          client_id     = "grafana"
          client_secret = "client-secret"
          tls_config %[2]s {
            insecure_skip_verify = true
          }
          proxy_config %[2]s {
            proxy_url = "https://proxy.example.com"
          }
        }
      }
    }
    webhook_v1 {
      uid = "upgrade-%[1]s-bare"
      url = "https://example.com/bare"
    }
  }
}
`, suffix, assign)
}

// TestAccReceiverNestedAttributesUpgrade applies a receiver with the last 4.x release, which used
// blocks for the settings objects, then checks that this build reads that state with no state
// upgrader: once the configuration switches to attribute syntax, the plan is empty.
func TestAccReceiverNestedAttributesUpgrade(t *testing.T) {
	testutils.CheckOSSTestsEnabled(t, ">=13.4.0")

	suffix := acctest.RandString(6)
	terraformresource.Test(t, terraformresource.TestCase{
		CheckDestroy: testAccCheckReceiverDestroy,
		Steps: []terraformresource.TestStep{
			{
				ExternalProviders: map[string]terraformresource.ExternalProvider{
					"grafana": {Source: "grafana/grafana", VersionConstraint: "4.57.0"},
				},
				Config: receiverUpgradeConfig(suffix, ""),
			},
			{
				ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
				Config:                   receiverUpgradeConfig(suffix, "="),
				PlanOnly:                 true,
			},
			{
				ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
				Config:                   receiverUpgradeConfig(suffix, "="),
				Check: terraformresource.ComposeTestCheckFunc(
					terraformresource.TestCheckResourceAttr(receiverResourceName, "spec.webhook_v1.0.payload.template", "{{ .Message }}"),
					terraformresource.TestCheckResourceAttr(receiverResourceName, "spec.webhook_v1.0.http_config.oauth2.client_id", "grafana"),
					terraformresource.TestCheckNoResourceAttr(receiverResourceName, "spec.webhook_v1.1.payload.template"),
				),
			},
		},
	})
}

// TestUnitReceiverNestedAttributes checks, without a Grafana instance, how Terraform validates the
// optional object settings now that they are nested attributes: a required field is enforced only
// when its object is set, and the block syntax of provider 4.x is rejected.
func TestUnitReceiverNestedAttributes(t *testing.T) {
	terraformresource.UnitTest(t, terraformresource.TestCase{
		ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
		Steps: []terraformresource.TestStep{
			{
				Config:      receiverWebhookConfig(`payload = { vars = { key = "value" } }`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`attribute "template" is\s+required`),
			},
			{
				Config:      receiverWebhookConfig(`http_config = { oauth2 = { token_url = "https://example.com/token", client_id = "grafana" } }`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`attribute "client_secret" is\s+required`),
			},
			{
				Config:      receiverWebhookConfig(`payload { template = "{{ .Message }}" }`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Unsupported block type`),
			},
		},
	})
}
