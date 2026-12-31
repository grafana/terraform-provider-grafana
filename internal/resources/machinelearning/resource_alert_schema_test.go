package machinelearning

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
)

func TestUnitAlertSchemaDescriptions(t *testing.T) {
	resp := &resource.SchemaResponse{}
	(&alertResource{}).Schema(context.Background(), resource.SchemaRequest{}, resp)
	attrs := resp.Schema.Attributes

	checks := map[string][]string{
		"job_id":            {"job_id", "outlier_id"},
		"outlier_id":        {"outlier detector", "outlier_id"},
		"anomaly_condition": {"any", "high", "low", "job_id"},
		"no_data_state":     {"Alerting", "NoData", "OK"},
	}
	for name, wants := range checks {
		desc := attrs[name].GetDescription()
		for _, w := range wants {
			if !strings.Contains(desc, w) {
				t.Errorf("description of %q = %q, want it to mention %q", name, desc, w)
			}
		}
	}
	if strings.Contains(attrs["outlier_id"].GetDescription(), "forecast") {
		t.Errorf("outlier_id description must not mention forecast")
	}
}
