package cloud

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/grafana/grafana-com-public-clients/go/gcom"
	"github.com/grafana/terraform-provider-grafana/v4/internal/common"
	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/customdiff"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/retry"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
)

const defaultReadinessTimeout = time.Minute * 10

var (
	stackLabelRegex = regexp.MustCompile(`^[a-zA-Z0-9/\-._]+$`)
	stackSlugRegex  = regexp.MustCompile(`^[a-z][a-z0-9]+$`)
	resourceStackID = common.NewResourceID(common.StringIDField("stackSlugOrID"))
)

func privateConnectivityDescription(prefix, service string) *schema.Schema {
	return common.ComputedStringWithDescription(
		fmt.Sprintf(
			"%s for %s when using AWS PrivateLink (only for AWS stacks)",
			prefix,
			service,
		))
}

func privateConnectivityArrayDescription(prefix, service string) *schema.Schema {
	return common.ComputedStringArrayWithDescription(
		fmt.Sprintf(
			"%s for %s when using AWS PrivateLink (only for AWS stacks)",
			prefix,
			service,
		))
}

func privateConnectivityServiceAttachmentDescription(service string) *schema.Schema {
	return common.ComputedStringWithDescription(
		fmt.Sprintf(
			"GCP Private Service Connect service attachment URI for %s (only for GCP stacks). Use it as the forwarding rule target.",
			service,
		))
}

func privateConnectivityDomainNamesDescription(service string) *schema.Schema {
	return common.ComputedStringArrayWithDescription(
		fmt.Sprintf(
			"GCP Private Service Connect domain names for %s (only for GCP stacks).",
			service,
		))
}

func ipAllowListCNAMEDescription(service string) *schema.Schema {
	return common.ComputedStringWithDescription(
		fmt.Sprintf(
			"Comma-separated list of CNAMEs that can be whitelisted to access %s (Optional)", service,
		),
	)
}

func allowlistURLDescription(service string) *schema.Schema {
	return common.ComputedStringWithDescription(
		fmt.Sprintf(
			"Allowlist API endpoint that returns the source IP addresses to allow for %s.", service,
		),
	)
}

func resourceStack() *common.Resource {
	schema := &schema.Resource{
		Description: `
* [Official documentation](https://grafana.com/docs/grafana-cloud/developer-resources/api-reference/cloud-api/#stacks/)

Required access policy scopes:

* stacks:read
* stacks:write
* stacks:delete
`,

		CreateContext: withClient[schema.CreateContextFunc](createStack),
		UpdateContext: withClient[schema.UpdateContextFunc](updateStack),
		DeleteContext: withClient[schema.DeleteContextFunc](deleteStack),
		ReadContext:   withClient[schema.ReadContextFunc](readStack),
		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughContext,
		},

		Schema: map[string]*schema.Schema{
			"id": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The stack id assigned to this stack by Grafana.",
			},
			"name": {
				Type:        schema.TypeString,
				Required:    true,
				Description: "Name of stack. Conventionally matches the url of the instance (e.g. `<stack_slug>.grafana.net`).",
			},
			"description": {
				Type:        schema.TypeString,
				Optional:    true,
				Description: "Description of stack.",
			},
			"slug": {
				Type:     schema.TypeString,
				Required: true,
				Description: "Subdomain that the Grafana instance will be available at. " +
					"Setting slug to `<stack_slug>` will make the instance available at `https://<stack_slug>.grafana.net`.",
				ValidateFunc: validation.All(
					validation.StringMatch(stackSlugRegex, "must be a lowercase alphanumeric string and must start with a letter."),
					validation.StringLenBetween(1, 29),
				),
			},
			"region_slug": {
				Type:        schema.TypeString,
				Optional:    true,
				ForceNew:    true,
				Description: `Region slug to assign to this stack. Changing region will destroy the existing stack and create a new one in the desired region. Use the region list API to get the list of available regions: https://grafana.com/docs/grafana-cloud/developer-resources/api-reference/cloud-api/#list-regions.`,
				DiffSuppressFunc: func(_, oldValue, newValue string, _ *schema.ResourceData) bool {
					return oldValue == newValue || newValue == "" // Ignore default region
				},
			},
			"cluster_slug": common.ComputedStringWithDescription("Slug of the cluster where this stack resides."),
			"cluster_name": common.ComputedStringWithDescription("Name of the cluster where this stack resides."),
			"url": {
				Type:        schema.TypeString,
				Optional:    true,
				Computed:    true,
				Description: "Custom URL for the Grafana instance. Must have a CNAME setup to point to `.grafana.net` before creating the stack",
				DiffSuppressFunc: func(k, oldValue, newValue string, d *schema.ResourceData) bool {
					return oldValue == newValue ||
						// No diff if we're using the default URL
						(oldValue == defaultStackURL(d.Get("slug").(string)) && newValue == "")
				},
			},
			"wait_for_readiness": {
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     true,
				Description: "Whether to wait for readiness of the stack after creating it. The check is a HEAD request to the stack URL (Grafana instance).",
				// Suppress the diff if the stack is already created
				DiffSuppressFunc: func(_, _, _ string, d *schema.ResourceData) bool { return !d.IsNewResource() },
			},
			"wait_for_readiness_timeout": {
				Type:             schema.TypeString,
				Optional:         true,
				Default:          defaultReadinessTimeout.String(),
				ValidateDiagFunc: common.ValidateDuration,
				// Only used when wait_for_readiness is true
				DiffSuppressFunc: func(_, _, newValue string, d *schema.ResourceData) bool {
					return newValue == defaultReadinessTimeout.String()
				},
				Description: "How long to wait for readiness (if enabled).",
			},
			"org_id":   common.ComputedIntWithDescription("Organization id to assign to this stack."),
			"org_slug": common.ComputedStringWithDescription("Organization slug to assign to this stack."),
			"org_name": common.ComputedStringWithDescription("Organization name to assign to this stack."),
			"status":   common.ComputedStringWithDescription("Status of the stack."),
			"labels": {
				Type:        schema.TypeMap,
				Optional:    true,
				Description: fmt.Sprintf("A map of labels to assign to the stack. Label keys and values must match the following regexp: %q and stacks cannot have more than 10 labels.", stackLabelRegex.String()),
				Elem:        &schema.Schema{Type: schema.TypeString},
				ValidateFunc: func(i any, s string) ([]string, []error) {
					labels := i.(map[string]any)
					if len(labels) > 10 {
						return nil, []error{fmt.Errorf("stacks cannot have more than 10 labels")}
					}
					for k, v := range labels {
						if !stackLabelRegex.MatchString(k) {
							return nil, []error{fmt.Errorf("label key %q does not match %q", k, stackLabelRegex.String())}
						}
						if !stackLabelRegex.MatchString(v.(string)) {
							return nil, []error{fmt.Errorf("label value %q does not match %q", v, stackLabelRegex.String())}
						}
					}
					return nil, nil
				},
			},
			"delete_protection": {
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     true,
				Description: "Whether to enable delete protection for the stack, preventing accidental deletion.",
			},

			"grafanas_ip_allow_list_cname": ipAllowListCNAMEDescription("the grafana instance"),
			"grafanas_allowlist_url":       allowlistURLDescription("the grafana instance"),

			// Metrics (Mimir/Prometheus)
			"prometheus_user_id":                                         common.ComputedIntWithDescription("Prometheus user ID. Used for e.g. remote_write."),
			"prometheus_url":                                             common.ComputedStringWithDescription("Prometheus url for this instance."),
			"prometheus_name":                                            common.ComputedStringWithDescription("Prometheus name for this instance."),
			"prometheus_remote_endpoint":                                 common.ComputedStringWithDescription("Use this URL to query hosted metrics data e.g. Prometheus data source in Grafana"),
			"prometheus_remote_write_endpoint":                           common.ComputedStringWithDescription("Use this URL to send prometheus metrics to Grafana cloud"),
			"prometheus_status":                                          common.ComputedStringWithDescription("Prometheus status for this instance."),
			"prometheus_private_connectivity_info_private_dns":           privateConnectivityDescription("Private DNS", "Prometheus"),
			"prometheus_private_connectivity_info_service_name":          privateConnectivityDescription("Service Name", "Prometheus"),
			"prometheus_private_connectivity_info_service_attachment":    privateConnectivityServiceAttachmentDescription("Prometheus"),
			"prometheus_private_connectivity_info_domain_names":          privateConnectivityDomainNamesDescription("Prometheus"),
			"prometheus_private_connectivity_info_regions":               privateConnectivityArrayDescription("Regions", "Prometheus"),
			"prometheus_private_connectivity_info_availability_zones":    privateConnectivityArrayDescription("Availability Zones", "Prometheus"),
			"prometheus_private_connectivity_info_availability_zone_ids": privateConnectivityArrayDescription("Availability Zone IDs", "Prometheus"),
			"prometheus_ip_allow_list_cname":                             ipAllowListCNAMEDescription("the Prometheus instance"),
			"prometheus_allowlist_url":                                   allowlistURLDescription("the Prometheus instance"),

			// Alertmanager
			"alertmanager_user_id":             common.ComputedIntWithDescription("User ID of the Alertmanager instance configured for this stack."),
			"alertmanager_name":                common.ComputedStringWithDescription("Name of the Alertmanager instance configured for this stack."),
			"alertmanager_url":                 common.ComputedStringWithDescription("Base URL of the Alertmanager instance configured for this stack."),
			"alertmanager_status":              common.ComputedStringWithDescription("Status of the Alertmanager instance configured for this stack."),
			"alertmanager_ip_allow_list_cname": ipAllowListCNAMEDescription("the Alertmanager instances"),
			"alertmanager_allowlist_url":       allowlistURLDescription("the Alertmanager instances"),

			// Synthetic Monitoring
			"sm_url": common.ComputedStringWithDescription("Base URL of the Synthetic Monitoring API for this stack's region. This can be used with the `sm_url` provider config option. Note: Synthetic Monitoring requires activation either via the `grafana_synthetic_monitoring_installation` resource or manually in the Grafana Cloud UI before it can be used."),

			// OnCall
			"oncall_api_url": common.ComputedStringWithDescription("Base URL of the OnCall API instance configured for this stack."),

			// Logs (Loki)
			"logs_user_id": common.ComputedInt(),
			"logs_name":    common.ComputedString(),
			"logs_url":     common.ComputedString(),
			"logs_status":  common.ComputedString(),
			"logs_private_connectivity_info_private_dns":           privateConnectivityDescription("Private DNS", "Logs"),
			"logs_private_connectivity_info_service_name":          privateConnectivityDescription("Service Name", "Logs"),
			"logs_private_connectivity_info_service_attachment":    privateConnectivityServiceAttachmentDescription("Logs"),
			"logs_private_connectivity_info_domain_names":          privateConnectivityDomainNamesDescription("Logs"),
			"logs_private_connectivity_info_regions":               privateConnectivityArrayDescription("Regions", "Logs"),
			"logs_private_connectivity_info_availability_zones":    privateConnectivityArrayDescription("Availability Zones", "Logs"),
			"logs_private_connectivity_info_availability_zone_ids": privateConnectivityArrayDescription("Availability Zone IDs", "Logs"),
			"logs_ip_allow_list_cname":                             ipAllowListCNAMEDescription("the Logs instance"),
			"logs_allowlist_url":                                   allowlistURLDescription("the Logs instance"),

			// Traces (Tempo)
			"traces_user_id": common.ComputedInt(),
			"traces_name":    common.ComputedString(),
			"traces_url":     common.ComputedStringWithDescription("Base URL of the Traces instance configured for this stack. To use this in the Tempo data source in Grafana, append `/tempo` to the URL."),
			"traces_status":  common.ComputedString(),
			"traces_private_connectivity_info_private_dns":           privateConnectivityDescription("Private DNS", "Traces"),
			"traces_private_connectivity_info_service_name":          privateConnectivityDescription("Service Name", "Traces"),
			"traces_private_connectivity_info_service_attachment":    privateConnectivityServiceAttachmentDescription("Traces"),
			"traces_private_connectivity_info_domain_names":          privateConnectivityDomainNamesDescription("Traces"),
			"traces_private_connectivity_info_regions":               privateConnectivityArrayDescription("Regions", "Traces"),
			"traces_private_connectivity_info_availability_zones":    privateConnectivityArrayDescription("Availability Zones", "Traces"),
			"traces_private_connectivity_info_availability_zone_ids": privateConnectivityArrayDescription("Availability Zone IDs", "Traces"),
			"traces_ip_allow_list_cname":                             ipAllowListCNAMEDescription("the Traces instance"),
			"traces_allowlist_url":                                   allowlistURLDescription("the Traces instance"),

			// Profiles (Pyroscope)
			"profiles_user_id": common.ComputedInt(),
			"profiles_name":    common.ComputedString(),
			"profiles_url":     common.ComputedString(),
			"profiles_status":  common.ComputedString(),
			"profiles_private_connectivity_info_private_dns":           privateConnectivityDescription("Private DNS", "Profiles"),
			"profiles_private_connectivity_info_service_name":          privateConnectivityDescription("Service Name", "Profiles"),
			"profiles_private_connectivity_info_service_attachment":    privateConnectivityServiceAttachmentDescription("Profiles"),
			"profiles_private_connectivity_info_domain_names":          privateConnectivityDomainNamesDescription("Profiles"),
			"profiles_private_connectivity_info_regions":               privateConnectivityArrayDescription("Regions", "Profiles"),
			"profiles_private_connectivity_info_availability_zones":    privateConnectivityArrayDescription("Availability Zones", "Profiles"),
			"profiles_private_connectivity_info_availability_zone_ids": privateConnectivityArrayDescription("Availability Zone IDs", "Profiles"),
			"profiles_ip_allow_list_cname":                             ipAllowListCNAMEDescription("the Profiles instance"),
			"profiles_allowlist_url":                                   allowlistURLDescription("the Profiles instance"),

			// Graphite
			"graphite_user_id": common.ComputedInt(),
			"graphite_name":    common.ComputedString(),
			"graphite_url":     common.ComputedString(),
			"graphite_status":  common.ComputedString(),
			"graphite_private_connectivity_info_private_dns":           privateConnectivityDescription("Private DNS", "Graphite"),
			"graphite_private_connectivity_info_service_name":          privateConnectivityDescription("Service Name", "Graphite"),
			"graphite_private_connectivity_info_service_attachment":    privateConnectivityServiceAttachmentDescription("Graphite"),
			"graphite_private_connectivity_info_domain_names":          privateConnectivityDomainNamesDescription("Graphite"),
			"graphite_private_connectivity_info_regions":               privateConnectivityArrayDescription("Regions", "Graphite"),
			"graphite_private_connectivity_info_availability_zones":    privateConnectivityArrayDescription("Availability Zones", "Graphite"),
			"graphite_private_connectivity_info_availability_zone_ids": privateConnectivityArrayDescription("Availability Zone IDs", "Graphite"),
			"graphite_ip_allow_list_cname":                             ipAllowListCNAMEDescription("the Graphite instance"),
			"graphite_allowlist_url":                                   allowlistURLDescription("the Graphite instance"),

			// Fleet Management
			"fleet_management_user_id":                                         common.ComputedIntWithDescription("User ID of the Fleet Management instance configured for this stack."),
			"fleet_management_name":                                            common.ComputedStringWithDescription("Name of the Fleet Management instance configured for this stack."),
			"fleet_management_url":                                             common.ComputedStringWithDescription("Base URL of the Fleet Management instance configured for this stack."),
			"fleet_management_status":                                          common.ComputedStringWithDescription("Status of the Fleet Management instance configured for this stack."),
			"fleet_management_private_connectivity_info_private_dns":           privateConnectivityDescription("Private DNS", "Fleet Management"),
			"fleet_management_private_connectivity_info_service_name":          privateConnectivityDescription("Service Name", "Fleet Management"),
			"fleet_management_private_connectivity_info_service_attachment":    privateConnectivityServiceAttachmentDescription("Fleet Management"),
			"fleet_management_private_connectivity_info_domain_names":          privateConnectivityDomainNamesDescription("Fleet Management"),
			"fleet_management_private_connectivity_info_regions":               privateConnectivityArrayDescription("Regions", "Fleet Management"),
			"fleet_management_private_connectivity_info_availability_zones":    privateConnectivityArrayDescription("Availability Zones", "Fleet Management"),
			"fleet_management_private_connectivity_info_availability_zone_ids": privateConnectivityArrayDescription("Availability Zone IDs", "Fleet Management"),
			"fleet_management_allowlist_url":                                   allowlistURLDescription("the Fleet Management instance"),

			// Cloud Provider
			"cloud_provider_url": common.ComputedStringWithDescription("Base URL of the Cloud Provider API for this stack's cluster. This can be used with the `cloud_provider_url` provider config option to manage Cloud Provider resources for this stack."),

			// Connections
			"connections_api_url": common.ComputedStringWithDescription("Base URL of the Connections API for this stack's cluster. This can be used with the `connections_api_url` provider config option to manage Connections resources for this stack."),
			"influx_url":          common.ComputedStringWithDescription("Base URL of the InfluxDB instance configured for this stack. The username is the same as the metrics' (`prometheus_user_id` attribute of this resource). See https://grafana.com/docs/grafana-cloud/send-data/metrics/metrics-influxdb/push-from-telegraf/ for docs on how to use this."),
			"otlp_url":            common.ComputedStringWithDescription("Base URL of the OTLP instance configured for this stack. The username is the stack's ID (`id` attribute of this resource). See https://grafana.com/docs/grafana-cloud/send-data/otlp/send-data-otlp/ for docs on how to use this."),
			"otlp_private_connectivity_info_private_dns":           privateConnectivityDescription("Private DNS", "OTLP"),
			"otlp_private_connectivity_info_service_name":          privateConnectivityDescription("Service Name", "OTLP"),
			"otlp_private_connectivity_info_service_attachment":    privateConnectivityServiceAttachmentDescription("OTLP"),
			"otlp_private_connectivity_info_domain_names":          privateConnectivityDomainNamesDescription("OTLP"),
			"otlp_private_connectivity_info_regions":               privateConnectivityArrayDescription("Regions", "OTLP"),
			"otlp_private_connectivity_info_availability_zones":    privateConnectivityArrayDescription("Availability Zones", "OTLP"),
			"otlp_private_connectivity_info_availability_zone_ids": privateConnectivityArrayDescription("Availability Zone IDs", "OTLP"),

			// pdc
			"pdc_api_private_connectivity_info_private_dns":               privateConnectivityDescription("Private DNS", "PDC's API"),
			"pdc_api_private_connectivity_info_service_name":              privateConnectivityDescription("Service Name", "PDC's API"),
			"pdc_api_private_connectivity_info_service_attachment":        privateConnectivityServiceAttachmentDescription("PDC's API"),
			"pdc_api_private_connectivity_info_domain_names":              privateConnectivityDomainNamesDescription("PDC's API"),
			"pdc_api_private_connectivity_info_regions":                   privateConnectivityArrayDescription("Regions", "PDC's API"),
			"pdc_api_private_connectivity_info_availability_zones":        privateConnectivityArrayDescription("Availability Zones", "PDC's API"),
			"pdc_api_private_connectivity_info_availability_zone_ids":     privateConnectivityArrayDescription("Availability Zone IDs", "PDC's API"),
			"pdc_gateway_private_connectivity_info_private_dns":           privateConnectivityDescription("Private DNS", "PDC's Gateway"),
			"pdc_gateway_private_connectivity_info_service_name":          privateConnectivityDescription("Service Name", "PDC's Gateway"),
			"pdc_gateway_private_connectivity_info_service_attachment":    privateConnectivityServiceAttachmentDescription("PDC's Gateway"),
			"pdc_gateway_private_connectivity_info_domain_names":          privateConnectivityDomainNamesDescription("PDC's Gateway"),
			"pdc_gateway_private_connectivity_info_regions":               privateConnectivityArrayDescription("Regions", "PDC's Gateway"),
			"pdc_gateway_private_connectivity_info_availability_zones":    privateConnectivityArrayDescription("Availability Zones", "PDC's Gateway"),
			"pdc_gateway_private_connectivity_info_availability_zone_ids": privateConnectivityArrayDescription("Availability Zone IDs", "PDC's Gateway"),
		},
		CustomizeDiff: customdiff.All(
			customdiff.ComputedIf("url", func(_ context.Context, diff *schema.ResourceDiff, meta any) bool {
				return diff.HasChange("slug") && !urlSetInConfig(diff.GetRawConfig())
			}),
			customdiff.ComputedIf("alertmanager_name", func(_ context.Context, diff *schema.ResourceDiff, meta any) bool {
				return diff.HasChange("slug")
			}),
			customdiff.ComputedIf("logs_name", func(_ context.Context, diff *schema.ResourceDiff, meta any) bool {
				return diff.HasChange("slug")
			}),
			customdiff.ComputedIf("traces_name", func(_ context.Context, diff *schema.ResourceDiff, meta any) bool {
				return diff.HasChange("slug")
			}),
			customdiff.ComputedIf("prometheus_name", func(_ context.Context, diff *schema.ResourceDiff, meta any) bool {
				return diff.HasChange("slug")
			}),
		),
	}

	return common.NewLegacySDKResource(
		common.CategoryCloud,
		"grafana_cloud_stack",
		resourceStackID,
		schema,
	).
		WithLister(cloudListerFunction(listStacks)).
		WithPreferredResourceNameField("name")
}

func urlSetInConfig(rawConfig cty.Value) bool {
	if rawConfig.IsNull() || !rawConfig.IsKnown() || !rawConfig.Type().IsObjectType() {
		return false
	}
	if !rawConfig.Type().HasAttribute("url") {
		return false
	}

	return !rawConfig.GetAttr("url").IsNull()
}

func listStacks(ctx context.Context, client *gcom.APIClient, data *ListerData) ([]string, error) {
	stacks, err := data.Stacks(ctx, client)
	if err != nil {
		return nil, err
	}

	var stackSlugs []string
	for _, stack := range stacks {
		stackSlugs = append(stackSlugs, stack.Slug)
	}
	return stackSlugs, nil
}

func createStack(ctx context.Context, d *schema.ResourceData, client *gcom.APIClient) diag.Diagnostics {
	deleteProtection := d.Get("delete_protection").(bool)
	falsePtr := false
	stack := gcom.StackCreateRequestV1{
		Name:        d.Get("name").(string),
		Slug:        d.Get("slug").(string),
		Url:         *gcom.NewNullableString(common.Ref(d.Get("url").(string))),
		Region:      d.Get("region_slug").(string),
		Description: *gcom.NewNullableString(common.Ref(d.Get("description").(string))),
		Labels:      common.Ref(common.UnpackMap[string](d.Get("labels"))),
		// we set delete protection to false on the creation, that allows deleting a tainted resource
		// should the creation fail partially.
		DeleteProtection: *gcom.NewNullableBool(&falsePtr),
	}

	var existing *gcom.FormattedApiInstance
	var httpResp *http.Response
	getErr := common.RetryRequest(ctx, "get stack instance", func() (*http.Response, error) {
		s, hr, execErr := client.InstancesAPI.GetInstance(ctx, stack.Slug).Execute()
		existing, httpResp = s, hr
		return hr, execErr
	})
	if getErr != nil && httpResp != nil && httpResp.StatusCode != http.StatusNotFound {
		return apiError(getErr)
	}
	if existing != nil && existing.Status != "deleted" {
		existingStackError := fmt.Errorf(
			"could not create stack: That URL has already been taken, please try an alternate URL: %s",
			stack.Slug,
		)
		return apiError(existingStackError)
	}

	var stackCreationResponse *gcom.StackV1
	err := retry.RetryContext(ctx, 2*time.Minute, func() *retry.RetryError {
		req := client.StacksAPI.CreateStackV1(ctx).StackCreateRequestV1(stack)
		createdStack, httpResp, err := req.Execute()
		switch {
		case err != nil && httpResp != nil && httpResp.StatusCode == http.StatusConflict:
			// 409 Conflict — the slug is unavailable. GCOM returns this for several reasons:
			//   1. A stack with the same slug is still active (real conflict).
			//   2. A stack with the same slug was deleted within the GCOM grace period (~30s).
			//   3. Downstream systems (stack-state-service, hosted-grafana) haven't finished cleanup.
			// Only case 2 is transient and worth retrying — the GCOM message contains
			// "deleted recently" with the grace period duration. Cases 1 and 3 are genuine
			// conflicts that won't resolve by waiting; surface those to the Terraform user.
			var gcomErr *gcom.GenericOpenAPIError
			if errors.As(err, &gcomErr) &&
				(strings.Contains(string(gcomErr.Body()), "deleted recently") || strings.Contains(string(gcomErr.Body()), "Grafana stack with the same slug already exists")) {
				// Parse the grace period from the GCOM message (e.g. "wait for 30s").
				// Fall back to 35s if the message format changes or parsing fails.
				waitTime := 35 * time.Second
				gracePeriodRe := regexp.MustCompile(`wait for (\d+)s`)
				if matches := gracePeriodRe.FindSubmatch(gcomErr.Body()); len(matches) == 2 {
					if seconds, parseErr := strconv.Atoi(string(matches[1])); parseErr == nil {
						log.Printf("[WARN] slug %s is temporarily unavailable, retrying after %s", stack.Slug, waitTime)
						waitTime = time.Duration(seconds+5) * time.Second // +5s margin for clock skew
					}
				}
				time.Sleep(waitTime)
				return retry.RetryableError(err)
			}
			// Slug is taken by an existing stack — fail outright instead of possibly adopting via GetInstance below.
			existing, _, getErr := client.InstancesAPI.GetInstance(ctx, stack.Slug).Execute()
			if getErr == nil && existing != nil && existing.Status != "deleted" {
				return retry.NonRetryableError(fmt.Errorf(
					"cannot create Grafana Cloud stack: slug %q is already used by an existing stack (id %v)",
					stack.Slug, existing.Id,
				))
			}
			return retry.NonRetryableError(err)
		case err != nil:
			// If we had an error that isn't a a conflict error (already exists), try to read the stack
			// Sometimes, the stack is created but the API returns an error (e.g. 504)
			readReq := client.InstancesAPI.GetInstance(ctx, stack.Slug)
			readStack, _, readErr := readReq.Execute()
			if readErr == nil {
				d.SetId(strconv.FormatInt(int64(readStack.Id), 10))
				return nil
			}
			time.Sleep(10 * time.Second) // Do not retry too fast, default is 500ms
			return retry.RetryableError(fmt.Errorf("failed to create stack: %w", err))
		default:
			d.SetId(strconv.FormatInt(createdStack.Id, 10))
			stackCreationResponse = createdStack
		}
		return nil
	})
	if err != nil {
		return apiError(err)
	}

	if diag := readStack(ctx, d, client); diag != nil {
		return diag
	}

	waitForReadiness := d.Get("wait_for_readiness").(bool)
	// we wait until all the resources are ready
	readinessTimeout := defaultReadinessTimeout
	if timeoutVal := d.Get("wait_for_readiness_timeout").(string); timeoutVal != "" {
		readinessTimeout, _ = time.ParseDuration(timeoutVal)
	}
	if diag := waitUntilReady(ctx, stackCreationResponse, readinessTimeout, client); diag != nil {
		// if wait for readiness is enabled we return the error
		// otherwise we persist so the terraform state has the stack
		if waitForReadiness {
			return diag
		}
		log.Printf("[WARN] stack %s was not ready within %s, continuing because wait_for_readiness is disabled", stack.Slug, readinessTimeout)
	}

	if waitForReadiness {
		if diag := waitForStackReadiness(ctx, readinessTimeout, d.Get("url").(string)); diag != nil {
			return diag
		}
	}

	// if the stack is supposed to have deletion protection, we now enable it separately
	if deleteProtection {
		// if delete protection is enabled, we need to enable it on the stack
		if err := common.RetryRequest(ctx, "enable stack delete protection", func() (*http.Response, error) {
			_, httpResp, execErr := client.StacksAPI.UpdateStackV1(ctx, stackCreationResponse.Slug).StackUpdateRequestV1(gcom.StackUpdateRequestV1{
				DeleteProtection: *gcom.NewNullableBool(&deleteProtection),
			}).Execute()
			return httpResp, execErr
		}); err != nil {
			return apiError(err)
		}
	}

	return nil
}

func waitUntilReady(ctx context.Context, stack *gcom.StackV1, timeout time.Duration, client *gcom.APIClient) diag.Diagnostics {
	start := time.Now()
	var lastError error
	for time.Since(start) < timeout {
		req := client.StacksAPI.CheckStackReadinessV1(ctx, fmt.Sprintf("%d", stack.Id))
		response, _, err := req.Execute()
		if err != nil {
			lastError = err
			time.Sleep(1 * time.Second)
			continue
		}
		lastError = nil
		if response.Ready {
			return nil
		}
		time.Sleep(1 * time.Second)
	}
	if lastError != nil {
		return apiError(lastError)
	}
	return diag.Errorf("stack %s was not ready within %s", stack.Slug, timeout)
}

func updateStack(ctx context.Context, d *schema.ResourceData, client *gcom.APIClient) diag.Diagnostics {
	id, err := resourceStackID.Single(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	// Default to the slug if the URL is not set
	url := d.Get("url").(string)
	if url == "" {
		url = defaultStackURL(d.Get("slug").(string))
	}

	stack := gcom.StackUpdateRequestV1{
		Name:             *gcom.NewNullableString(common.Ref(d.Get("name").(string))),
		Slug:             *gcom.NewNullableString(common.Ref(d.Get("slug").(string))),
		Description:      *gcom.NewNullableString(common.Ref(d.Get("description").(string))),
		Url:              *gcom.NewNullableString(&url),
		Labels:           common.Ref(common.UnpackMap[string](d.Get("labels"))),
		DeleteProtection: *gcom.NewNullableBool(common.Ref(d.Get("delete_protection").(bool))),
	}
	if err := common.RetryRequest(ctx, "update stack", func() (*http.Response, error) {
		_, httpResp, execErr := client.StacksAPI.UpdateStackV1(ctx, id.(string)).StackUpdateRequestV1(stack).Execute()
		return httpResp, execErr
	}); err != nil {
		return apiError(err)
	}

	if diag := readStack(ctx, d, client); diag != nil {
		return diag
	}

	if d.Get("wait_for_readiness").(bool) {
		timeout := defaultReadinessTimeout
		if timeoutVal := d.Get("wait_for_readiness_timeout").(string); timeoutVal != "" {
			timeout, _ = time.ParseDuration(timeoutVal)
		}
		return waitForStackReadiness(ctx, timeout, d.Get("url").(string))
	}
	return nil
}

func deleteStack(ctx context.Context, d *schema.ResourceData, client *gcom.APIClient) diag.Diagnostics {
	id, err := resourceStackID.Single(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	err = common.RetryRequest(ctx, "delete stack", func() (*http.Response, error) {
		_, httpResp, execErr := client.StacksAPI.DeleteStackV1(ctx, id.(string)).Execute()
		return httpResp, execErr
	})
	return apiError(err)
}

func readStack(ctx context.Context, d *schema.ResourceData, client *gcom.APIClient) diag.Diagnostics {
	id, err := resourceStackID.Single(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	var stack *gcom.FormattedApiInstance
	getErr := common.RetryRequest(ctx, "read stack", func() (*http.Response, error) {
		s, httpResp, execErr := client.InstancesAPI.GetInstance(ctx, id.(string)).Execute()
		stack = s
		return httpResp, execErr
	})
	if err, shouldReturn := common.CheckReadError("stack", d, getErr); shouldReturn {
		return err
	}

	if stack.Status == "deleted" {
		return common.WarnMissing("stack", d)
	}

	var connections *gcom.StackConnectionsV1
	err = retry.RetryContext(ctx, 2*time.Minute, func() *retry.RetryError {
		resp, httpResp, err := client.StacksAPI.GetStackConnectionsV1(ctx, id.(string)).Execute()
		if err != nil {
			if httpResp != nil && httpResp.StatusCode == http.StatusNotFound {
				return retry.RetryableError(err)
			}
			return retry.NonRetryableError(err)
		}
		connections = resp
		return nil
	})
	if err != nil {
		return apiError(err)
	}

	var legacyConnections *gcom.FormattedApiInstanceConnections
	err = retry.RetryContext(ctx, 2*time.Minute, func() *retry.RetryError {
		resp, httpResp, err := client.InstancesAPI.GetConnections(ctx, id.(string)).Execute()
		if err != nil {
			if httpResp != nil && httpResp.StatusCode == http.StatusNotFound {
				return retry.RetryableError(err)
			}
			return retry.NonRetryableError(err)
		}
		legacyConnections = resp
		return nil
	})
	if err != nil {
		return apiError(err)
	}

	ipAllowListCNAMByTenantType := ipAllowListCNAMByTenantType(legacyConnections.GetPrivateConnectivityInfo().Tenants)
	allowlistURLByTenantType := allowlistURLByTenantType(legacyConnections.GetPrivateConnectivityInfo().Tenants)

	if err := flattenStack(d, stack, connections, ipAllowListCNAMByTenantType, allowlistURLByTenantType); err != nil {
		return diag.FromErr(err)
	}
	// Always set the wait attribute to true after creation
	// It no longer matters and this will prevent drift if the stack was imported
	// The "if" condition is here to allow using the same Read function for the data source
	if v, ok := d.GetOk("wait_for_readiness"); ok && !v.(bool) {
		d.Set("wait_for_readiness", true)
	}

	return nil
}

func flattenStack(
	d *schema.ResourceData,
	stack *gcom.FormattedApiInstance,
	connections *gcom.StackConnectionsV1,
	ipAllowListCNAMByTenantType map[string]string,
	allowlistURLByTenantType map[string]string,
) error {
	id := strconv.FormatInt(int64(stack.Id), 10)

	tenants := connections.GetTenants()

	d.SetId(id)
	d.Set("name", stack.Name)
	d.Set("slug", stack.Slug)
	d.Set("url", stack.Url)
	// The GCOM tenant name is "grafana" (singular) but the schema attribute
	// key is "grafanas_ip_allow_list_cname" (plural). Pass the schema prefix
	// "grafanas" to addIPAllowListIfPresent so d.Set uses the correct key.
	addIPAllowListIfPresent(d, "grafanas", "grafana", ipAllowListCNAMByTenantType)
	addAllowlistURLIfPresent(d, "grafanas", "grafana", allowlistURLByTenantType)

	d.Set("status", stack.Status)
	d.Set("region_slug", stack.RegionSlug)
	d.Set("cluster_slug", stack.ClusterSlug)
	d.Set("cluster_name", stack.ClusterName)
	d.Set("description", stack.Description)
	d.Set("labels", stack.Labels)
	d.Set("delete_protection", stack.DeleteProtection)

	d.Set("org_id", stack.OrgId)
	d.Set("org_slug", stack.OrgSlug)
	d.Set("org_name", stack.OrgName)

	d.Set("prometheus_user_id", stack.HmInstancePromId)
	d.Set("prometheus_url", stack.HmInstancePromUrl)
	d.Set("prometheus_name", stack.HmInstancePromName)
	reURL, err := appendPath(stack.HmInstancePromUrl, "/api/prom")
	if err != nil {
		return err
	}
	d.Set("prometheus_remote_endpoint", reURL)
	rweURL, err := appendPath(stack.HmInstancePromUrl, "/api/prom/push")
	if err != nil {
		return err
	}
	d.Set("prometheus_remote_write_endpoint", rweURL)
	d.Set("prometheus_status", stack.HmInstancePromStatus)
	setPrivateConnectivityInfoForTenant(d, "prometheus", "prometheus", tenants)
	addIPAllowListIfPresent(d, "prometheus", "prometheus", ipAllowListCNAMByTenantType)
	addAllowlistURLIfPresent(d, "prometheus", "prometheus", allowlistURLByTenantType)

	d.Set("logs_user_id", stack.HlInstanceId)
	d.Set("logs_url", stack.HlInstanceUrl)
	d.Set("logs_name", stack.HlInstanceName)
	d.Set("logs_status", stack.HlInstanceStatus)
	setPrivateConnectivityInfoForTenant(d, "logs", "logs", tenants)
	addIPAllowListIfPresent(d, "logs", "logs", ipAllowListCNAMByTenantType)
	addAllowlistURLIfPresent(d, "logs", "logs", allowlistURLByTenantType)

	d.Set("alertmanager_user_id", stack.AmInstanceId)
	d.Set("alertmanager_name", stack.AmInstanceName)
	d.Set("alertmanager_url", stack.AmInstanceUrl)
	d.Set("alertmanager_status", stack.AmInstanceStatus)
	addIPAllowListIfPresent(d, "alertmanager", "alerts", ipAllowListCNAMByTenantType)
	addAllowlistURLIfPresent(d, "alertmanager", "alerts", allowlistURLByTenantType)

	d.Set("sm_url", stack.RegionSyntheticMonitoringApiUrl)

	if services, ok := connections.GetServicesOk(); ok {
		if oncallURL, urlOk := services.GetOncallApiUrlOk(); urlOk {
			d.Set("oncall_api_url", *oncallURL)
		}
		if influxURL, urlOk := services.GetInfluxUrlOk(); urlOk {
			d.Set("influx_url", *influxURL)
		}
	}

	d.Set("traces_user_id", stack.HtInstanceId)
	d.Set("traces_name", stack.HtInstanceName)
	d.Set("traces_url", stack.HtInstanceUrl)
	d.Set("traces_status", stack.HtInstanceStatus)
	setPrivateConnectivityInfoForTenant(d, "traces", "traces", tenants)
	addIPAllowListIfPresent(d, "traces", "traces", ipAllowListCNAMByTenantType)
	addAllowlistURLIfPresent(d, "traces", "traces", allowlistURLByTenantType)

	d.Set("profiles_user_id", stack.HpInstanceId)
	d.Set("profiles_name", stack.HpInstanceName)
	d.Set("profiles_url", stack.HpInstanceUrl)
	d.Set("profiles_status", stack.HpInstanceStatus)
	setPrivateConnectivityInfoForTenant(d, "profiles", "profiles", tenants)
	addIPAllowListIfPresent(d, "profiles", "profiles", ipAllowListCNAMByTenantType)
	addAllowlistURLIfPresent(d, "profiles", "profiles", allowlistURLByTenantType)

	d.Set("graphite_user_id", stack.HmInstanceGraphiteId)
	d.Set("graphite_name", stack.HmInstanceGraphiteName)
	d.Set("graphite_url", stack.HmInstanceGraphiteUrl)
	d.Set("graphite_status", stack.HmInstanceGraphiteStatus)
	setPrivateConnectivityInfoForTenant(d, "graphite", "graphite", tenants)
	addIPAllowListIfPresent(d, "graphite", "graphite", ipAllowListCNAMByTenantType)
	addAllowlistURLIfPresent(d, "graphite", "graphite", allowlistURLByTenantType)

	d.Set("fleet_management_user_id", stack.AgentManagementInstanceId)
	d.Set("fleet_management_name", stack.AgentManagementInstanceName)
	d.Set("fleet_management_url", stack.AgentManagementInstanceUrl)
	d.Set("fleet_management_status", stack.AgentManagementInstanceStatus)
	setPrivateConnectivityInfoForTenant(d, "fleet_management", "agent-management", tenants)
	addAllowlistURLIfPresent(d, "fleet_management", "agent-management", allowlistURLByTenantType)

	addPrivateConnectivityInfo(d, "otlp", &gcom.BasicPrivateConnectivityInfo{})
	if otlp, ok := connections.GetOtlpOk(); ok {
		if otlpURL, urlOk := otlp.GetUrlOk(); urlOk {
			d.Set("otlp_url", *otlpURL)
		}
		if info, infoOk := otlp.GetPrivateConnectivityInfoOk(); infoOk {
			addPrivateConnectivityInfo(d, "otlp", info)
		}
	}
	addPrivateConnectivityInfo(d, "pdc_api", &gcom.BasicPrivateConnectivityInfo{})
	addPrivateConnectivityInfo(d, "pdc_gateway", &gcom.BasicPrivateConnectivityInfo{})
	if pdc, ok := connections.GetPdcOk(); ok {
		addPrivateConnectivityInfo(d, "pdc_api", &pdc.Api)
		addPrivateConnectivityInfo(d, "pdc_gateway", &pdc.Gateway)
	}

	// Derive the domain suffix from an API-returned URL so that both the old
	// flat convention (*.grafana.net) and the new hierarchical convention
	// (*.<csp>-<csp-region>-<counter>.grafana.net) produce correct URLs.
	//
	// NOTE: This is a stopgap. The plan is for the Grafana API to return
	// these URLs directly, removing this derivation.
	domainSuffix := "grafana.net"
	if suffix, err := DomainSuffixFromURL(stack.HmInstancePromUrl); err == nil {
		domainSuffix = suffix
	}
	d.Set("cloud_provider_url", fmt.Sprintf("https://cloud-provider-api-%s.%s", stack.ClusterSlug, domainSuffix))
	d.Set("connections_api_url", fmt.Sprintf("https://connections-api-%s.%s", stack.ClusterSlug, domainSuffix))

	return nil
}

func runIfTenantFound(
	tenants []gcom.StackConnectionTenantV1,
	tenantType string,
	action func(gcom.StackConnectionTenantV1),
) {
	for _, tenant := range tenants {
		if tenant.Type == tenantType {
			action(tenant)
			break
		}
	}
}

func ipAllowListCNAMByTenantType(tenants []gcom.TenantsInner) map[string]string {
	result := make(map[string]string, len(tenants))
	for _, tenant := range tenants {
		if cname := tenant.IpAllowListCNAME.Get(); cname != nil {
			result[tenant.Type] = *cname
		}
	}
	return result
}

func allowlistURLByTenantType(tenants []gcom.TenantsInner) map[string]string {
	result := make(map[string]string, len(tenants))
	for _, tenant := range tenants {
		if url := tenant.AllowlistUrl.Get(); url != nil {
			result[tenant.Type] = *url
		}
	}
	return result
}

func addIPAllowListIfPresent(
	d *schema.ResourceData,
	schemaPrefix, tenantType string,
	ipAllowListCNAMByTenantType map[string]string,
) {
	if cname, ok := ipAllowListCNAMByTenantType[tenantType]; ok {
		d.Set(fmt.Sprintf("%s_ip_allow_list_cname", schemaPrefix), cname)
	}
}

func setPrivateConnectivityInfoForTenant(
	d *schema.ResourceData,
	prefix, tenantType string,
	tenants []gcom.StackConnectionTenantV1,
) {
	addPrivateConnectivityInfo(d, prefix, &gcom.BasicPrivateConnectivityInfo{})
	runIfTenantFound(tenants, tenantType, func(tenant gcom.StackConnectionTenantV1) {
		if info, ok := tenant.GetPrivateConnectivityInfoOk(); ok {
			addPrivateConnectivityInfo(d, prefix, info)
		}
	})
}

func addAllowlistURLIfPresent(
	d *schema.ResourceData,
	schemaPrefix, tenantType string,
	allowlistURLByTenantType map[string]string,
) {
	if url, ok := allowlistURLByTenantType[tenantType]; ok {
		d.Set(fmt.Sprintf("%s_allowlist_url", schemaPrefix), url)
	}
}

func addPrivateConnectivityInfo(d *schema.ResourceData, preffix string, info *gcom.BasicPrivateConnectivityInfo) {
	if info == nil {
		return
	}
	d.Set(fmt.Sprintf("%s_private_connectivity_info_private_dns", preffix), info.GetPrivateDNS())
	d.Set(fmt.Sprintf("%s_private_connectivity_info_service_name", preffix), info.GetServiceName())
	d.Set(fmt.Sprintf("%s_private_connectivity_info_service_attachment", preffix), info.GetServiceAttachment())
	d.Set(fmt.Sprintf("%s_private_connectivity_info_domain_names", preffix), stringSliceOrEmpty(info.GetDomainNames()))
	d.Set(fmt.Sprintf("%s_private_connectivity_info_regions", preffix), stringSliceOrEmpty(info.Regions))
	d.Set(fmt.Sprintf("%s_private_connectivity_info_availability_zones", preffix), stringSliceOrEmpty(info.AvailabilityZones))
	d.Set(fmt.Sprintf("%s_private_connectivity_info_availability_zone_ids", preffix), stringSliceOrEmpty(info.AvailabilityZoneIds))
}

func stringSliceOrEmpty(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// DomainSuffixFromURL extracts the domain suffix from a URL's hostname by
// stripping the leftmost DNS label. For example:
//
//	"https://prometheus-prod-01-eu-west-0.grafana.net" → "grafana.net"
//	"https://prometheus-prod-04.csp-region-1.grafana.net" → "csp-region-1.grafana.net"
func DomainSuffixFromURL(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("parsing URL: %w", err)
	}
	host := u.Hostname()
	idx := strings.Index(host, ".")
	if idx < 0 || idx >= len(host)-1 {
		return "", fmt.Errorf("hostname %q has no domain suffix", host)
	}
	return host[idx+1:], nil
}

// Append path to baseurl
func appendPath(baseURL, path string) (string, error) {
	bu, err := url.Parse(baseURL)
	if err != nil {
		return "", err
	}
	u, err := bu.Parse(path)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

// waitForStackReadiness retries until the stack is ready, verified by querying the Grafana URL
func waitForStackReadiness(ctx context.Context, timeout time.Duration, stackURL string) diag.Diagnostics {
	healthURL, joinErr := url.JoinPath(stackURL, "api", "health")
	if joinErr != nil {
		return diag.FromErr(joinErr)
	}
	wakePath, joinErr := url.JoinPath(stackURL, "login")
	if joinErr != nil {
		return diag.FromErr(joinErr)
	}
	wakeURL := wakePath + "?disableAutoLogin=true"

	err := retry.RetryContext(ctx, timeout, func() *retry.RetryError {
		// Query the instance login page directly. This makes the stack wake-up if it has been paused.
		// The health endpoint is helpful to check that the stack is ready, but it doesn't wake up the stack.
		stackReq, err := http.NewRequestWithContext(ctx, http.MethodGet, wakeURL, nil)
		if err != nil {
			return retry.NonRetryableError(err)
		}
		stackResp, err := http.DefaultClient.Do(stackReq)
		if err != nil {
			return retry.RetryableError(err)
		}
		defer stackResp.Body.Close()

		healthReq, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
		if err != nil {
			return retry.NonRetryableError(err)
		}
		healthResp, err := http.DefaultClient.Do(healthReq)
		if err != nil {
			return retry.RetryableError(err)
		}
		defer healthResp.Body.Close()
		if healthResp.StatusCode != 200 {
			buf := new(bytes.Buffer)
			body := ""
			_, err = buf.ReadFrom(healthResp.Body)
			if err != nil {
				body = "unable to read response body, error: " + err.Error()
			} else {
				body = buf.String()
			}
			return retry.RetryableError(fmt.Errorf("stack was not ready in %s. Status code: %d, Body: %s", timeout, healthResp.StatusCode, body))
		}

		return nil
	})
	if err != nil {
		return diag.Errorf("error waiting for stack (URL: %s) to be ready: %v", healthURL, err)
	}

	return nil
}

func waitForStackReadinessFromURL(ctx context.Context, timeout time.Duration, url string, client *gcom.APIClient) diag.Diagnostics {
	return waitForStackReadiness(ctx, timeout, url)
}

func waitForStackReadinessFromSlug(ctx context.Context, timeout time.Duration, slug string, client *gcom.APIClient) diag.Diagnostics {
	var stack *gcom.FormattedApiInstance
	if err := common.RetryRequest(ctx, "get stack instance", func() (*http.Response, error) {
		s, httpResp, execErr := client.InstancesAPI.GetInstance(ctx, slug).Execute()
		stack = s
		return httpResp, execErr
	}); err != nil {
		return apiError(err)
	}
	return waitForStackReadinessFromURL(ctx, timeout, stack.Url, client)
}

func ensureStackExistenceAndReadiness(ctx context.Context, timeout time.Duration, resource, slug string, client *gcom.APIClient, d *schema.ResourceData) diag.Diagnostics {
	var stack *gcom.FormattedApiInstance
	var httpResp *http.Response
	err := common.RetryRequest(ctx, "get stack instance", func() (*http.Response, error) {
		s, hr, execErr := client.InstancesAPI.GetInstance(ctx, slug).Execute()
		stack, httpResp = s, hr
		return hr, execErr
	})
	if err != nil && ((httpResp != nil && httpResp.StatusCode == http.StatusNotFound) || common.IsNotFoundError(err)) {
		return common.WarnMissing(resource, d)
	}
	if err != nil {
		return apiError(err)
	}
	if err := waitForStackReadinessFromURL(ctx, timeout, stack.Url, client); err != nil {
		return err
	}
	return nil
}

func defaultStackURL(slug string) string {
	return fmt.Sprintf("https://%s.grafana.net", slug)
}
