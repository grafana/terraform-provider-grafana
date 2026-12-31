package testutils

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/Masterminds/semver/v3"
	"github.com/grafana/terraform-provider-grafana/v5/pkg/provider"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"google.golang.org/grpc/grpclog"
)

var (
	// ProtoV6ProviderFactories is a static map containing the grafana provider instance
	// It is used to configure the provider in acceptance tests.
	//
	// We intentionally do NOT call ConfigureProvider eagerly here: Terraform
	// invokes ConfigureProvider per-instance (default provider plus each
	// alias) with the user's actual configuration. Pre-configuring with an
	// all-null config would create a partially-initialized *common.Client
	// (e.g. GrafanaAPI == nil) that the framework server would then cache as
	// ResourceConfigureData and reuse during ValidateResourceTypeConfig,
	// producing spurious "missing configuration" errors for resources routed
	// through aliased providers whose attributes depend on resource outputs
	// that aren't known yet at validation time.
	ProtoV6ProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
		"grafana": func() (tfprotov6.ProviderServer, error) {
			ctx := context.Background()
			return provider.MakeProviderServer(ctx, "testacc")
		},
	}

	// Provider is the "main" provider instance
	//
	// This Provider can be used in testing code for API calls without requiring
	// the use of saving and referencing specific ProviderFactories instances.
	//
	// It is configured from the main provider package when the test suite is initialized
	// but it is used in tests of every package
	Provider *schema.Provider
)

func init() {
	Provider = provider.Provider("testacc")

	// If any acceptance tests are enabled, the test provider must be configured
	if AccTestsEnabled("TF_ACC") {
		configureGRPCLogging()

		// Since we are outside the scope of the Terraform configuration we must
		// call Configure() to properly initialize the provider configuration.
		err := Provider.Configure(context.Background(), terraform.NewResourceConfigRaw(nil))
		if err != nil {
			panic(fmt.Sprintf("failed to configure provider: %v", err))
		}
	}
}

// Kubernetes' etcd3 package replaces gRPC's logger with klog during init.
// Restore gRPC's error-only default before starting acceptance test servers
// so routine plugin shutdown warnings don't obscure test failures.
func configureGRPCLogging() {
	info, warning, errors := io.Discard, io.Discard, io.Discard
	switch strings.ToLower(os.Getenv("GRPC_GO_LOG_SEVERITY_LEVEL")) {
	case "info":
		info = os.Stderr
	case "warning":
		warning = os.Stderr
	default:
		errors = os.Stderr
	}
	verbosity, _ := strconv.Atoi(os.Getenv("GRPC_GO_LOG_VERBOSITY_LEVEL"))
	grpclog.SetLoggerV2(grpclog.NewLoggerV2WithVerbosity(info, warning, errors, verbosity))
}

// TestAccExample returns an example config from the examples directory.
// Examples are used for both documentation and acceptance tests.
func TestAccExample(t *testing.T, path string) string {
	t.Helper()

	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("could not get current file")
	}
	example, err := os.ReadFile(filepath.Join(filepath.Dir(currentFile), "..", "..", "examples", path))
	if err != nil {
		t.Fatal(err)
	}
	return string(example)
}

// TestAccExampleWithReplace works like testAccExample, but replaces strings in the example.
func TestAccExampleWithReplace(t *testing.T, path string, replaceMap map[string]string) string {
	t.Helper()

	example := TestAccExample(t, path)
	for k, v := range replaceMap {
		beforeReplace := example
		example = strings.ReplaceAll(example, k, v)
		if example == beforeReplace {
			t.Fatalf("%q not found to replace in example %s", k, path)
		}
	}

	return example
}

func AccTestsEnabled(envVarName string) bool {
	v, ok := os.LookupEnv(envVarName)
	if !ok {
		return false
	}
	enabled, err := strconv.ParseBool(v)
	if err != nil {
		panic(fmt.Sprintf("%s must be set to a boolean value", envVarName))
	}

	return enabled
}

func CheckEnvVarsSet(t *testing.T, envVars ...string) {
	t.Helper()

	for _, envVar := range envVars {
		if os.Getenv(envVar) == "" {
			t.Fatalf("%s must be set", envVar)
		}
	}
}

func IsUnitTest(t *testing.T) {
	t.Helper()

	if AccTestsEnabled("TF_ACC") {
		t.Skip("Skipping acceptance tests")
	}
}

// CheckOSSTestsEnabled checks if the OSS acceptance tests are enabled. This should be the first line of any test that uses Grafana OSS features only
func CheckOSSTestsEnabled(t *testing.T, semverConstraintOptional ...string) {
	t.Helper()

	if !AccTestsEnabled("TF_ACC_OSS") {
		t.Skip("TF_ACC_OSS must be set to a truthy value for OSS acceptance tests")
	}

	CheckEnvVarsSet(t,
		"GRAFANA_URL",
		"GRAFANA_AUTH",
		"GRAFANA_VERSION",
	)
	checkSemverConstraint(t, semverConstraintOptional...)
}

// CheckFolderOwnerTestsEnabled selects OSS CI configurations with a folder
// backend that persists ownerReferences. The v1beta1 route alone is not enough:
// Grafana 12.2 with legacy storage accepts the patch but discards the metadata.
func CheckFolderOwnerTestsEnabled(t *testing.T) {
	t.Helper()
	CheckOSSTestsEnabled(t, ">=12.4.0")
}

// CheckCloudTestsEnabled checks if the cloud tests are enabled. This should be the first line of any test that tests Cloud API features
func CheckCloudAPITestsEnabled(t *testing.T) {
	t.Helper()

	if !AccTestsEnabled("TF_ACC_CLOUD_API") {
		t.Skip("TF_ACC_CLOUD_API must be set to a truthy value for Cloud API acceptance tests")
	}

	CheckEnvVarsSet(t, "GRAFANA_CLOUD_ACCESS_POLICY_TOKEN", "GRAFANA_CLOUD_ORG")
}

// CheckCloudInstanceTestsEnabled checks if tests that run on cloud instances are enabled. This should be the first line of any test that tests Grafana Cloud Pro features
func CheckCloudInstanceTestsEnabled(t *testing.T) {
	t.Helper()

	if !AccTestsEnabled("TF_ACC_CLOUD_INSTANCE") {
		t.Skip("TF_ACC_CLOUD_INSTANCE must be set to a truthy value for Cloud instance acceptance tests")
	}

	CheckEnvVarsSet(t,
		"GRAFANA_URL",
		"GRAFANA_AUTH",
		"GRAFANA_K6_ACCESS_TOKEN",
		"GRAFANA_SM_ACCESS_TOKEN",
		"GRAFANA_ONCALL_ACCESS_TOKEN",
		"GRAFANA_CLOUD_PROVIDER_URL",
		"GRAFANA_CLOUD_PROVIDER_ACCESS_TOKEN",
		"GRAFANA_CLOUD_PROVIDER_AWS_ROLE_ARN",
		"GRAFANA_CLOUD_PROVIDER_TEST_STACK_ID",
		"GRAFANA_FLEET_MANAGEMENT_AUTH",
		"GRAFANA_FLEET_MANAGEMENT_URL",
	)
}

// CheckEnterpriseTestsEnabled checks if the enterprise tests are enabled. This should be the first line of any test that tests Grafana Enterprise features
func CheckEnterpriseTestsEnabled(t *testing.T, semverConstraintOptional ...string) {
	t.Helper()

	if !AccTestsEnabled("TF_ACC_ENTERPRISE") {
		t.Skip("TF_ACC_ENTERPRISE must be set to a truthy value for Enterprise acceptance tests")
	}

	CheckEnvVarsSet(t,
		"GRAFANA_URL",
		"GRAFANA_AUTH",
	)
	checkSemverConstraint(t, semverConstraintOptional...)
}

// CheckAssistantTestsEnabled checks if Grafana Assistant acceptance tests are enabled.
// Requires a Grafana instance with the grafana-assistant-app plugin installed.
func CheckAssistantTestsEnabled(t *testing.T) {
	t.Helper()

	if !AccTestsEnabled("TF_ACC_ASSISTANT") {
		t.Skip("TF_ACC_ASSISTANT must be set to a truthy value for Grafana Assistant acceptance tests")
	}

	CheckEnvVarsSet(t,
		"GRAFANA_URL",
		"GRAFANA_AUTH",
	)
}

// CheckIncidentTestsEnabled checks if Grafana Incident acceptance tests are
// enabled. Requires a Grafana instance with the grafana-irm-app plugin
// installed.
func CheckIncidentTestsEnabled(t *testing.T) {
	t.Helper()

	if !AccTestsEnabled("TF_ACC_INCIDENT") {
		t.Skip("TF_ACC_INCIDENT must be set to a truthy value for Grafana Incident acceptance tests")
	}

	CheckEnvVarsSet(t,
		"GRAFANA_URL",
		"GRAFANA_AUTH",
	)
}

// CheckAgentObservabilityTestsEnabled checks if Grafana Agent Observability
// acceptance tests are enabled. Requires a Grafana instance with the
// grafana-agento11y-app plugin installed.
func CheckAgentObservabilityTestsEnabled(t *testing.T) {
	t.Helper()

	if !AccTestsEnabled("TF_ACC_AGENT_OBSERVABILITY") {
		t.Skip("TF_ACC_AGENT_OBSERVABILITY must be set to a truthy value for Grafana Agent Observability acceptance tests")
	}

	CheckEnvVarsSet(t,
		"GRAFANA_URL",
		"GRAFANA_AUTH",
	)
}

// CheckAdaptiveTracesTestsEnabled checks if the Grafana Adaptive Traces acceptance tests are enabled. They need a
// Cloud stack dedicated to testing, because creating the first sampling policy starts filtering and deleting the last
// one stops it, and the stack must not already have an active diversity or volumetric policy.
func CheckAdaptiveTracesTestsEnabled(t *testing.T) {
	t.Helper()

	if !AccTestsEnabled("TF_ACC_ADAPTIVE_TRACES") {
		t.Skip("TF_ACC_ADAPTIVE_TRACES must be set to a truthy value for Grafana Adaptive Traces acceptance tests")
	}

	CheckEnvVarsSet(t,
		"GRAFANA_ADAPTIVE_TRACES_URL",
		"GRAFANA_ADAPTIVE_TRACES_AUTH",
	)
}

// CheckStressTestsEnabled checks if the stress tests are enabled. This should be the first line of any test that tests eventual consistency under high load
func CheckStressTestsEnabled(t *testing.T) {
	t.Helper()

	if !AccTestsEnabled("TF_ACC_STRESS") {
		t.Skip("TF_ACC_STRESS must be set to a truthy value for stress tests")
	}
}

func checkSemverConstraint(t *testing.T, semverConstraintOptional ...string) {
	t.Helper()

	if len(semverConstraintOptional) > 1 {
		panic("checkSemverConstraint accepts at most one argument")
	}
	if len(semverConstraintOptional) == 0 {
		return
	}

	semverConstraint := semverConstraintOptional[0]
	versionStr := os.Getenv("GRAFANA_VERSION")
	if semverConstraint != "" && versionStr != "" {
		// CI uses GRAFANA_VERSION=nightly for unreleased Grafana builds. Treat that as
		// "new enough" and let the test itself decide whether the feature is available.
		if versionStr == "nightly" {
			return
		}
		version := semver.MustParse(versionStr)
		c, err := semver.NewConstraint(semverConstraint)
		if err != nil {
			t.Fatalf("invalid constraint %s: %v", semverConstraint, err)
		}
		if !c.Check(version) {
			t.Skipf("skipping test for Grafana version `%s`, constraint `%s`", versionStr, semverConstraint)
		}
	}
}
