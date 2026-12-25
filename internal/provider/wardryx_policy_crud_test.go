package provider

import (
	"context"
	"encoding/json"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// policyServerReply is what Wardryx answers to PUT/GET: the stored policy
// with the server's own name default (target, when name was empty) and
// updated_at.
const policyServerReply = `{
  "id": "acct-policy",
  "name": "no shell for finance agents",
  "target": "agent://finance.local/*",
  "deny_tool": ["shell_exec", "file_write"],
  "allow_domains": ["api.example.com"],
  "require_human_above_usd": 5,
  "deny_above_usd": 25,
  "max_steps": 10,
  "deny_if_unattested": true,
  "updated_at": "2026-11-26T10:00:00Z"
}`

// TestWardryxPolicyApplySendsThePlanAndStoresTheServerRecord: Create and
// Update both PUT the planned document under the planned id, and state is
// rebuilt from Wardryx's response, which is the only place updated_at comes
// from.
func TestWardryxPolicyApplySendsThePlanAndStoresTheServerRecord(t *testing.T) {
	for _, op := range []string{"Create", "Update"} {
		t.Run(op, func(t *testing.T) {
			fb := newFakeBackend(t, func(r *http.Request) (int, string) {
				if r.Method == http.MethodGet && op == "Create" {
					return http.StatusNotFound, `{"error":"policy not found"}`
				}
				return http.StatusOK, policyServerReply
			})
			r := &wardryxPolicyResource{client: newTestWardryxClient(fb.URL)}
			s := resourceSchema(t, r)
			planned := fullPolicyModel(t)
			planned.UpdatedAt = types.StringUnknown()
			plan := planOf(t, s, &planned)

			var st = nullState(s)
			ctx := context.Background()
			if op == "Create" {
				resp := resource.CreateResponse{State: st}
				r.Create(ctx, resource.CreateRequest{Plan: plan}, &resp)
				if resp.Diagnostics.HasError() {
					t.Fatalf("Create: %v", resp.Diagnostics)
				}
				st = resp.State
			} else {
				prior := fullPolicyModel(t)
				prior.UpdatedAt = types.StringValue("2026-11-26T10:00:00Z")
				resp := resource.UpdateResponse{State: stateOf(t, s, &prior)}
				r.Update(ctx, resource.UpdateRequest{Plan: plan, State: resp.State}, &resp)
				if resp.Diagnostics.HasError() {
					t.Fatalf("Update: %v", resp.Diagnostics)
				}
				st = resp.State
			}

			// The stored policy is read before it is replaced.
			if len(fb.requests) != 2 || fb.requests[0].Method != http.MethodGet {
				t.Fatalf("backend saw %+v, want a GET and a PUT", fb.requests)
			}
			req := fb.requests[1]
			if req.Method != http.MethodPut || req.Path != "/v1/policies/acct-policy" {
				t.Errorf("request = %s %s, want PUT /v1/policies/acct-policy", req.Method, req.Path)
			}
			if req.Auth != "Bearer testorg:admin:key" {
				t.Errorf("Authorization = %q", req.Auth)
			}
			var sent WardryxPolicyDocument
			if err := json.Unmarshal([]byte(req.Body), &sent); err != nil {
				t.Fatalf("request body: %v", err)
			}
			if sent.Target != "agent://finance.local/*" || sent.MaxSteps != 10 || !sent.DenyIfUnattested ||
				len(sent.DenyTool) != 2 || sent.DenyAboveUSD == nil || *sent.DenyAboveUSD != 25 {
				t.Errorf("sent document = %+v, want the planned policy", sent)
			}

			var got wardryxPolicyResourceModel
			decodeState(t, st, &got)
			if got.UpdatedAt.ValueString() != "2026-11-26T10:00:00Z" {
				t.Errorf("updated_at = %q, want the server's timestamp", got.UpdatedAt.ValueString())
			}
			if got.ID.ValueString() != "acct-policy" || got.Target.ValueString() != "agent://finance.local/*" {
				t.Errorf("state = %+v", got)
			}
		})
	}
}

// TestWardryxPolicyApplyTakesTheServerNameDefault: left empty in the plan,
// name comes back as whatever Wardryx stored; state carries the server's
// value, not the planned empty string.
func TestWardryxPolicyApplyTakesTheServerNameDefault(t *testing.T) {
	fb := newFakeBackend(t, func(r *http.Request) (int, string) {
		if r.Method == http.MethodGet {
			return http.StatusNotFound, `{"error":"policy not found"}`
		}
		return http.StatusOK, `{"id":"p1","name":"agent://x/*","target":"agent://x/*","updated_at":"t1"}`
	})
	r := &wardryxPolicyResource{client: newTestWardryxClient(fb.URL)}
	s := resourceSchema(t, r)
	planned := wardryxPolicyResourceModel{
		ID: types.StringValue("p1"), Name: types.StringValue(""), Target: types.StringValue("agent://x/*"),
		DenyTool: emptyStringList, AllowDomains: emptyStringList,
		RequireHumanAboveUSD: types.Float64Null(), DenyAboveUSD: types.Float64Null(),
		MaxSteps: types.Int64Value(0), DenyIfUnattested: types.BoolValue(false), UpdatedAt: types.StringUnknown(),
		Org: types.StringUnknown(), AllowTool: emptyStringList, AllowModels: emptyStringList,
		RequireIdentitySource: emptyStringList, DenyIfChainUnproven: types.BoolValue(false),
		MaxChainDepth: types.Int64Value(0), RequireRootPrincipal: types.StringValue(""), GrantTool: emptyStringList,
	}
	resp := resource.CreateResponse{State: nullState(s)}
	r.Create(context.Background(), resource.CreateRequest{Plan: planOf(t, s, &planned)}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Create: %v", resp.Diagnostics)
	}
	var got wardryxPolicyResourceModel
	decodeState(t, resp.State, &got)
	if got.Name.ValueString() != "agent://x/*" {
		t.Errorf("name = %q, want the server's default agent://x/*", got.Name.ValueString())
	}
	if got.DenyTool.IsNull() || len(got.DenyTool.Elements()) != 0 {
		t.Errorf("deny_tool = %v, want an empty list (never null)", got.DenyTool)
	}
	if put := fb.requests[1].Body; put != `{"target":"agent://x/*"}` {
		t.Errorf("a policy with only a target sent more than it: %s", put)
	}
}

// TestWardryxPolicyApplyFailureLeavesNoState: a refused PUT is an error
// diagnostic with the server's message, and no state is written.
func TestWardryxPolicyApplyFailureLeavesNoState(t *testing.T) {
	fb := newFakeBackend(t, func(r *http.Request) (int, string) {
		if r.Method == http.MethodGet {
			return http.StatusNotFound, `{"error":"policy not found"}`
		}
		return http.StatusForbidden, `{"error":"admin role required"}`
	})
	r := &wardryxPolicyResource{client: newTestWardryxClient(fb.URL)}
	s := resourceSchema(t, r)
	planned := fullPolicyModel(t)
	planned.UpdatedAt = types.StringUnknown()

	resp := resource.CreateResponse{State: nullState(s)}
	r.Create(context.Background(), resource.CreateRequest{Plan: planOf(t, s, &planned)}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("Create against a 403 reported no error")
	}
	if got := resp.Diagnostics[0].Summary(); got != "Error setting taipan_wardryx_policy" {
		t.Errorf("summary = %q", got)
	}
	if !strings.Contains(resp.Diagnostics[0].Detail(), "admin role required") {
		t.Errorf("detail = %q, want the server's message", resp.Diagnostics[0].Detail())
	}
	if !resp.State.Raw.IsNull() {
		t.Error("state was written after a failed PUT")
	}
}

// TestWardryxPolicyReadFollowsTheServer: present (state takes the server's
// record, including a change made out of band), 404 (removed from state so
// Terraform plans a recreate), any other failure (an error, state kept).
func TestWardryxPolicyReadFollowsTheServer(t *testing.T) {
	prior := fullPolicyModel(t)
	prior.MaxSteps = types.Int64Value(3)
	prior.UpdatedAt = types.StringValue("old")

	cases := []struct {
		name     string
		status   int
		body     string
		wantErr  bool
		wantGone bool
	}{
		{"present", http.StatusOK, policyServerReply, false, false},
		{"deleted out of band", http.StatusNotFound, `{"error":"not found"}`, false, true},
		{"server error", http.StatusInternalServerError, `{"error":"db down"}`, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fb := newFakeBackend(t, func(r *http.Request) (int, string) { return tc.status, tc.body })
			r := &wardryxPolicyResource{client: newTestWardryxClient(fb.URL)}
			s := resourceSchema(t, r)
			st := stateOf(t, s, &prior)

			resp := resource.ReadResponse{State: st}
			r.Read(context.Background(), resource.ReadRequest{State: st}, &resp)

			if fb.requests[0].Method != http.MethodGet || fb.requests[0].Path != "/v1/policies/acct-policy" {
				t.Errorf("request = %s %s", fb.requests[0].Method, fb.requests[0].Path)
			}
			if got := resp.Diagnostics.HasError(); got != tc.wantErr {
				t.Fatalf("error = %v, want %v (%v)", got, tc.wantErr, resp.Diagnostics)
			}
			if got := resp.State.Raw.IsNull(); got != tc.wantGone {
				t.Fatalf("removed from state = %v, want %v", got, tc.wantGone)
			}
			if tc.wantErr {
				if got := resp.Diagnostics[0].Summary(); got != "Error reading taipan_wardryx_policy" {
					t.Errorf("summary = %q", got)
				}
				return
			}
			if tc.wantGone {
				return
			}
			var got wardryxPolicyResourceModel
			decodeState(t, resp.State, &got)
			if got.MaxSteps.ValueInt64() != 10 || got.UpdatedAt.ValueString() != "2026-11-26T10:00:00Z" {
				t.Errorf("state = max_steps %d, updated_at %q; want the server's 10 and timestamp",
					got.MaxSteps.ValueInt64(), got.UpdatedAt.ValueString())
			}
		})
	}
}

// TestWardryxPolicyDeleteCallsTheRealDelete: unlike the budgets, Wardryx has
// a DELETE route and Delete must call it. A 404 means the end state already
// holds and is not an error; any other failure is.
func TestWardryxPolicyDeleteCallsTheRealDelete(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		wantErr bool
	}{
		{"deleted", http.StatusNoContent, false},
		{"already gone", http.StatusNotFound, false},
		{"refused", http.StatusForbidden, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fb := newFakeBackend(t, func(r *http.Request) (int, string) { return tc.status, `{"error":"x"}` })
			r := &wardryxPolicyResource{client: newTestWardryxClient(fb.URL)}
			s := resourceSchema(t, r)
			prior := fullPolicyModel(t)
			prior.UpdatedAt = types.StringValue("t")
			st := stateOf(t, s, &prior)

			resp := resource.DeleteResponse{State: st}
			r.Delete(context.Background(), resource.DeleteRequest{State: st}, &resp)

			if len(fb.requests) != 1 || fb.requests[0].Method != http.MethodDelete || fb.requests[0].Path != "/v1/policies/acct-policy" {
				t.Fatalf("requests = %+v, want one DELETE /v1/policies/acct-policy", fb.requests)
			}
			if got := resp.Diagnostics.HasError(); got != tc.wantErr {
				t.Fatalf("error = %v, want %v (%v)", got, tc.wantErr, resp.Diagnostics)
			}
			if tc.wantErr && resp.Diagnostics[0].Summary() != "Error deleting taipan_wardryx_policy" {
				t.Errorf("summary = %q", resp.Diagnostics[0].Summary())
			}
		})
	}
}

// TestWardryxPolicyImportSetsTheID: the import id is the policy id Read
// then fetches.
func TestWardryxPolicyImportSetsTheID(t *testing.T) {
	r := &wardryxPolicyResource{}
	s := resourceSchema(t, r)
	resp := resource.ImportStateResponse{State: nullState(s)}
	r.ImportState(context.Background(), resource.ImportStateRequest{ID: "ops-guard"}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("ImportState: %v", resp.Diagnostics)
	}
	var got types.String
	resp.State.GetAttribute(context.Background(), path.Root("id"), &got)
	if got.ValueString() != "ops-guard" {
		t.Errorf("id = %q, want ops-guard", got.ValueString())
	}
}

// TestWardryxPolicyRejectsUndecodablePlanAndState: a plan or state of the
// wrong shape stops at the decode with an error and never reaches Wardryx.
func TestWardryxPolicyRejectsUndecodablePlanAndState(t *testing.T) {
	fb := newFakeBackend(t, refuseEveryCall(t))
	r := &wardryxPolicyResource{client: newTestWardryxClient(fb.URL)}
	own := resourceSchema(t, r)
	otherSchema := resourceSchema(t, &budgetResource{})
	other := &budgetResourceModel{RunID: types.StringValue("x"), LimitUSD: types.Float64Value(1)}
	wrongPlan := planOf(t, otherSchema, other)
	wrongState := stateOf(t, otherSchema, other)
	ctx := context.Background()

	c := resource.CreateResponse{State: nullState(own)}
	r.Create(ctx, resource.CreateRequest{Plan: wrongPlan}, &c)
	rd := resource.ReadResponse{State: wrongState}
	r.Read(ctx, resource.ReadRequest{State: wrongState}, &rd)
	d := resource.DeleteResponse{State: wrongState}
	r.Delete(ctx, resource.DeleteRequest{State: wrongState}, &d)
	u := resource.UpdateResponse{State: wrongState}
	r.Update(ctx, resource.UpdateRequest{Plan: wrongPlan, State: wrongState}, &u)

	for name, failed := range map[string]bool{
		"Create": c.Diagnostics.HasError(), "Read": rd.Diagnostics.HasError(), "Delete": d.Diagnostics.HasError(),
		"Update": u.Diagnostics.HasError(),
	} {
		if !failed {
			t.Errorf("%s decoded a value of the wrong shape without error", name)
		}
	}
	if len(fb.requests) != 0 {
		t.Errorf("Wardryx was called %d times on undecodable input", len(fb.requests))
	}
}

// TestWardryxPolicyApplyStopsWhenTheStoredPolicyCannotBeRead: a write whose
// guard read failed does not go ahead blind.
func TestWardryxPolicyApplyStopsWhenTheStoredPolicyCannotBeRead(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"server error", http.StatusInternalServerError, `{"error":"db down"}`},
		{"not json", http.StatusOK, `<html>`},
		{"not an object", http.StatusOK, `{"hold_if_signal":3}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fb := newFakeBackend(t, func(*http.Request) (int, string) { return tc.status, tc.body })
			r := &wardryxPolicyResource{client: newTestWardryxClient(fb.URL)}
			s := resourceSchema(t, r)
			planned := fullPolicyModel(t)
			planned.UpdatedAt = types.StringUnknown()
			prior := planned
			prior.UpdatedAt = types.StringValue("t")
			st := stateOf(t, s, &prior)
			resp := resource.UpdateResponse{State: st}
			r.Update(context.Background(), resource.UpdateRequest{Plan: planOf(t, s, &planned), State: st}, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatal("no error")
			}
			if len(fb.requests) != 1 || fb.requests[0].Method != http.MethodGet {
				t.Errorf("backend saw %+v, want the GET alone", fb.requests)
			}
		})
	}
}

// storedIdentical is fullPolicyModel as Wardryx would store it: every field,
// with the same value.
const storedIdentical = `{"id":"acct-policy","name":"no shell for finance agents","target":"agent://finance.local/*",` +
	`"org":"acme","deny_tool":["shell_exec","file_write"],"allow_tool":["read"],"allow_models":["claude-*"],` +
	`"allow_domains":["api.example.com"],"require_human_above_usd":5,"deny_above_usd":25,"max_steps":10,` +
	`"deny_if_unattested":true,"require_identity_source":["agent-token"],"deny_if_chain_unproven":true,` +
	`"max_chain_depth":3,"require_root_principal":"user://acme/*",` +
	`"hold_if_signal":{"name":"action.risk_class","values":["destructive"],"min_probability":0,"when_absent":"hold"},` +
	`"grant_tool":["search"],"updated_at":"t"}`

// TestCreateAdoptsOnlyAnIdenticalPolicy: create over an existing policy goes
// ahead when the write would change nothing, and in no other case. A field the
// configuration adds is a change too: a stored policy with no org governs every
// org, and naming one narrows it.
func TestCreateAdoptsOnlyAnIdenticalPolicy(t *testing.T) {
	without := func(field string) string {
		var m map[string]any
		if err := json.Unmarshal([]byte(storedIdentical), &m); err != nil {
			t.Fatal(err)
		}
		delete(m, field)
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	cases := []struct {
		name, stored, refusedFor string
	}{
		{"identical", storedIdentical, ""},
		{"configuration adds an org", without("org"), "org"},
		{"configuration adds a grant", without("grant_tool"), "grant_tool"},
		{"configuration adds a threshold of zero", without("deny_above_usd"), "deny_above_usd"},
		{"configuration adds a rule", without("hold_if_signal"), "hold_if_signal"},
		{"configuration leaves a stored field out", strings.Replace(storedIdentical, `"id":`, `"deny_if_brand_new":true,"id":`, 1), "deny_if_brand_new"},
		{"configuration changes a value", strings.Replace(storedIdentical, `"max_steps":10`, `"max_steps":9`, 1), "max_steps"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fb := newFakeBackend(t, func(*http.Request) (int, string) { return http.StatusOK, tc.stored })
			r := &wardryxPolicyResource{client: newTestWardryxClient(fb.URL)}
			s := resourceSchema(t, r)
			planned := fullPolicyModel(t)
			planned.UpdatedAt = types.StringUnknown()
			resp := resource.CreateResponse{State: nullState(s)}
			r.Create(context.Background(), resource.CreateRequest{Plan: planOf(t, s, &planned)}, &resp)

			put := false
			for _, q := range fb.requests {
				put = put || q.Method == http.MethodPut
			}
			if tc.refusedFor == "" {
				if resp.Diagnostics.HasError() || !put {
					t.Fatalf("an identical policy was not adopted: %v, put %v", resp.Diagnostics, put)
				}
				return
			}
			said := ""
			for _, d := range resp.Diagnostics.Errors() {
				said += d.Detail()
			}
			if put || !strings.Contains(said, tc.refusedFor) {
				t.Errorf("put = %v, refusal = %q, want a refusal naming %s", put, said, tc.refusedFor)
			}
		})
	}
}

// updateFrom runs Update from prior state against a stored policy, and returns
// whether a PUT was sent and what the errors said.
func updateFrom(t *testing.T, stored string, prior resource.ReadResponse) (bool, string) {
	t.Helper()
	fb := newFakeBackend(t, func(r *http.Request) (int, string) {
		if r.Method == http.MethodGet {
			return http.StatusOK, stored
		}
		return http.StatusOK, `{"id":"p","target":"agent://x/*","updated_at":"t2"}`
	})
	r := &wardryxPolicyResource{client: newTestWardryxClient(fb.URL)}
	resp := resource.UpdateResponse{State: prior.State}
	r.Update(context.Background(), resource.UpdateRequest{Plan: planOfState(prior.State), State: prior.State}, &resp)
	put := false
	for _, q := range fb.requests {
		put = put || q.Method == http.MethodPut
	}
	said := ""
	for _, d := range resp.Diagnostics.Errors() {
		said += d.Detail()
	}
	return put, said
}

func TestUpdateRefusesAPolicyWrittenSinceThePlan(t *testing.T) {
	prior := policyStateWith(t, &wardryxPolicyResource{}, map[string]any{
		"id": "p", "target": "agent://x/*", "updated_at": "t1", "allow_tool": []string{},
	})
	put, said := updateFrom(t, `{"id":"p","target":"agent://x/*","allow_tool":["read"],"updated_at":"t2"}`, prior)
	if put || !strings.Contains(said, "new plan") {
		t.Errorf("put = %v, said %q: a rule written after the plan was replaced unseen", put, said)
	}
	put, said = updateFrom(t, `{"id":"p","target":"agent://x/*","updated_at":"t1"}`, prior)
	if !put || said != "" {
		t.Errorf("an unchanged policy was not written: put = %v, %q", put, said)
	}
}

// State written by 0.2.x holds none of the newer attributes. Without a
// refresh, the write may go ahead only if Wardryx holds none of them either.
func TestUpdateFromStateOfAnEarlierVersion(t *testing.T) {
	for _, updatedAt := range []any{"t1", nil} {
		set := map[string]any{"id": "p", "target": "agent://x/*", "require_human_above_usd": 0.0}
		if updatedAt != nil {
			set["updated_at"] = updatedAt
		}
		prior := policyStateWith(t, &wardryxPolicyResource{}, set)

		put, said := updateFrom(t, `{"id":"p","target":"agent://x/*","updated_at":"t1"}`, prior)
		if !put || said != "" {
			t.Errorf("updated_at %v: state of an earlier version did not apply: put = %v, %q", updatedAt, put, said)
		}
		put, said = updateFrom(t, `{"id":"p","target":"agent://x/*","org":"acme","allow_tool":["read"],"updated_at":"t1"}`, prior)
		if put || !strings.Contains(said, "allow_tool") || !strings.Contains(said, "org") {
			t.Errorf("updated_at %v: put = %v, said %q: fields the old state never held were removed", updatedAt, put, said)
		}
	}
}

// Every field Wardryx returns lands in state. A field not read shows a clean
// plan, and the next write removes it.
func TestReadCarriesEveryFieldIntoState(t *testing.T) {
	fb := newFakeBackend(t, func(*http.Request) (int, string) {
		return http.StatusOK, strings.Replace(storedIdentical, `"min_probability":0,`, `"min_probability":0.5,`, 1)
	})
	r := &wardryxPolicyResource{client: newTestWardryxClient(fb.URL)}
	st := policyStateWith(t, r, map[string]any{"id": "acct-policy"}).State
	resp := resource.ReadResponse{State: st}
	r.Read(context.Background(), resource.ReadRequest{State: st}, &resp)
	var got wardryxPolicyResourceModel
	decodeState(t, resp.State, &got)

	want := fullPolicyModel(t)
	want.UpdatedAt = types.StringValue("t")
	want.HoldIfSignal.MinProbability = types.Float64Value(0.5)
	g, w := reflect.ValueOf(got), reflect.ValueOf(want)
	for i := 0; i < w.NumField(); i++ {
		if name := w.Type().Field(i).Name; name == "HoldIfSignal" {
			continue
		} else if !g.Field(i).Interface().(attr.Value).Equal(w.Field(i).Interface().(attr.Value)) {
			t.Errorf("%s = %v, want %v", name, g.Field(i), w.Field(i))
		}
	}
	h := got.HoldIfSignal
	if h == nil || !h.Name.Equal(want.HoldIfSignal.Name) || !h.Values.Equal(want.HoldIfSignal.Values) ||
		!h.MinProbability.Equal(want.HoldIfSignal.MinProbability) || !h.WhenAbsent.Equal(want.HoldIfSignal.WhenAbsent) {
		t.Errorf("hold_if_signal = %+v, want %+v", h, want.HoldIfSignal)
	}
}

// One apply writes many resources at once, and Wardryx before 2.10.1 does not
// make policy writes take turns itself.
func TestPolicyWritesTakeTurns(t *testing.T) {
	var inFlight, most atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := inFlight.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		time.Sleep(20 * time.Millisecond)
		inFlight.Add(-1)
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = w.Write([]byte(`{"id":"p","target":"agent://x/*"}`))
	}))
	defer server.Close()
	client := newTestWardryxClient(server.URL)

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			if i%2 == 0 {
				_, err = client.PutPolicy(context.Background(), "p", WardryxPolicyDocument{Target: "agent://x/*"})
			} else {
				err = client.DeletePolicy(context.Background(), "p")
			}
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if got := most.Load(); got != 1 {
		t.Errorf("%d policy writes were in flight at once, want 1", got)
	}
}

// A policy deleted between the plan and the apply is not quietly written back.
// Deleted before the refresh, the plan says create, and create goes ahead.
func TestUpdateRefusesAPolicyDeletedSinceThePlan(t *testing.T) {
	fb := newFakeBackend(t, func(r *http.Request) (int, string) {
		if r.Method == http.MethodGet {
			return http.StatusNotFound, `{"error":"not found"}`
		}
		return http.StatusOK, `{"id":"p","target":"agent://x/*","updated_at":"t2"}`
	})
	r := &wardryxPolicyResource{client: newTestWardryxClient(fb.URL)}
	st := policyStateWith(t, r, map[string]any{"id": "p", "target": "agent://x/*", "updated_at": "t1"}).State

	up := resource.UpdateResponse{State: st}
	r.Update(context.Background(), resource.UpdateRequest{Plan: planOfState(st), State: st}, &up)
	said := ""
	for _, d := range up.Diagnostics.Errors() {
		said += d.Detail()
	}
	for _, q := range fb.requests {
		if q.Method == http.MethodPut {
			t.Errorf("an update wrote back a policy deleted since the plan")
		}
	}
	if !strings.Contains(said, "policy was deleted since the plan; run a new plan") {
		t.Errorf("said %q", said)
	}

	cr := resource.CreateResponse{State: nullState(resourceSchema(t, r))}
	r.Create(context.Background(), resource.CreateRequest{Plan: planOfState(st)}, &cr)
	if cr.Diagnostics.HasError() {
		t.Errorf("create of an absent policy was refused: %v", cr.Diagnostics)
	}
}
