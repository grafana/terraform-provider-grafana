package functions

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/function"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ function.Function = &AdaptiveTracesDefaultPoliciesFunction{}

// AdaptiveTracesDefaultPoliciesFunction returns the sampling policies that the Adaptive Traces UI creates with its
// Recommended preset, as a map for for_each over grafana_adaptive_traces_policy. It makes no API call.
type AdaptiveTracesDefaultPoliciesFunction struct{}

func NewAdaptiveTracesDefaultPoliciesFunction() function.Function {
	return &AdaptiveTracesDefaultPoliciesFunction{}
}

// adaptiveTracesPolicy is one element of the returned map. Its fields are the grafana_adaptive_traces_policy
// attributes that the function sets. They are types.String, not string, so that the volumetric policy's name and body
// can be unknown while sampling_percentage is.
type adaptiveTracesPolicy struct {
	Name types.String `tfsdk:"name"`
	Type types.String `tfsdk:"type"`
	Body types.String `tfsdk:"body"`
}

func newAdaptiveTracesPolicy(name, policyType, body string) adaptiveTracesPolicy {
	return adaptiveTracesPolicy{
		Name: types.StringValue(name),
		Type: types.StringValue(policyType),
		Body: types.StringValue(body),
	}
}

// adaptiveTracesKeepPolicies are the policies that the keep argument selects, keyed by their keep value. They are
// copied by hand from the base recommendations in grafana/adaptive-traces-policy-api
// (pkg/baserecommendations/baserecommendations.go), which the UI's Recommended preset applies. Changes there don't
// reach this map until someone copies them again. Their bodies are fixed, so they are written as JSON literals.
//
// The keys, and adaptiveTracesVolumetricKey, end up in users' resource addresses, such as
// grafana_adaptive_traces_policy.default["errors"]. Renaming or removing a key destroys and recreates that policy in
// every configuration that uses it, so only add keys. A changed name or body reaches users as an in-place update when
// they upgrade the provider.
var adaptiveTracesKeepPolicies = map[string]adaptiveTracesPolicy{
	"errors": newAdaptiveTracesPolicy("Keep all traces with errors", "status_code", `{"status_codes":["ERROR"]}`),
	"slow":   newAdaptiveTracesPolicy("Sample slow traces", "latency", `{"threshold_ms":8000}`),
	"unique": newAdaptiveTracesPolicy("Sample unique traces", "diversity", `{}`),
}

// adaptiveTracesVolumetricKey is the map key of the volumetric policy, which the function always returns.
const adaptiveTracesVolumetricKey = "volumetric"

func (f *AdaptiveTracesDefaultPoliciesFunction) Metadata(ctx context.Context, req function.MetadataRequest, resp *function.MetadataResponse) {
	resp.Name = "adaptive_traces_default_policies"
}

func (f *AdaptiveTracesDefaultPoliciesFunction) Definition(ctx context.Context, req function.DefinitionRequest, resp *function.DefinitionResponse) {
	resp.Definition = function.Definition{
		Summary: "Default Adaptive Traces sampling policies",
		Description: "Returns the sampling policies that the Adaptive Traces UI creates with its Recommended preset, " +
			"as a map for `for_each` over `grafana_adaptive_traces_policy`. " +
			"The map always has a `volumetric` policy, and `keep` adds one policy for each of its values. " +
			"The keys are stable, so removing a `keep` value deletes only that policy, " +
			"and changing `sampling_percentage` updates only the volumetric one. " +
			"If `sampling_percentage` is known only at apply, so are the volumetric policy's `name` and `body`, " +
			"and the keys stay known. " +
			"The function makes no API call.",

		Parameters: []function.Parameter{
			function.Float64Parameter{
				Name:        "sampling_percentage",
				Description: "The percentage of traces that the volumetric policy keeps, from 0 to 100.",
				// Keeps the map's keys known, so that for_each can plan, when the percentage is known only at apply.
				AllowUnknownValues: true,
			},
			function.SetParameter{
				Name:        "keep",
				ElementType: types.StringType,
				Description: "The optional policies to include. " +
					"`errors` keeps all traces with errors, `slow` samples traces that take eight seconds or longer, " +
					"and `unique` samples unique traces. Use `[]` for none.",
			},
		},
		Return: function.MapReturn{
			ElementType: types.ObjectType{
				AttrTypes: map[string]attr.Type{
					"name": types.StringType,
					"type": types.StringType,
					"body": types.StringType,
				},
			},
		},
	}
}

func (f *AdaptiveTracesDefaultPoliciesFunction) Run(ctx context.Context, req function.RunRequest, resp *function.RunResponse) {
	var samplingPercentage types.Float64
	var keep []string

	resp.Error = function.ConcatFuncErrors(resp.Error, req.Arguments.Get(ctx, &samplingPercentage, &keep))
	if resp.Error != nil {
		return
	}

	volumetric := adaptiveTracesPolicy{
		Name: types.StringUnknown(),
		Type: types.StringValue("volumetric"),
		Body: types.StringUnknown(),
	}
	if !samplingPercentage.IsUnknown() {
		percentage := samplingPercentage.ValueFloat64()

		// The API validates the percentage when the policy is created, so only the keep values are checked here. The
		// body depends on the percentage, so it is marshalled rather than written as a literal like the keep policies.
		body, err := json.Marshal(map[string]float64{"sampling_percentage": percentage})
		if err != nil {
			resp.Error = function.ConcatFuncErrors(resp.Error,
				function.NewArgumentFuncError(0, fmt.Sprintf("Invalid sampling_percentage: %v", err)))
			return
		}

		// The name matches the one the UI's Recommended preset gives, which the API's base recommendations format with
		// %.0f. A fractional percentage is rounded in the name only, so 2.5 is named "Sample 2 percent of traces by
		// volume" and its body keeps 2.5.
		name := fmt.Sprintf("Sample %.0f percent of traces by volume", percentage)
		volumetric = newAdaptiveTracesPolicy(name, "volumetric", string(body))
	}

	policies := map[string]adaptiveTracesPolicy{adaptiveTracesVolumetricKey: volumetric}
	for _, value := range keep {
		policy, ok := adaptiveTracesKeepPolicies[value]
		if !ok {
			resp.Error = function.ConcatFuncErrors(resp.Error,
				function.NewArgumentFuncError(1, fmt.Sprintf("Invalid keep value %q, expected one of: %s",
					value, strings.Join(slices.Sorted(maps.Keys(adaptiveTracesKeepPolicies)), ", "))))
			return
		}
		policies[value] = policy
	}

	resp.Error = function.ConcatFuncErrors(resp.Error, resp.Result.Set(ctx, policies))
}
