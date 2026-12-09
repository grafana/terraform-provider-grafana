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
	"sync/atomic"
	"testing"

	sdk "github.com/grafana/grafana-app-sdk/resource"
	goapi "github.com/grafana/grafana-openapi-client-go/client"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common"
	appclient "github.com/grafana/terraform-provider-grafana/v5/internal/resources/appplatform/client"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/require"
	jsonpatch "gopkg.in/evanphx/json-patch.v4"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ktypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
)

func TestUnitFolderOwnerPatch(t *testing.T) {
	team := metav1.OwnerReference{Kind: "Team", APIVersion: teamOwnerAPIVersion, Name: "blue", UID: "blue"}
	controller := true
	malformed := team
	malformed.UID = "wrong"
	old := team
	old.Name, old.UID, old.Controller = "red", "red", &controller
	replacement := team
	replacement.Controller = &controller
	other := metav1.OwnerReference{Kind: "Controller", APIVersion: "other.example/v1", Name: "external"}
	const path = "/metadata/ownerReferences"
	for _, tc := range []struct {
		name string
		refs []metav1.OwnerReference
		op   folderOwnerOperation
		want *sdk.PatchOperation
	}{
		{"first reference", nil, ownerCreate, &sdk.PatchOperation{Operation: sdk.PatchOpAdd, Path: path, Value: []metav1.OwnerReference{team}}},
		{"append alongside other group", []metav1.OwnerReference{other}, ownerCreate, &sdk.PatchOperation{Operation: sdk.PatchOpAdd, Path: path + "/-", Value: team}},
		{"reassign in place", []metav1.OwnerReference{other, old}, ownerUpdate, &sdk.PatchOperation{Operation: sdk.PatchOpReplace, Path: path + "/1", Value: replacement}},
		{"detach only managed ref", []metav1.OwnerReference{team, other}, ownerDelete, &sdk.PatchOperation{Operation: sdk.PatchOpRemove, Path: path + "/0"}},
		{"repair UID with unchanged name", []metav1.OwnerReference{malformed}, ownerUpdate, &sdk.PatchOperation{Operation: sdk.PatchOpReplace, Path: path + "/0", Value: team}},
		{"already attached", []metav1.OwnerReference{team}, ownerUpdate, nil},
		{"already detached", []metav1.OwnerReference{other}, ownerDelete, nil},
		{"owner changed since refresh", []metav1.OwnerReference{old}, ownerDelete, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			patch, err := folderOwnerPatch(&metav1.ObjectMeta{ResourceVersion: "42", OwnerReferences: tc.refs}, "blue", tc.op)
			require.NoError(t, err)
			if tc.want == nil {
				require.Empty(t, patch.Operations)
				return
			}
			require.Equal(t, []sdk.PatchOperation{{Operation: sdk.PatchOpTest, Path: "/metadata/resourceVersion", Value: "42"}, *tc.want}, patch.Operations)
		})
	}
	_, err := folderOwnerPatch(&metav1.ObjectMeta{OwnerReferences: []metav1.OwnerReference{team, other, old}}, "blue", ownerUpdate)
	require.ErrorContains(t, err, "multiple IAM Team")
	other.Kind = "Team"
	for _, refs := range [][]metav1.OwnerReference{{other}, {other, team}} {
		patch, err := folderOwnerPatch(&metav1.ObjectMeta{OwnerReferences: refs}, "blue", ownerCreate)
		require.ErrorContains(t, err, "conflicting reference")
		require.Empty(t, patch.Operations)
	}
}

func TestUnitFolderOwnerValidatesBeforePatch(t *testing.T) {
	for _, tc := range []struct {
		name, teamUID             string
		forbidden                 bool
		op                        folderOwnerOperation
		wantSearches, wantPatches int32
	}{
		{"match on second page", "blue", false, ownerUpdate, 2, 1},
		{"same UID in other org", "other-org", false, ownerUpdate, 2, 0},
		{"numeric team ID is not a UID", "23", false, ownerUpdate, 2, 0},
		{"permission denied", "blue", true, ownerUpdate, 1, 0},
		{"detach does not require team access", "previous", true, ownerDelete, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var searches, patches atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("GET /bootdata", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"settings":{"namespace":"default"}}`)
			})
			mux.HandleFunc("GET /api/teams/search", func(w http.ResponseWriter, r *http.Request) {
				searches.Add(1)
				w.Header().Set("Content-Type", "application/json")
				if tc.forbidden || r.Header.Get("X-Grafana-Org-Id") != "2" {
					w.WriteHeader(http.StatusForbidden)
					fmt.Fprint(w, `{}`)
					return
				}
				switch r.URL.Query().Get("page") {
				case "1":
					fmt.Fprint(w, `{"totalCount":2,"teams":[{"id":22,"orgId":1,"uid":"other-org"}]}`)
				case "2":
					fmt.Fprint(w, `{"totalCount":2,"teams":[{"id":23,"orgId":2,"uid":"blue"}]}`)
				default:
					w.WriteHeader(http.StatusBadRequest)
				}
			})
			mux.HandleFunc("/apis/folder.grafana.app/v1beta1/namespaces/org-2/folders/f", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				owner := "previous"
				if r.Method == http.MethodPatch {
					patches.Add(1)
					if tc.op == ownerDelete {
						fmt.Fprint(w, `{"apiVersion":"folder.grafana.app/v1beta1","kind":"Folder","metadata":{}}`)
						return
					}
					owner = tc.teamUID
				}
				fmt.Fprintf(w, `{"apiVersion":"folder.grafana.app/v1beta1","kind":"Folder","metadata":{"resourceVersion":"1","ownerReferences":[{"apiVersion":"iam.grafana.app/v0alpha1","kind":"Team","name":%q,"uid":%q}]}}`, owner, owner)
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()
			u, err := url.Parse(srv.URL)
			require.NoError(t, err)
			c := &common.Client{GrafanaAPIURLParsed: u, GrafanaHTTPClient: srv.Client(), GrafanaOrgID: 1, CanOverrideOrg: true}
			c.GrafanaAppPlatformAPI = appclient.New(rest.Config{Host: srv.URL, APIPath: "/apis"}, c)
			r := folderOwnerResource{basePluginFrameworkResource{client: testGrafanaClient(t, srv.URL), commonClient: c, config: &goapi.TransportConfig{OrgID: 1}}}
			data := folderOwnerModel{FolderUID: types.StringValue("f"), OrgID: types.StringValue("2"), TeamUID: types.StringValue(tc.teamUID)}
			var diags diag.Diagnostics
			cli, target := r.folderClient(t.Context(), data, &diags)
			require.False(t, diags.HasError())
			r.reconcile(t.Context(), cli, target, tc.teamUID, tc.op, &diags)
			require.Equal(t, tc.wantPatches == 0, diags.HasError(), "%v", diags)
			require.Equal(t, tc.wantSearches, searches.Load())
			require.Equal(t, tc.wantPatches, patches.Load())
		})
	}
}

func TestUnitFolderOwnerOrgPlan(t *testing.T) {
	ctx := t.Context()
	var s resource.SchemaResponse
	new(folderOwnerResource).Schema(ctx, resource.SchemaRequest{}, &s)
	state := tfsdk.State{Schema: s.Schema}
	oldOrg := types.StringValue("2")
	require.False(t, state.Set(ctx, folderOwnerModel{OrgID: oldOrg, Namespace: types.StringValue("org-2")}).HasError())
	for _, tc := range []struct {
		name                   string
		org                    types.String
		basic, replace, denied bool
	}{
		{"omitted org", types.StringNull(), true, false, false},
		{"unknown org with basic auth", types.StringUnknown(), true, true, false},
		{"unknown org with token", types.StringUnknown(), false, false, false},
		{"move with basic auth", types.StringValue("3"), true, true, false},
		{"cannot move with token", types.StringValue("3"), false, false, true},
		{"token alias", types.StringValue("0"), false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := folderOwnerResource{basePluginFrameworkResource{config: &goapi.TransportConfig{}, commonClient: &common.Client{CanOverrideOrg: tc.basic}}}
			if tc.basic {
				r.config.OrgID = 1
			}
			req := planmodifier.StringRequest{State: state, Plan: tfsdk.Plan{Schema: s.Schema}, ConfigValue: tc.org, StateValue: oldOrg, PlanValue: tc.org}
			if tc.org.IsNull() {
				req.PlanValue = types.StringUnknown()
			}
			resp := planmodifier.StringResponse{PlanValue: req.PlanValue}
			for _, m := range s.Schema.Attributes["org_id"].(schema.StringAttribute).PlanModifiers {
				m.PlanModifyString(ctx, req, &resp)
				req.PlanValue = resp.PlanValue
			}
			require.False(t, resp.Diagnostics.HasError())
			require.Equal(t, tc.org.IsUnknown(), resp.PlanValue.IsUnknown())
			require.False(t, req.Plan.Set(ctx, folderOwnerModel{OrgID: resp.PlanValue}).HasError())
			var change resource.ModifyPlanResponse
			r.ModifyPlan(ctx, resource.ModifyPlanRequest{State: state, Plan: req.Plan}, &change)
			require.Equal(t, tc.denied, change.Diagnostics.HasError())
			require.Equal(t, tc.replace, len(change.RequiresReplace) != 0)
		})
	}
}

func TestUnitFolderOwnerOrgScope(t *testing.T) {
	for _, tc := range []struct {
		name, bootNamespace   string
		basicAuth             bool
		org                   types.String
		wantNamespace, wantID string
	}{
		{"basic auth defaults to legacy org, not provider org 2", "org-2", true, types.StringUnknown(), "default", "1:f"},
		{"org from resource or import", "org-2", true, types.StringValue("2"), "org-2", "2:f"},
		{"org-scoped token", "org-2", false, types.StringNull(), "org-2", "0:f"},
		{"cannot import from another org with a token", "org-2", false, types.StringValue("1"), "", ""},
		{"stack-scoped token", "stacks-42", false, types.StringNull(), "stacks-42", "0:f"},
		{"cannot override stack namespace", "stacks-42", false, types.StringValue("2"), "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == "/api/user" && !tc.basicAuth && tc.bootNamespace == "org-2" && req.Header.Get("X-Grafana-Org-Id") == "" {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"orgId":2}`)
					return
				}
				if req.URL.Path != "/bootdata" {
					http.NotFound(w, req)
					return
				}
				fmt.Fprintf(w, `{"settings":{"namespace":%q}}`, tc.bootNamespace)
			}))
			defer srv.Close()
			u, err := url.Parse(srv.URL)
			require.NoError(t, err)
			c := &common.Client{GrafanaAPIURLParsed: u, GrafanaHTTPClient: srv.Client(), CanOverrideOrg: tc.basicAuth} // exercise provider org 0 as well as a non-default provider org
			c.GrafanaAppPlatformAPI = appclient.New(rest.Config{Host: srv.URL, APIPath: "/apis"}, c)
			config := &goapi.TransportConfig{APIKey: "token"}
			if tc.basicAuth {
				config.APIKey, config.OrgID = "", 1
			}
			if tc.org.IsUnknown() {
				c.GrafanaOrgID = 2
			}
			r := folderOwnerResource{basePluginFrameworkResource{commonClient: c, config: config, client: testGrafanaClient(t, srv.URL)}}
			data := folderOwnerModel{FolderUID: types.StringValue("f"), OrgID: tc.org}
			var diags diag.Diagnostics
			_, target := r.folderClient(t.Context(), data, &diags)
			if tc.wantID == "" {
				require.True(t, diags.HasError())
				return
			}
			require.False(t, diags.HasError(), "%v", diags)
			require.Equal(t, tc.wantNamespace, target.Namespace)
			require.True(t, data.ID.IsNull(), "resolving a client must not change state")
			target.recordIn(&data)
			require.Equal(t, tc.wantID, data.ID.ValueString())
			require.Equal(t, target.Namespace, data.Namespace.ValueString())
			// Simulate credentials that resolve to a different namespace on the next run.
			data.Namespace = types.StringValue("stacks-99")
			cli, _ := r.folderClient(t.Context(), data, &diags)
			require.Nil(t, cli, "do not hand Read/Update/Delete a client for the wrong folder")
			require.Equal(t, "Folder owner namespace changed", diags.Errors()[0].Summary())
		})
	}
}

func TestUnitFolderOwnerRead(t *testing.T) {
	for _, tc := range []struct {
		name               string
		status             int
		body               string
		removed, wantError bool
	}{
		{"reassigned", 200, `{"apiVersion":"folder.grafana.app/v1beta1","kind":"Folder","metadata":{"ownerReferences":[{"apiVersion":"iam.grafana.app/v0alpha1","kind":"Team","name":"new","uid":"new"}]}}`, false, false},
		{"inconsistent", 200, `{"apiVersion":"folder.grafana.app/v1beta1","kind":"Folder","metadata":{"ownerReferences":[{"apiVersion":"iam.grafana.app/v0alpha1","kind":"Team","name":"old","uid":"wrong"}]}}`, false, false},
		{"detached", 200, `{"apiVersion":"folder.grafana.app/v1beta1","kind":"Folder","metadata":{}}`, true, false},
		{"missing folder", 404, `{"apiVersion":"v1","kind":"Status","reason":"NotFound","code":404}`, true, false},
		{"forbidden", 403, `{"apiVersion":"v1","kind":"Status","reason":"Forbidden","code":403}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /bootdata", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"settings":{"namespace":"stacks-42"}}`)
			})
			mux.HandleFunc("GET /apis/folder.grafana.app/v1beta1/namespaces/stacks-42/folders/f", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()
			u, err := url.Parse(srv.URL)
			require.NoError(t, err)
			c := &common.Client{GrafanaAPIURLParsed: u, GrafanaHTTPClient: srv.Client(), GrafanaOrgID: 1}
			c.GrafanaAppPlatformAPI = appclient.New(rest.Config{Host: srv.URL, APIPath: "/apis"}, c)
			r := folderOwnerResource{basePluginFrameworkResource{commonClient: c, config: &goapi.TransportConfig{OrgID: 0}}}
			ctx := t.Context()
			var schema resource.SchemaResponse
			r.Schema(ctx, resource.SchemaRequest{}, &schema)
			state := tfsdk.State{Schema: schema.Schema}
			data := folderOwnerModel{ID: types.StringValue("f"), FolderUID: types.StringValue("f"), TeamUID: types.StringValue("old")}
			require.False(t, state.Set(ctx, data).HasError())
			resp := resource.ReadResponse{State: state}
			r.Read(ctx, resource.ReadRequest{State: state}, &resp)
			require.Equal(t, tc.wantError, resp.Diagnostics.HasError(), "%v", resp.Diagnostics)
			require.Equal(t, tc.removed, resp.State.Raw.IsNull())
			if !tc.removed && !tc.wantError {
				require.False(t, resp.State.Get(ctx, &data).HasError())
				if tc.name == "inconsistent" {
					require.True(t, data.TeamUID.IsNull(), "a malformed reference has no single team UID")
				} else {
					require.Equal(t, "new", data.TeamUID.ValueString())
				}
			}
		})
	}
}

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
	retryAfter   bool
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
		f.patches++ // Count requests even if a replay fails its precondition.
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		p, err := jsonpatch.DecodePatch(raw)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		doc, _ := json.Marshal(f.folder)
		doc, err = p.Apply(doc)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		var next metav1.PartialObjectMetadata
		if err = json.Unmarshal(doc, &next); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if f.fault != nil {
			f.folder = f.fault(f.folder, next)
			f.fault = nil
			f.advanceVersion()
			if f.retryAfter {
				w.Header().Set("Retry-After", "0")
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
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
		name                                         string
		fault                                        func(before, after meta) meta
		noAnnotations, failRead, retryAfter, wantErr bool
		refreshed, afterDestroy                      string
	}{
		{name: "acknowledged", refreshed: "B"},
		{name: "committed with Retry-After", fault: func(_, after meta) meta { return after }, retryAfter: true, refreshed: "B"},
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
				f.retryAfter = tc.retryAfter
				f.fault = func(before, after meta) meta { f.failNextRead = tc.failRead; return tc.fault(before, after) }
			}
			f.mu.Unlock()
			resp := resource.UpdateResponse{State: f.state.State, Private: f.state.Private}
			f.r.Update(t.Context(), resource.UpdateRequest{State: f.state.State, Private: f.state.Private, Plan: plan}, &resp)
			f.mu.Lock()
			patches := f.patches
			f.mu.Unlock()
			require.Equal(t, 1, patches, "never replay an ambiguous write: %v", resp.Diagnostics)
			require.Equal(t, tc.wantErr, resp.Diagnostics.HasError(), "%v", resp.Diagnostics)
			if !tc.wantErr {
				f.state.State, f.state.Private = resp.State, resp.Private
			}
			require.Equal(t, tc.refreshed, f.refresh(t).TeamUID.ValueString())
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
	for _, tc := range []struct {
		alias   string
		refresh bool
	}{{"0", false}, {"0", true}, {"00", false}, {"00", true}} {
		t.Run(fmt.Sprintf("alias=%s/refresh=%t", tc.alias, tc.refresh), func(t *testing.T) {
			f := newOwnerLifecycle(t)
			m := f.refresh(t)
			m.OrgID = types.StringValue(tc.alias)
			require.False(t, f.state.State.Set(t.Context(), m).HasError())
			require.Equal(t, tc.alias, f.refresh(t).OrgID.ValueString())
			f.r = f.provider(t, true)
			if tc.refresh {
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
				m.OrgID = types.StringValue(tc.alias)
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
