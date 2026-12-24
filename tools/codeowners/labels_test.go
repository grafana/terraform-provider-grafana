package main

import (
	"reflect"
	"testing"
)

func TestLabelsForPaths(t *testing.T) {
	components := []component{
		{TFName: "grafana_dashboard", Type: "terraform-resource", SourceFiles: []string{"internal/resources/grafana/resource_dashboard.go"}},
		{TFName: "grafana_dashboard", Type: "terraform-data-source", SourceFiles: []string{"internal/resources/grafana/data_source_dashboard.go"}},
		{TFName: "grafana_dashboard_permission", Type: "terraform-resource", SourceFiles: []string{"internal/resources/grafana/resource_dashboard_permission.go"}},
		{TFName: "grafana_apps_alertenrichment_alertenrichment_v1beta1", Type: "terraform-resource", SourceFiles: []string{"internal/resources/appplatform/alertenrichment_resource.go"}},
	}

	tests := []struct {
		name  string
		paths []string
		want  []string
	}{
		{
			name:  "resource source and test file",
			paths: []string{"internal/resources/grafana/resource_dashboard.go", "internal/resources/grafana/resource_dashboard_test.go"},
			want:  []string{"r/dashboard"},
		},
		{
			name:  "longest prefix wins",
			paths: []string{"internal/resources/grafana/resource_dashboard_permission_test.go"},
			want:  []string{"r/dashboard_permission"},
		},
		{
			name:  "data source",
			paths: []string{"internal/resources/grafana/data_source_dashboard_test.go"},
			want:  []string{"ds/dashboard"},
		},
		{
			name:  "appplatform acceptance test",
			paths: []string{"internal/resources/appplatform/alertenrichment_resource_acc_test.go"},
			want:  []string{"r/apps_alertenrichment_alertenrichment_v1beta1"},
		},
		{
			name: "docs, examples and templates",
			paths: []string{
				"docs/data-sources/dashboard.md",
				"examples/resources/grafana_dashboard_permission/resource.tf",
				"templates/resources/dashboard.md.tmpl",
			},
			want: []string{"ds/dashboard", "r/dashboard", "r/dashboard_permission"},
		},
		{
			name:  "unrelated files",
			paths: []string{"internal/common/client.go", "README.md", "internal/resources/grafana/resource_folder.go"},
			want:  []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := labelsForPaths(components, tt.paths)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("labelsForPaths() = %v, want %v", got, tt.want)
			}
		})
	}
}
