package appplatform

import (
	"context"
	"testing"

	"github.com/grafana/terraform-provider-grafana/v5/internal/resources/appplatform/integrationschemas"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/require"
)

func TestReceiverIntegrationBlocksAreValidFrameworkSchema(t *testing.T) {
	integrationTypes, err := integrationschemas.Load()
	require.NoError(t, err)
	require.NoError(t, validateReceiverIntegrationNames(integrationTypes))

	blocks, err := receiverIntegrationBlocks(integrationTypes)
	require.NoError(t, err)
	require.Len(t, blocks, len(integrationTypes))

	// ValidateImplementation checks names, defaults and required/optional/computed combinations
	// for every nested attribute and block.
	s := schema.Schema{Blocks: map[string]schema.Block{
		"spec": schema.SingleNestedBlock{Blocks: blocks},
	}}
	diags := s.ValidateImplementation(context.Background())
	require.False(t, diags.HasError(), "%v", diags)
}

func TestReceiverObjectFieldsAreNestedAttributes(t *testing.T) {
	integrationTypes, err := integrationschemas.Load()
	require.NoError(t, err)
	blocks, err := receiverIntegrationBlocks(integrationTypes)
	require.NoError(t, err)

	webhook := blocks["webhook_v1"].(schema.ListNestedBlock).NestedObject
	require.Empty(t, webhook.Blocks, "object fields are attributes, not blocks")

	nested := func(attrs map[string]schema.Attribute, name string) schema.SingleNestedAttribute {
		t.Helper()
		a, ok := attrs[name].(schema.SingleNestedAttribute)
		require.True(t, ok, "%s is %T, want SingleNestedAttribute", name, attrs[name])
		require.True(t, a.Optional, "%s must stay optional", name)
		require.False(t, a.Required, name)
		return a
	}

	payload := nested(webhook.Attributes, "payload")
	require.True(t, payload.Attributes["template"].IsRequired())
	require.True(t, payload.Attributes["vars"].IsOptional())

	hmac := nested(webhook.Attributes, "hmac_config")
	require.True(t, hmac.Attributes["secret"].IsRequired())
	require.True(t, hmac.Attributes["header"].IsOptional())

	httpConfig := nested(webhook.Attributes, "http_config")
	oauth2 := nested(httpConfig.Attributes, "oauth2")
	for _, name := range []string{"token_url", "client_id", "client_secret"} {
		require.True(t, oauth2.Attributes[name].IsRequired(), name)
	}
	nested(oauth2.Attributes, "tls_config")
	nested(oauth2.Attributes, "proxy_config")

	nested(webhook.Attributes, "tls_config")
	nested(blocks["mqtt_v1"].(schema.ListNestedBlock).NestedObject.Attributes, "tls_config")
	nested(blocks["sns_v1"].(schema.ListNestedBlock).NestedObject.Attributes, "sigv4")

	// Required fields keep their descriptions as is, with no "when the block is set" note.
	require.NotContains(t, payload.Attributes["template"].GetDescription(), "block")
}

// TestReceiverNestedAttributesKeepTheStateType checks that turning the object fields from single
// nested blocks into single nested attributes did not change the Terraform type of the spec, so
// state written by provider 4.x decodes without a state upgrader.
func TestReceiverNestedAttributesKeepTheStateType(t *testing.T) {
	_, spec, err := newReceiverDefinition()
	require.NoError(t, err)

	legacy := schema.SingleNestedBlock{Attributes: spec.Attributes, Blocks: map[string]schema.Block{}}
	for name, b := range spec.Blocks {
		lb := b.(schema.ListNestedBlock)
		legacy.Blocks[name] = schema.ListNestedBlock{NestedObject: legacyBlockObject(lb.NestedObject.Attributes, lb.NestedObject.Blocks)}
	}

	require.Equal(t, legacy.Type(), spec.Type())
}

// legacyBlockObject rebuilds a nested object the way provider 4.x did: every SingleNestedAttribute
// as a SingleNestedBlock.
func legacyBlockObject(attrs map[string]schema.Attribute, blocks map[string]schema.Block) schema.NestedBlockObject {
	out := schema.NestedBlockObject{Attributes: map[string]schema.Attribute{}, Blocks: map[string]schema.Block{}}
	for name, b := range blocks {
		out.Blocks[name] = b
	}
	for name, a := range attrs {
		n, ok := a.(schema.SingleNestedAttribute)
		if !ok {
			out.Attributes[name] = a
			continue
		}
		inner := legacyBlockObject(n.Attributes, nil)
		out.Blocks[name] = schema.SingleNestedBlock{Attributes: inner.Attributes, Blocks: inner.Blocks}
	}
	return out
}

func TestReceiverObjectListInsideObjectIsRejected(t *testing.T) {
	f := &integrationschemas.Field{TFName: "outer", Kind: integrationschemas.KindObject, Children: []*integrationschemas.Field{
		{TFName: "items", Kind: integrationschemas.KindObjectList, Children: []*integrationschemas.Field{{TFName: "name"}}},
	}}
	_, err := receiverObjectAttribute(f)
	require.ErrorContains(t, err, `"outer"`)
}

func TestReceiverCaseInsensitiveSelects(t *testing.T) {
	integrationTypes, err := integrationschemas.Load()
	require.NoError(t, err)
	blocks, err := receiverIntegrationBlocks(integrationTypes)
	require.NoError(t, err)

	attrs := blocks["telegram_v1"].(schema.ListNestedBlock).NestedObject.Attributes
	validators := attrs["parse_mode"].(schema.StringAttribute).Validators
	require.Len(t, validators, 1)

	check := func(value string) bool {
		resp := &validator.StringResponse{}
		validators[0].ValidateString(context.Background(), validator.StringRequest{ConfigValue: types.StringValue(value)}, resp)
		return !resp.Diagnostics.HasError()
	}
	for _, ok := range []string{"HTML", "html", "markdownv2", "None"} {
		require.True(t, check(ok), ok)
	}
	require.False(t, check("HTLM"))

	// Other selects stay case-sensitive.
	kafka := blocks["kafka_v1"].(schema.ListNestedBlock).NestedObject.Attributes["api_version"].(schema.StringAttribute).Validators
	resp := &validator.StringResponse{}
	kafka[0].ValidateString(context.Background(), validator.StringRequest{ConfigValue: types.StringValue("V2")}, resp)
	require.True(t, resp.Diagnostics.HasError())
}
