package functions_test

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/function"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grafana/terraform-provider-grafana/v5/internal/functions"
)

type defaultPolicy struct {
	Name string
	Type string
	Body string
}

// callAdaptiveTracesDefaultPolicies calls the function the way Terraform does and returns its map result.
func callAdaptiveTracesDefaultPolicies(t *testing.T, samplingPercentage types.Float64, keep ...string) (types.Map, *function.FuncError) {
	t.Helper()

	ctx := context.Background()
	f := functions.NewAdaptiveTracesDefaultPoliciesFunction()

	var def function.DefinitionResponse
	f.Definition(ctx, function.DefinitionRequest{}, &def)

	keepValues := make([]attr.Value, 0, len(keep))
	for _, value := range keep {
		keepValues = append(keepValues, types.StringValue(value))
	}
	args := function.NewArgumentsData([]attr.Value{
		samplingPercentage,
		types.SetValueMust(types.StringType, keepValues),
	})
	result, ferr := def.Definition.Return.NewResultData(ctx)
	require.Nil(t, ferr)
	resp := &function.RunResponse{Result: result}

	f.Run(ctx, function.RunRequest{Arguments: args}, resp)
	if resp.Error != nil {
		return types.Map{}, resp.Error
	}
	return resp.Result.Value().(types.Map), nil
}

// runAdaptiveTracesDefaultPolicies calls the function with a known percentage and flattens its map result.
func runAdaptiveTracesDefaultPolicies(t *testing.T, samplingPercentage float64, keep ...string) (map[string]defaultPolicy, *function.FuncError) {
	t.Helper()

	result, ferr := callAdaptiveTracesDefaultPolicies(t, types.Float64Value(samplingPercentage), keep...)
	if ferr != nil {
		return nil, ferr
	}

	got := map[string]defaultPolicy{}
	for key, element := range result.Elements() {
		attrs := element.(types.Object).Attributes()
		got[key] = defaultPolicy{
			Name: attrs["name"].(types.String).ValueString(),
			Type: attrs["type"].(types.String).ValueString(),
			Body: attrs["body"].(types.String).ValueString(),
		}
	}
	return got, nil
}

func TestUnitAdaptiveTracesDefaultPoliciesDefinition(t *testing.T) {
	var def function.DefinitionResponse
	functions.NewAdaptiveTracesDefaultPoliciesFunction().Definition(context.Background(), function.DefinitionRequest{}, &def)

	assert.False(t, def.Diagnostics.HasError(), "unexpected diagnostics: %v", def.Diagnostics)

	var validate function.DefinitionValidateResponse
	def.Definition.ValidateImplementation(context.Background(), function.DefinitionValidateRequest{FuncName: "adaptive_traces_default_policies"}, &validate)
	assert.False(t, validate.Diagnostics.HasError(), "invalid definition: %v", validate.Diagnostics)

	assert.True(t, def.Definition.Parameters[0].GetAllowUnknownValues(), "sampling_percentage must allow unknown values")
	assert.False(t, def.Definition.Parameters[1].GetAllowUnknownValues(), "keep decides the keys, so it must be known")
}

func TestUnitAdaptiveTracesDefaultPolicies(t *testing.T) {
	volumetric := func(name, body string) defaultPolicy {
		return defaultPolicy{Name: name, Type: "volumetric", Body: body}
	}
	errorsPolicy := defaultPolicy{Name: "Keep all traces with errors", Type: "status_code", Body: `{"status_codes":["ERROR"]}`}
	slow := defaultPolicy{Name: "Sample slow traces", Type: "latency", Body: `{"threshold_ms":8000}`}
	unique := defaultPolicy{Name: "Sample unique traces", Type: "diversity", Body: `{}`}

	tests := []struct {
		name               string
		samplingPercentage float64
		keep               []string
		want               map[string]defaultPolicy
	}{
		{
			name:               "recommended preset",
			samplingPercentage: 5,
			keep:               []string{"errors", "slow", "unique"},
			want: map[string]defaultPolicy{
				"volumetric": volumetric("Sample 5 percent of traces by volume", `{"sampling_percentage":5}`),
				"errors":     errorsPolicy,
				"slow":       slow,
				"unique":     unique,
			},
		},
		{
			name:               "keep more with a subset",
			samplingPercentage: 25,
			keep:               []string{"errors"},
			want: map[string]defaultPolicy{
				"volumetric": volumetric("Sample 25 percent of traces by volume", `{"sampling_percentage":25}`),
				"errors":     errorsPolicy,
			},
		},
		{
			name:               "volumetric only",
			samplingPercentage: 5,
			want: map[string]defaultPolicy{
				"volumetric": volumetric("Sample 5 percent of traces by volume", `{"sampling_percentage":5}`),
			},
		},
		{
			// The name rounds the percentage like the UI's Recommended preset, and the body keeps it exact.
			name:               "fractional percentage",
			samplingPercentage: 2.5,
			keep:               []string{"unique"},
			want: map[string]defaultPolicy{
				"volumetric": volumetric("Sample 2 percent of traces by volume", `{"sampling_percentage":2.5}`),
				"unique":     unique,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ferr := runAdaptiveTracesDefaultPolicies(t, tt.samplingPercentage, tt.keep...)
			require.Nil(t, ferr)

			require.Len(t, got, len(tt.want))
			for key, want := range tt.want {
				policy, ok := got[key]
				require.Truef(t, ok, "missing key %q", key)
				assert.Equal(t, want.Name, policy.Name, key)
				assert.Equal(t, want.Type, policy.Type, key)
				assert.JSONEq(t, want.Body, policy.Body, key)
			}
		})
	}
}

func TestUnitAdaptiveTracesDefaultPoliciesInvalidKeep(t *testing.T) {
	_, ferr := runAdaptiveTracesDefaultPolicies(t, 5, "errors", "bogus")

	require.NotNil(t, ferr)
	require.NotNil(t, ferr.FunctionArgument)
	assert.Equal(t, int64(1), *ferr.FunctionArgument)
	assert.Contains(t, ferr.Error(), `"bogus"`)
	assert.Contains(t, ferr.Error(), "errors, slow, unique")
}

func TestUnitAdaptiveTracesDefaultPoliciesUnknownSamplingPercentage(t *testing.T) {
	result, ferr := callAdaptiveTracesDefaultPolicies(t, types.Float64Unknown(), "errors")
	require.Nil(t, ferr)

	elements := result.Elements()
	require.Len(t, elements, 2)

	volumetric := elements["volumetric"].(types.Object).Attributes()
	assert.True(t, volumetric["name"].IsUnknown(), "name")
	assert.True(t, volumetric["body"].IsUnknown(), "body")
	assert.Equal(t, types.StringValue("volumetric"), volumetric["type"])

	errorsPolicy := elements["errors"].(types.Object).Attributes()
	assert.Equal(t, types.StringValue("Keep all traces with errors"), errorsPolicy["name"])
	assert.Equal(t, types.StringValue("status_code"), errorsPolicy["type"])
	assert.Equal(t, types.StringValue(`{"status_codes":["ERROR"]}`), errorsPolicy["body"])
}
