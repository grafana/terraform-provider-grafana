package appplatform

import (
	"fmt"
	"strconv"

	"github.com/grafana/terraform-provider-grafana/v5/internal/resources/appplatform/integrationschemas"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// The schema of the receiver resource, built from integrationschemas.IntegrationType: the spec, and
// one repeated block per integration type.

// Attributes of the receiver spec besides the integration blocks.
const (
	receiverTitleAttr             = "title"
	receiverDisableProvenanceAttr = "disable_provenance"
)

// receiverDefinition holds the integration types the receiver resource exposes, derived from the
// integration schema snapshot, and the Terraform type of the spec.
type receiverDefinition struct {
	types []integrationschemas.IntegrationType
	// byTypeVersion finds an integration type by its API type and settings version, as the API reports
	// them. A type can have several versions, each with its own block.
	byTypeVersion map[receiverIntegrationKey]integrationschemas.IntegrationType
	specType      types.ObjectType
}

type receiverIntegrationKey struct{ apiType, version string }

func newReceiverDefinition() (*receiverDefinition, schema.SingleNestedBlock, error) {
	integrationTypes, err := integrationschemas.Load()
	if err != nil {
		return nil, schema.SingleNestedBlock{}, err
	}
	if err := validateReceiverIntegrationNames(integrationTypes); err != nil {
		return nil, schema.SingleNestedBlock{}, err
	}

	d := &receiverDefinition{types: integrationTypes, byTypeVersion: make(map[receiverIntegrationKey]integrationschemas.IntegrationType, len(integrationTypes))}
	for _, t := range integrationTypes {
		d.byTypeVersion[receiverIntegrationKey{t.APIType, t.Version}] = t
	}

	integrationBlocks, err := receiverIntegrationBlocks(integrationTypes)
	if err != nil {
		return nil, schema.SingleNestedBlock{}, err
	}

	spec := schema.SingleNestedBlock{
		Attributes: map[string]schema.Attribute{
			receiverTitleAttr: schema.StringAttribute{
				Required:    true,
				Description: "The name of the receiver. It is the name routes and alert rules use to reference the receiver, and can be changed without recreating the receiver.",
			},
			receiverDisableProvenanceAttr: schema.BoolAttribute{
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
				Description: "Set to `true` to allow editing this resource from other sources (UI, API). Defaults to `false`, which locks the resource to Terraform management only.",
			},
		},
		Blocks: integrationBlocks,
	}
	specType, ok := spec.Type().(types.ObjectType)
	if !ok {
		return nil, spec, fmt.Errorf("unexpected receiver spec type %T", spec.Type())
	}
	d.specType = specType
	return d, spec, nil
}

func (d *receiverDefinition) elemType(it integrationschemas.IntegrationType) types.ObjectType {
	return d.specType.AttrTypes[it.TFName].(types.ListType).ElemType.(types.ObjectType)
}

// Attributes every integration block has besides the generated settings fields.
const (
	receiverIntegrationUID                   = "uid"
	receiverIntegrationDisableResolveMessage = "disable_resolve_message"
)

// receiverReservedFieldNames are integration-level names the settings fields must not collide with.
var receiverReservedFieldNames = map[string]struct{}{
	receiverIntegrationUID:                   {},
	receiverIntegrationDisableResolveMessage: {},
}

// receiverSpecReservedNames are spec-level names the integration blocks must not collide with.
var receiverSpecReservedNames = map[string]struct{}{
	receiverTitleAttr:             {},
	receiverDisableProvenanceAttr: {},
}

// validateReceiverIntegrationNames checks that the generated names do not collide with the
// attributes the resource defines itself.
func validateReceiverIntegrationNames(integrationTypes []integrationschemas.IntegrationType) error {
	for _, it := range integrationTypes {
		if _, ok := receiverSpecReservedNames[it.TFName]; ok {
			return fmt.Errorf("integration type %q maps to reserved receiver spec name %q", it.APIType, it.TFName)
		}
		for _, f := range it.Fields {
			if _, ok := receiverReservedFieldNames[f.TFName]; ok {
				return fmt.Errorf("field %s/%s maps to reserved name %q", it.APIType, f.APIName, f.TFName)
			}
		}
	}
	return nil
}

// receiverIntegrationBlocks builds the spec blocks, one repeated block per exposed integration type.
func receiverIntegrationBlocks(integrationTypes []integrationschemas.IntegrationType) (map[string]schema.Block, error) {
	blocks := make(map[string]schema.Block, len(integrationTypes))
	for _, t := range integrationTypes {
		attrs := map[string]schema.Attribute{
			receiverIntegrationUID: schema.StringAttribute{
				Required:    true,
				Description: "The UID of the integration. It identifies the integration within the receiver and is unique across all receivers in the organization.",
			},
			receiverIntegrationDisableResolveMessage: schema.BoolAttribute{
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
				Description: "Whether to disable sending resolve messages. Defaults to `false`.",
			},
		}
		nestedBlocks := map[string]schema.Block{}
		if err := addReceiverFields(attrs, nestedBlocks, t.Fields); err != nil {
			return nil, fmt.Errorf("integration type %q: %w", t.APIType, err)
		}

		blocks[t.TFName] = schema.ListNestedBlock{
			Description: fmt.Sprintf("A %s integration, using version `%s` of its settings.", t.Name, t.Version),
			NestedObject: schema.NestedBlockObject{
				Attributes: attrs,
				Blocks:     nestedBlocks,
			},
		}
	}
	return blocks, nil
}

// addReceiverFields adds the attributes and blocks of fields. An object field (like webhook
// payload) is an optional SingleNestedAttribute whose own fields keep their Required flags: they
// are only checked when the object is set.
func addReceiverFields(attrs map[string]schema.Attribute, blocks map[string]schema.Block, fields []*integrationschemas.Field) error {
	for _, f := range fields {
		switch f.Kind {
		case integrationschemas.KindObject:
			a, err := receiverObjectAttribute(f)
			if err != nil {
				return err
			}
			attrs[f.TFName] = a
		case integrationschemas.KindObjectList:
			nestedAttrs := map[string]schema.Attribute{}
			nestedBlocks := map[string]schema.Block{}
			if err := addReceiverFields(nestedAttrs, nestedBlocks, f.Children); err != nil {
				return err
			}
			blocks[f.TFName] = schema.ListNestedBlock{
				Description: f.Description,
				NestedObject: schema.NestedBlockObject{
					Attributes: nestedAttrs,
					Blocks:     nestedBlocks,
				},
			}
		default:
			attrs[f.TFName] = receiverAttribute(f)
		}
	}
	return nil
}

// receiverObjectAttribute returns the optional SingleNestedAttribute of an object field. Attributes
// cannot contain blocks, so a list of objects inside an object is not supported.
func receiverObjectAttribute(f *integrationschemas.Field) (schema.SingleNestedAttribute, error) {
	nestedAttrs := map[string]schema.Attribute{}
	nestedBlocks := map[string]schema.Block{}
	if err := addReceiverFields(nestedAttrs, nestedBlocks, f.Children); err != nil {
		return schema.SingleNestedAttribute{}, err
	}
	if len(nestedBlocks) > 0 {
		return schema.SingleNestedAttribute{}, fmt.Errorf("object field %q contains a list of objects, which a nested attribute cannot hold", f.TFName)
	}
	return schema.SingleNestedAttribute{
		Description: f.Description,
		Optional:    true,
		Sensitive:   f.Sensitive,
		Attributes:  nestedAttrs,
	}, nil
}

// receiverAttribute returns the Terraform attribute of a field that is not a nested object.
func receiverAttribute(f *integrationschemas.Field) schema.Attribute {
	desc, required, sensitive := f.Description, f.Required, f.Sensitive
	optional := !required
	switch f.Kind {
	case integrationschemas.KindInt:
		a := schema.Int64Attribute{Optional: optional, Required: required, Sensitive: sensitive, Description: desc}
		if len(f.AllowedValues) > 0 {
			allowed := make([]int64, 0, len(f.AllowedValues))
			for _, v := range f.AllowedValues {
				if n, err := strconv.ParseInt(v, 10, 64); err == nil {
					allowed = append(allowed, n)
				}
			}
			a.Validators = []validator.Int64{int64validator.OneOf(allowed...)}
		}
		return a
	case integrationschemas.KindBool:
		return schema.BoolAttribute{Optional: optional, Required: required, Sensitive: sensitive, Description: desc}
	case integrationschemas.KindStringList, integrationschemas.KindJoinedStringList:
		return schema.ListAttribute{ElementType: types.StringType, Optional: optional, Required: required, Sensitive: sensitive, Description: desc}
	case integrationschemas.KindStringMap:
		return schema.MapAttribute{ElementType: types.StringType, Optional: optional, Required: required, Sensitive: sensitive, Description: desc}
	default:
		a := schema.StringAttribute{Optional: optional, Required: required, Sensitive: sensitive, Description: desc}
		if len(f.AllowedValues) > 0 {
			if f.CaseInsensitive {
				a.Validators = []validator.String{stringvalidator.OneOfCaseInsensitive(f.AllowedValues...)}
			} else {
				a.Validators = []validator.String{stringvalidator.OneOf(f.AllowedValues...)}
			}
		}
		return a
	}
}
