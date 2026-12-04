package appplatform

import (
	"testing"

	"github.com/grafana/grafana/apps/playlist/pkg/apis/playlist/v0alpha1"
	"github.com/stretchr/testify/require"
)

func TestCanBeAdopted(t *testing.T) {
	tests := []struct {
		name        string
		annotations map[string]string
		want        bool
	}{
		{name: "no annotations", annotations: nil, want: true},
		{name: "annotations without a manager", annotations: map[string]string{"grafana.app/createdBy": "user:abc"}, want: true},
		{name: "terraform manager", annotations: map[string]string{"grafana.app/managedBy": "terraform", "grafana.app/managerId": DefaultManagerIdentity}, want: false},
		{name: "other terraform manager", annotations: map[string]string{"grafana.app/managedBy": "terraform", "grafana.app/managerId": "other-workspace"}, want: false},
		{name: "kubectl manager", annotations: map[string]string{"grafana.app/managedBy": "kubectl", "grafana.app/managerId": "gcx"}, want: false},
		{name: "git sync manager", annotations: map[string]string{"grafana.app/managedBy": "repo", "grafana.app/managerId": "my-repo"}, want: false},
		{name: "legacy git sync annotation", annotations: map[string]string{"grafana.app/repoName": "my-repo"}, want: false},
		{name: "manager kind without an identity", annotations: map[string]string{"grafana.app/managedBy": "plugin"}, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			obj := v0alpha1.PlaylistKind().Schema.ZeroValue()
			obj.SetAnnotations(tt.annotations)

			require.Equal(t, tt.want, canBeAdopted(obj))
		})
	}
}
