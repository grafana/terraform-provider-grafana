package grafana

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateMuteTimingName(t *testing.T) {
	tests := []struct {
		name        string
		input       any
		wantWarning bool
		wantError   bool
	}{
		{name: "leading slash warns", input: "/dev/null", wantWarning: true},
		{name: "single slash warns", input: "/", wantWarning: true},
		{name: "internal slash is allowed without warning", input: "team/prod"},
		{name: "normal name is allowed without warning", input: "My Mute Timing"},
		{name: "empty string is allowed without warning", input: ""},
		{name: "non-string errors", input: 123, wantError: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			warnings, errs := validateMuteTimingName(tc.input, "name")
			if tc.wantError {
				require.NotEmpty(t, errs)
				assert.Empty(t, warnings)
				return
			}
			require.Empty(t, errs)
			if tc.wantWarning {
				require.Len(t, warnings, 1)
				assert.Contains(t, warnings[0], "leading slash")
				assert.Contains(t, warnings[0], "grafana_apps_notifications_timeinterval_v1beta1")
			} else {
				assert.Empty(t, warnings)
			}
		})
	}
}
