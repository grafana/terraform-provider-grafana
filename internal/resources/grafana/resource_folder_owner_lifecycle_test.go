package grafana

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"

	goapi "github.com/grafana/grafana-openapi-client-go/client"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common"
	appclient "github.com/grafana/terraform-provider-grafana/v5/internal/resources/appplatform/client"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/require"
	jsonpatch "gopkg.in/evanphx/json-patch.v4"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ktypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
)

// Exercise the Framework lifecycle with real JSON patches, including resourceVersion
// tests. Only the namespaced folder in org 2 exists on this server.
type ownerLifecycle struct {
	mu     sync.Mutex
	folder metav1.PartialObjectMetadata
	server *httptest.Server
	r      *folderOwnerResource
	state  resource.ImportStateResponse
	// Fault hook for one PATCH, after the JSON patch and preconditions have been checked.
	fault        func(before, after metav1.PartialObjectMetadata) metav1.PartialObjectMetadata
	patches      int
	failNextRead bool
}

func newOwnerLifecycle(t *testing.T) *ownerLifecycle {
	t.Helper()
	f := &ownerLifecycle{folder: metav1.PartialObjectMetadata{TypeMeta: metav1.TypeMeta{APIVersion: "folder.grafana.app/v1beta1", Kind: "Folder"}, ObjectMeta: metav1.ObjectMeta{Name: "f", Namespace: "org-2", Annotations: map[string]string{"example.com/unrelated": "keep"}}}}
	f.assign("A")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /bootdata", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"settings":{"namespace":"org-2"}}`) })
	mux.HandleFunc("GET /api/user", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"orgId":2}`)
	})
	mux.HandleFunc("GET /api/teams/search", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"totalCount":1,"teams":[{"id":22,"orgId":2,"uid":"B"}]}`)
	})
	mux.HandleFunc("/apis/folder.grafana.app/v1beta1/namespaces/org-2/folders/f", f.serveFolder)
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	f.r = f.provider(t, false)
	var schema resource.SchemaResponse
	f.r.Schema(t.Context(), resource.SchemaRequest{}, &schema)
	f.state.State = tfsdk.State{Schema: schema.Schema}
	initTestPrivate(&f.state.Private)
	f.r.ImportState(t.Context(), resource.ImportStateRequest{ID: "f"}, &f.state)
	require.False(t, f.state.Diagnostics.HasError(), "%v", f.state.Diagnostics)
	return f
}

// Framework constructs this opaque pointer before invoking ImportState.
func initTestPrivate[T any](p **T) { *p = new(T) }

func (f *ownerLifecycle) provider(t *testing.T, basic bool) *folderOwnerResource {
	t.Helper()
	u, err := url.Parse(f.server.URL)
	require.NoError(t, err)
	c := &common.Client{GrafanaAPIURLParsed: u, GrafanaHTTPClient: f.server.Client(), GrafanaOrgID: 1, CanOverrideOrg: basic}
	c.GrafanaAppPlatformAPI = appclient.New(rest.Config{Host: f.server.URL, APIPath: "/apis"}, c)
	config := &goapi.TransportConfig{APIKey: "token"}
	if basic {
		config.APIKey, config.OrgID = "", 1
	}
	return &folderOwnerResource{basePluginFrameworkResource{config: config, commonClient: c, client: testGrafanaClient(t, f.server.URL)}}
}

func (f *ownerLifecycle) assign(uid string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.folder.OwnerReferences = nil
	if uid != "" {
		f.folder.OwnerReferences = []metav1.OwnerReference{{APIVersion: teamOwnerAPIVersion, Kind: "Team", Name: uid, UID: ktypes.UID(uid)}}
	}
	f.advanceVersion()
}
func (f *ownerLifecycle) advanceVersion() {
	n, _ := strconv.Atoi(f.folder.ResourceVersion)
	f.folder.ResourceVersion = strconv.Itoa(n + 1)
}
func (f *ownerLifecycle) serveFolder(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodGet && f.failNextRead {
		f.failNextRead = false
		http.Error(w, "read-back unavailable", http.StatusServiceUnavailable)
		return
	}
	if r.Method == http.MethodPatch {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		p, err := jsonpatch.DecodePatch(raw)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		doc, _ := json.Marshal(f.folder)
		doc, err = p.Apply(doc)
		if err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
		var next metav1.PartialObjectMetadata
		if err = json.Unmarshal(doc, &next); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		f.patches++
		if f.fault != nil {
			f.folder = f.fault(f.folder, next)
			f.fault = nil
			f.advanceVersion()
			// Close the connection without an HTTP response.
			panic(http.ErrAbortHandler)
		}
		f.folder = next
		f.advanceVersion()
	}
	_ = json.NewEncoder(w).Encode(f.folder)
}
func (f *ownerLifecycle) refresh(t *testing.T) folderOwnerModel {
	t.Helper()
	resp := resource.ReadResponse{State: f.state.State, Private: f.state.Private}
	f.r.Read(t.Context(), resource.ReadRequest{State: f.state.State, Private: f.state.Private}, &resp)
	require.False(t, resp.Diagnostics.HasError(), "%v", resp.Diagnostics)
	f.state.State, f.state.Private = resp.State, resp.Private
	var m folderOwnerModel
	require.False(t, resp.State.Get(t.Context(), &m).HasError())
	return m
}
func (f *ownerLifecycle) destroy(t *testing.T) {
	t.Helper()
	var resp resource.DeleteResponse
	f.r.Delete(t.Context(), resource.DeleteRequest{State: f.state.State, Private: f.state.Private}, &resp)
	require.False(t, resp.Diagnostics.HasError(), "%v", resp.Diagnostics)
}
func (f *ownerLifecycle) checkOwner(t *testing.T, want string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if want == "" {
		require.Empty(t, f.folder.OwnerReferences)
		return
	}
	require.Len(t, f.folder.OwnerReferences, 1)
	require.Equal(t, want, f.folder.OwnerReferences[0].Name)
	require.Equal(t, want, string(f.folder.OwnerReferences[0].UID))
}

func TestUnitFolderOwnerUpdateLifecycle(t *testing.T) {
	type meta = metav1.PartialObjectMetadata
	for _, tc := range []struct {
		name                             string
		fault                            func(before, after meta) meta
		noAnnotations, failRead, wantErr bool
		refreshed, afterDestroy          string
	}{
		{name: "acknowledged", refreshed: "B"},
		{name: "committed but response lost", fault: func(_, after meta) meta { return after }, refreshed: "B"},
		{name: "no existing annotations", fault: func(_, after meta) meta { return after }, noAnnotations: true, refreshed: "B"},
		{name: "read-back unavailable", fault: func(_, after meta) meta { return after }, failRead: true, wantErr: true, refreshed: "B", afterDestroy: "B"},
		{name: "not committed", fault: func(before, _ meta) meta { return before }, wantErr: true, refreshed: "A"},
		{name: "someone else assigned B with stale receipt", fault: func(before, after meta) meta { before.OwnerReferences = after.OwnerReferences; return before }, wantErr: true, refreshed: "B", afterDestroy: "B"},
		{name: "our write superseded", fault: func(_, after meta) meta {
			after.OwnerReferences[0].Name = "C"
			after.OwnerReferences[0].UID = "C"
			return after
		}, wantErr: true, refreshed: "C", afterDestroy: "C"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newOwnerLifecycle(t)
			m := f.refresh(t)
			m.TeamUID = types.StringValue("B")
			plan := tfsdk.Plan{Schema: f.state.State.Schema}
			require.False(t, plan.Set(t.Context(), m).HasError())
			f.mu.Lock()
			if tc.noAnnotations {
				f.folder.Annotations = nil
			} else {
				f.folder.Annotations[ownerOperationAnnotation] = "older-operation"
			}
			if tc.fault != nil {
				f.fault = func(before, after meta) meta { f.failNextRead = tc.failRead; return tc.fault(before, after) }
			}
			f.mu.Unlock()
			resp := resource.UpdateResponse{State: f.state.State, Private: f.state.Private}
			f.r.Update(t.Context(), resource.UpdateRequest{State: f.state.State, Private: f.state.Private, Plan: plan}, &resp)
			require.Equal(t, tc.wantErr, resp.Diagnostics.HasError(), "%v", resp.Diagnostics)
			if !tc.wantErr {
				f.state.State, f.state.Private = resp.State, resp.Private
			}
			require.Equal(t, tc.refreshed, f.refresh(t).TeamUID.ValueString())
			f.mu.Lock()
			patches := f.patches
			f.mu.Unlock()
			require.Equal(t, 1, patches, "never replay an ambiguous write")
			f.destroy(t)
			f.checkOwner(t, tc.afterDestroy)
			f.mu.Lock()
			defer f.mu.Unlock()
			if !tc.noAnnotations {
				require.Equal(t, "keep", f.folder.Annotations["example.com/unrelated"])
			}
			if tc.afterDestroy == "" {
				require.NotContains(t, f.folder.Annotations, ownerOperationAnnotation)
			}
		})
	}
}

func TestUnitFolderOwnerSwitchToBasicAuth(t *testing.T) {
	for _, refresh := range []bool{false, true} {
		t.Run(fmt.Sprintf("refresh=%t", refresh), func(t *testing.T) {
			f := newOwnerLifecycle(t)
			require.Equal(t, "0", f.refresh(t).OrgID.ValueString())
			f.r = f.provider(t, true)
			if refresh {
				m := f.refresh(t)
				require.Equal(t, "org-2", m.Namespace.ValueString())
				require.Equal(t, "2", m.OrgID.ValueString())
				require.Equal(t, "2:f", m.ID.ValueString())
				plan := tfsdk.Plan{Schema: f.state.State.Schema}
				require.False(t, plan.Set(t.Context(), m).HasError())
				var change resource.ModifyPlanResponse
				f.r.ModifyPlan(t.Context(), resource.ModifyPlanRequest{Plan: plan, State: f.state.State}, &change)
				require.False(t, change.Diagnostics.HasError())
				require.Empty(t, change.RequiresReplace)
				m.OrgID = types.StringValue("0")
				require.False(t, plan.Set(t.Context(), m).HasError())
				f.r.ModifyPlan(t.Context(), resource.ModifyPlanRequest{Plan: plan, State: f.state.State}, &change)
				require.True(t, change.Diagnostics.HasError(), "newly configured zero is not a basic auth org")
			}
			f.destroy(t)
			f.checkOwner(t, "")
		})
	}
}

func TestUnitFolderOwnerDestroyLifecycle(t *testing.T) {
	// The imported/configured owner is A. Refresh may observe a different owner,
	// and a saved destroy plan can run after the live owner changes again.
	for _, tc := range []struct{ name, refreshed, live, want string }{
		{"unchanged", "A", "A", ""},
		{"external before refresh", "B", "B", "B"},
		{"external after refresh", "A", "B", "B"},
		{"restored after refresh", "B", "A", ""},
		{"removed after refresh", "A", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newOwnerLifecycle(t)
			f.assign(tc.refreshed)
			require.Equal(t, tc.refreshed, f.refresh(t).TeamUID.ValueString())
			f.assign(tc.live)
			f.destroy(t)
			f.checkOwner(t, tc.want)
		})
	}
}
