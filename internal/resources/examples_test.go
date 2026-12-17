package resources_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"

	"github.com/grafana/terraform-provider-grafana/v5/internal/testutils"
	"github.com/grafana/terraform-provider-grafana/v5/pkg/provider"
)

// This test makes sure all resources and datasources have examples and they are all valid.
func TestAccExamples(t *testing.T) { //nolint:gocyclo
	if testing.Short() {
		t.Skip("skipping long test")
	}

	generateDummyPEM(t)

	// Track if all resources and datasources have been tested
	resourceMap := map[string]bool{}
	datasourceMap := map[string]bool{}

	for _, testDef := range []struct {
		category  string
		testCheck func(t *testing.T, filename string)
	}{
		{
			category: "Alerting",
			testCheck: func(t *testing.T, filename string) {
				switch {
				case strings.Contains(filename, "grafana_notification_policy"):
					testutils.CheckOSSTestsEnabled(t, ">=12.1.0") // Only run on latest OSS version. The examples should be updated to reflect their latest working config.
				case strings.Contains(filename, "grafana_apps_alertenrichment"):
					testutils.CheckEnterpriseTestsEnabled(t, ">=12.2.0, <12.3.0") // TODO: alert enrichment API returns 404 on Grafana 12.3+
				case strings.Contains(filename, "grafana_apps_rules"):
					t.Skip() // TODO: Enable once the API is no longer behind a feature toggle.
				case strings.Contains(filename, "grafana_apps_notifications_inhibitionrule"):
					testutils.CheckOSSTestsEnabled(t, ">=13.0.0")
				case strings.Contains(filename, "grafana_apps_notifications_routingtree"):
					testutils.CheckOSSTestsEnabled(t, ">=13.1.0") // requires the alertingMultiplePolicies feature toggle
				case strings.Contains(filename, "grafana_apps_notifications_timeinterval"):
					testutils.CheckOSSTestsEnabled(t, ">=13.4.0") // older servers reject a client-set metadata.uid
				case strings.Contains(filename, "grafana_apps_notifications_receiver"):
					testutils.CheckOSSTestsEnabled(t, ">=13.4.0") // older servers reject a client-set metadata.uid
				case strings.Contains(filename, "grafana_apps_notifications_templategroup"):
					testutils.CheckOSSTestsEnabled(t, ">=13.4.0") // older servers reject a client-set metadata.uid
				default:
					testutils.CheckOSSTestsEnabled(t, ">=11.0.0") // Only run on latest OSS version. The examples should be updated to reflect their latest working config.
				}
			},
		},
		{
			category: "Grafana Apps",
			testCheck: func(t *testing.T, filename string) {
				checkGrafanaAppsTest(t, filename)
			},
		},
		{
			category: "Grafana OSS",
			testCheck: func(t *testing.T, filename string) {
				switch {
				case strings.Contains(filename, "grafana_folder_owner"):
					testutils.CheckFolderOwnerTestsEnabled(t)
				case strings.Contains(filename, "sso_settings"):
					t.Skip() // TODO: Fix the tests to run on local instances
				case strings.Contains(filename, "grafana_playlist"):
					testutils.CheckOSSTestsEnabled(t, "<11.6.0") // TODO: playlist API broken in Grafana 11.6+
				case strings.Contains(filename, "grafana_library_panel"):
					testutils.CheckOSSTestsEnabled(t, "<11.6.0") // TODO: library panel API broken in Grafana 11.6+
				default:
					testutils.CheckOSSTestsEnabled(t, ">=11.0.0") // Only run on latest OSS version. The examples should be updated to reflect their latest working config.
				}
			},
		},
		{
			category: "Grafana Enterprise",
			testCheck: func(t *testing.T, filename string) {
				switch {
				case strings.Contains(filename, "grafana_data_source_config_lbac_rules"):
					// TODO: Fix the example to work with import.
					//
					// It looks like the test setup fails because the resource is imported but the rules don't actually exist, so the following refresh-after-apply that calls the `.Read` method fails.
					//
					// examples_test.go:148: Step 1/1 error: Error running post-apply refresh: exit status 1
					//
					//   Error: Failed to get LBAC rules
					//
					//     with grafana_data_source_config_lbac_rules.test_rule,
					//     on terraform_plugin_test.tf line 18, in resource "grafana_data_source_config_lbac_rules" "test_rule":
					//     18: resource "grafana_data_source_config_lbac_rules" "test_rule" {
					//
					//   Could not read LBAC rules for datasource "feg5jgkkikg00e": [GET
					//   /datasources/uid/{uid}/lbac/teams][500]
					//   getTeamLBACRulesApiInternalServerError {"message":"Validation error, invalid
					//   format of team LBAC rules"}
					t.Skip()
				case strings.Contains(filename, "grafana_scim_config"):
					testutils.CheckEnterpriseTestsEnabled(t, ">=12.0.0")
				case strings.Contains(filename, "grafana_apps_secret_"):
					testutils.CheckEnterpriseTestsEnabled(t, ">=12.2.0, <12.3.0") // TODO: secrets manager API changed in Grafana 12.3+
				default:
					testutils.CheckEnterpriseTestsEnabled(t, ">=11.0.0") // Only run on latest version
				}
			},
		},

		{
			category: "Machine Learning",
			testCheck: func(t *testing.T, filename string) {
				t.Skip() // TODO: Make all examples work
				testutils.CheckCloudInstanceTestsEnabled(t)
			},
		},
		{
			category: "SLO",
			testCheck: func(t *testing.T, filename string) {
				testutils.CheckCloudInstanceTestsEnabled(t)
			},
		},
		{
			category: "OnCall",
			testCheck: func(t *testing.T, filename string) {
				t.Skip() // TODO: Make all examples work
				testutils.CheckCloudInstanceTestsEnabled(t)
			},
		},
		{
			category: "Cloud",
			testCheck: func(t *testing.T, filename string) {
				if strings.Contains(filename, "grafana_cloud_ips") {
					// Cloud IPs data source doesn't require authentication - it fetches public IP lists
					return
				}
				t.Skip() // TODO: Make all examples work
				testutils.CheckCloudAPITestsEnabled(t)
			},
		},
		{
			category: "Synthetic Monitoring",
			testCheck: func(t *testing.T, filename string) {
				t.Skip() // TODO: Make all examples work
				testutils.CheckCloudInstanceTestsEnabled(t)
			},
		},
		{
			category: "k6",
			testCheck: func(t *testing.T, filename string) {
				t.Skip() // TODO: Make all examples work
				testutils.CheckCloudInstanceTestsEnabled(t)
			},
		},
		{
			category: "Cloud Provider",
			testCheck: func(t *testing.T, filename string) {
				t.Skip() // TODO: Make all examples work
				testutils.CheckCloudInstanceTestsEnabled(t)
			},
		},
		{
			category: "Connections",
			testCheck: func(t *testing.T, filename string) {
				// This satisfies the CI requirement to have this category present.
				// The examples in Connections metrics endpoint cannot be tested remotely because the metrics scrape url
				// is for demonstrative purposes only; it's not a real metrics scrape-able endpoint.
				t.Skip()
			},
		},
		{
			category: "Fleet Management",
			testCheck: func(t *testing.T, filename string) {
				t.Skip()
				testutils.CheckCloudInstanceTestsEnabled(t)
			},
		},
		{
			category: "Adaptive Traces",
			testCheck: func(t *testing.T, filename string) {
				testutils.CheckAdaptiveTracesTestsEnabled(t)
			},
		},
		{
			category: "Frontend Observability",
			testCheck: func(t *testing.T, filename string) {
				t.Skip() // TODO: Make all examples work
				testutils.CheckCloudInstanceTestsEnabled(t)
			},
		},
		{
			category: "Knowledge Graph",
			testCheck: func(t *testing.T, filename string) {
				t.Skip() // TODO: Make all examples work - requires cloud_access_policy_token for stack lookup
				testutils.CheckCloudInstanceTestsEnabled(t)
			},
		},
		{
			category: "Cloud Integrations",
			testCheck: func(t *testing.T, filename string) {
				testutils.CheckCloudInstanceTestsEnabled(t)
			},
		},
		{
			category: "Grafana Assistant",
			testCheck: func(t *testing.T, filename string) {
				testutils.CheckAssistantTestsEnabled(t)
			},
		},
		{
			category: "Agent Observability",
			testCheck: func(t *testing.T, filename string) {
				testutils.CheckAgentObservabilityTestsEnabled(t)
			},
		},
		{
			category: "Incident",
			testCheck: func(t *testing.T, filename string) {
				testutils.CheckIncidentTestsEnabled(t)
			},
		},
	} {
		// Get all the filenames for all resource examples for this category
		filenames := []string{}

		for _, r := range provider.Resources() {
			if _, ok := resourceMap[r.Name]; !ok {
				resourceMap[r.Name] = false
			}
			if string(r.Category) != testDef.category {
				continue
			}
			resourceMap[r.Name] = true
			filenames = append(filenames, filepath.Join("resources", r.Name, "resource.tf"))
		}

		for _, d := range provider.DataSources() {
			if _, ok := datasourceMap[d.Name]; !ok {
				datasourceMap[d.Name] = false
			}
			if string(d.Category) != testDef.category {
				continue
			}
			datasourceMap[d.Name] = true
			filenames = append(filenames, filepath.Join("data-sources", d.Name, "data-source.tf"))
		}

		for _, r := range provider.AppPlatformResources() {
			if _, ok := resourceMap[r.Name]; !ok {
				resourceMap[r.Name] = false
			}
			if string(r.Category) != testDef.category {
				continue
			}
			resourceMap[r.Name] = true
			filenames = append(filenames, filepath.Join("resources", r.Name, "resource.tf"))
		}

		sort.Strings(filenames)

		// Test each example in the category. We're only interested to see if it applies without errors.
		t.Run(testDef.category, func(t *testing.T) {
			for _, filename := range filenames {
				t.Run(filename, func(t *testing.T) {
					testDef.testCheck(t, filename)
					config := testutils.TestAccExample(t, filename)

					// Resolve ${path.module} so file() calls find auxiliary files
					// (YAML, JS, etc.) that live next to the example .tf.
					if strings.Contains(config, "${path.module}") {
						absDir, err := filepath.Abs(filepath.Join("../../examples", filepath.Dir(filename)))
						if err == nil {
							config = strings.ReplaceAll(config, "${path.module}", absDir)
						}
					}

					resource.Test(t, resource.TestCase{
						ProtoV6ProviderFactories: testutils.ProtoV6ProviderFactories,
						Steps: []resource.TestStep{{
							Config: config,
						}},
					})
				})
			}
		})
	}

	for name, tested := range resourceMap {
		if !tested {
			t.Errorf("Resource %s was not tested", name)
		}
	}

	for name, tested := range datasourceMap {
		if !tested {
			t.Errorf("DataSource %s was not tested", name)
		}
	}
}

// generateDummyPEM writes a throwaway RSA private key to each example directory
// that references private-key.pem via filebase64().
// The file is cleaned up after the test so it never gets committed.
// The key is generated fresh per run and is never sent to any real Grafana instance.
func generateDummyPEM(t *testing.T) {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("failed to generate RSA key: %v", err)
	}

	keyBytes, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("failed to marshal private key: %v", err)
	}

	pemBlock := pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: keyBytes,
	})

	// Add to list if needed more example private keys.
	for _, dir := range []string{
		"../../examples/resources/grafana_apps_provisioning_connection_v0alpha1",
		"../../examples/resources/grafana_apps_provisioning_repository_v0alpha1",
	} {
		path := filepath.Join(dir, "private-key.pem")

		if err := os.WriteFile(path, pemBlock, 0600); err != nil {
			t.Fatalf("failed to write %s: %v", path, err)
		}

		t.Cleanup(func() { _ = os.Remove(path) })
	}
}

func checkGrafanaAppsTest(t *testing.T, filename string) {
	t.Helper()
	switch {
	case strings.Contains(filename, "grafana_apps_generic_resource"):
		testutils.CheckOSSTestsEnabled(t, ">=13.0.0")
	case strings.Contains(filename, "grafana_apps_provisioning_"):
		testutils.CheckOSSTestsEnabled(t, ">=13.0.0")
	case strings.Contains(filename, "grafana_apps_folder_folder_v1"):
		testutils.CheckOSSTestsEnabled(t, ">=13.0.0")
	case strings.Contains(filename, "grafana_apps_dashboard_dashboard_v2beta1"):
		testutils.CheckOSSTestsEnabled(t, ">=12.2.0")
	case strings.Contains(filename, "dashboard_v2/"):
		testutils.CheckOSSTestsEnabled(t, ">=13.0.0")
	case strings.Contains(filename, "grafana_apps_queries_"):
		t.Skip() // TODO: Enable once the Query Library API is enabled by default (currently Enterprise-only and behind the queryLibrary feature toggle).
	default:
		testutils.CheckOSSTestsEnabled(t, ">=12.0.0")
	}
}
