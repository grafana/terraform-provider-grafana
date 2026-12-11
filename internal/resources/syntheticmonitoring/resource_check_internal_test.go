package syntheticmonitoring

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	sm "github.com/grafana/synthetic-monitoring-agent/pkg/pb/synthetic_monitoring"
	smapi "github.com/grafana/synthetic-monitoring-api-go-client"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

// TestUnitCheck_secretManagerEnabled checks that makeCheck still copies the
// deprecated secret_manager_enabled into the API request. The API ignores it,
// but the provider keeps sending it until a later release removes the
// attribute.
func TestUnitCheck_secretManagerEnabled(t *testing.T) {
	for _, tc := range []struct {
		name     string
		raw      map[string]any
		expected bool
	}{
		{
			name: "enabled",
			raw: map[string]any{
				"secret_manager_enabled": true,
				"bearer_token":           "${secrets.my-api-token}",
			},
			expected: true,
		},
		{
			name:     "default is false",
			raw:      map[string]any{},
			expected: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := map[string]any{
				"job":    "test",
				"target": "https://example.com",
				"settings": []any{
					map[string]any{
						"http": []any{tc.raw},
					},
				},
			}

			d := schema.TestResourceDataRaw(t, resourceCheck().Schema.Schema, raw)

			check, err := makeCheck(d)
			if err != nil {
				t.Fatalf("makeCheck returned unexpected error: %v", err)
			}
			if check.Settings.Http == nil {
				t.Fatal("expected http settings to be set")
			}
			if got := check.Settings.Http.SecretManagerEnabled; got != tc.expected { //nolint:staticcheck // Verify the legacy request field is still forwarded.
				t.Errorf("SecretManagerEnabled = %t, want %t", got, tc.expected)
			}
		})
	}
}

func secretManagerCheckRaw(httpExtra map[string]any) map[string]any {
	h := map[string]any{
		"bearer_token": "${secrets.my-api-token}",
		"ip_version":   "V4",
		"method":       "GET",
	}
	maps.Copy(h, httpExtra)
	return map[string]any{
		"job":      "test",
		"target":   "https://example.com",
		"probes":   []any{1},
		"settings": []any{map[string]any{"http": []any{h}}},
	}
}

func secretManagerCheckState(t *testing.T, r *schema.Resource, enabled bool) *terraform.InstanceState {
	t.Helper()

	w := &schema.MapFieldWriter{Schema: r.Schema}
	fields := secretManagerCheckRaw(map[string]any{"secret_manager_enabled": enabled})
	fields["enabled"] = true
	fields["alert_sensitivity"] = "none"
	fields["basic_metrics_only"] = true
	fields["frequency"] = 60000
	fields["timeout"] = 3000
	for k, v := range fields {
		if err := w.WriteField([]string{k}, v); err != nil {
			t.Fatalf("WriteField(%s): %v", k, err)
		}
	}

	attrs := w.Map()
	attrs["id"] = "1234"
	attrs["channels.#"] = "0"
	return &terraform.InstanceState{ID: "1234", Attributes: attrs}
}

func newSecretManagerCheckServer(t *testing.T, apiEnabled bool) *smapi.Client {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/api/v1/check/1234" {
			http.NotFound(w, req)
			return
		}
		_ = json.NewEncoder(w).Encode(sm.Check{
			Id:               1234,
			Job:              "test",
			Target:           "https://example.com",
			Frequency:        60000,
			Timeout:          3000,
			Enabled:          true,
			BasicMetricsOnly: true,
			AlertSensitivity: "none",
			Probes:           []int64{1},
			Settings: sm.CheckSettings{Http: &sm.HttpSettings{
				IpVersion:            sm.IpVersion_V4,
				Method:               sm.HttpMethod_GET,
				BearerToken:          "${secrets.my-api-token}",
				SecretManagerEnabled: apiEnabled, //nolint:staticcheck // Simulate an API response containing the legacy field.
			}},
		})
	}))
	t.Cleanup(srv.Close)

	return smapi.NewClient(srv.URL, "token", srv.Client())
}

// TestUnitCheck_secretManagerEnabledRefresh covers a refresh where the API
// reports a different secret_manager_enabled than state. Read must keep the
// state value, so the next plan against the same configuration is empty. An
// imported check has no prior state, so Read stores false.
func TestUnitCheck_secretManagerEnabledRefresh(t *testing.T) {
	for _, tc := range []struct {
		name       string
		imported   bool
		state      bool
		apiEnabled bool
	}{
		{name: "state false, API true", state: false, apiEnabled: true},
		{name: "state true, API false", state: true, apiEnabled: false},
		{name: "imported, API true", imported: true, apiEnabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := resourceCheck().Schema
			st := &terraform.InstanceState{ID: "1234"}
			if !tc.imported {
				st = secretManagerCheckState(t, r, tc.state)
			}

			d := r.Data(st)
			if diags := resourceCheckRead(context.Background(), d, newSecretManagerCheckServer(t, tc.apiEnabled)); diags.HasError() {
				t.Fatalf("Read returned unexpected error: %v", diags)
			}
			if got := secretManagerEnabledFromState(d); got != tc.state {
				t.Fatalf("Read wrote secret_manager_enabled = %t, want %t", got, tc.state)
			}
			// Read leaves channels unset on import, so the plan always shows it
			// as computed.
			if tc.imported {
				return
			}

			cfg := terraform.NewResourceConfigRaw(secretManagerCheckRaw(map[string]any{"secret_manager_enabled": tc.state}))
			diff, err := r.Diff(context.Background(), d.State(), cfg, nil)
			if err != nil {
				t.Fatalf("Diff returned unexpected error: %v", err)
			}
			assertNoPlannedChange(t, diff)
		})
	}
}

func assertNoPlannedChange(t *testing.T, diff *terraform.InstanceDiff) {
	t.Helper()
	if diff == nil {
		return
	}
	for k, attr := range diff.Attributes {
		if attr.Old != attr.New || attr.NewComputed {
			t.Errorf("expected no planned change, got %s: %q -> %q (computed=%t)",
				k, attr.Old, attr.New, attr.NewComputed)
		}
	}
}

// TestUnitCheck_tcpQueryResponseOrder checks that TCP query_response steps keep
// their configured order on the way to the API and back. The steps are a
// dialog, so running them out of order breaks the check.
func TestUnitCheck_tcpQueryResponseOrder(t *testing.T) {
	// This order differs from the order a hashed set would produce.
	want := []string{"EHLO a", "MAIL FROM:<x>", "RCPT TO:<y>", "QUIT"}
	steps := []any{}
	for _, s := range want {
		steps = append(steps, map[string]any{"send": s, "expect": "2"})
	}
	r := resourceCheck().Schema
	d := schema.TestResourceDataRaw(t, r.Schema, map[string]any{
		"job":      "test",
		"target":   "example.com:25",
		"probes":   []any{1},
		"settings": []any{map[string]any{"tcp": []any{map[string]any{"query_response": steps}}}},
	})

	check, err := makeCheck(d)
	if err != nil {
		t.Fatalf("makeCheck returned unexpected error: %v", err)
	}
	var sent []string
	for _, qr := range check.Settings.Tcp.QueryResponse {
		sent = append(sent, string(qr.Send))
	}
	if !slices.Equal(sent, want) {
		t.Fatalf("makeCheck sent steps %q, want %q", sent, want)
	}

	check.Id = 1234
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(check.Check)
	}))
	t.Cleanup(srv.Close)

	d = r.Data(&terraform.InstanceState{ID: "1234"})
	if diags := resourceCheckRead(context.Background(), d, smapi.NewClient(srv.URL, "token", srv.Client())); diags.HasError() {
		t.Fatalf("Read returned unexpected error: %v", diags)
	}
	settings, _ := firstSetElem(d.Get("settings"))
	tcp, _ := firstSetElem(settings["tcp"])
	var read []string
	for _, qr := range tcp["query_response"].([]any) {
		read = append(read, qr.(map[string]any)["send"].(string))
	}
	if !slices.Equal(read, want) {
		t.Fatalf("Read stored steps %q, want %q", read, want)
	}
}

// TestUnitCheck_compressionNoneNoDrift checks that compression = "none" does
// not produce a diff after a refresh. The API stores "none" as the default,
// and Read omits it from state, so config and state must compare equal.
func TestUnitCheck_compressionNoneNoDrift(t *testing.T) {
	for _, compression := range []string{"none", ""} {
		t.Run("config_"+compression, func(t *testing.T) {
			httpCfg := map[string]any{"method": "GET"}
			if compression != "" {
				httpCfg["compression"] = compression
			}
			cfg := map[string]any{
				"job":      "test",
				"target":   "https://example.com",
				"probes":   []any{1},
				"settings": []any{map[string]any{"http": []any{httpCfg}}},
			}
			r := resourceCheck().Schema
			d := schema.TestResourceDataRaw(t, r.Schema, cfg)
			check, err := makeCheck(d)
			if err != nil {
				t.Fatalf("makeCheck returned unexpected error: %v", err)
			}
			if check.Settings.Http.Compression != sm.CompressionAlgorithm_none {
				t.Fatalf("makeCheck sent compression %v, want none", check.Settings.Http.Compression)
			}

			check.Id = 1234
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(check.Check)
			}))
			t.Cleanup(srv.Close)

			d = r.Data(&terraform.InstanceState{ID: "1234"})
			if diags := resourceCheckRead(context.Background(), d, smapi.NewClient(srv.URL, "token", srv.Client())); diags.HasError() {
				t.Fatalf("Read returned unexpected error: %v", diags)
			}

			diff, err := r.Diff(context.Background(), d.State(), terraform.NewResourceConfigRaw(cfg), nil)
			if err != nil {
				t.Fatalf("Diff returned unexpected error: %v", err)
			}
			if diff == nil {
				return
			}
			for k, v := range diff.Attributes {
				if strings.Contains(k, "compression") {
					t.Errorf("unexpected diff for %s: %q -> %q", k, v.Old, v.New)
				}
			}
		})
	}
}
