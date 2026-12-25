package provider

import (
	"context"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// What PUT /v1/policies/{id} must not lose. Wardryx replaces the whole policy
// on every write, so a value the provider drops is a rule that is gone.

// refusedByWardryxPUT lists the pinned fields this provider leaves out, each
// because wardryx answers 400 to a PUT that carries it.
var refusedByWardryxPUT = map[string]string{
	"deny_if_signal":  "not a rule: refused at load and at PUT",
	"when_no_grant":   "set in the policy file only",
	"require_preview": "set in the policy file only",
}

// pinnedFields reads testdata/wardryx-policy-fields.txt: struct name to
// field name to Go type.
func pinnedFields(t *testing.T) map[string]map[string]string {
	t.Helper()
	raw, err := os.ReadFile("testdata/wardryx-policy-fields.txt")
	if err != nil {
		t.Fatalf("the pinned sample: %v", err)
	}
	out := map[string]map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 3 {
			t.Fatalf("the pinned sample has a line it cannot read: %q", line)
		}
		if out[f[0]] == nil {
			out[f[0]] = map[string]string{}
		}
		out[f[0]][f[1]] = f[2]
	}
	if len(out["policy"]) == 0 || len(out["signal"]) == 0 || len(out["dto"]) == 0 {
		t.Fatalf("the pinned sample lists no field for one of policy, signal, dto")
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// policyStateWith is a state whose every attribute is null but the given ones,
// built through the schema so it works for any field.
func policyStateWith(t *testing.T, r resource.Resource, set map[string]any) resource.ReadResponse {
	t.Helper()
	s := resourceSchema(t, r)
	st := nullState(s)
	for name, v := range set {
		if d := st.SetAttribute(context.Background(), path.Root(name), v); d.HasError() {
			t.Fatalf("set %s: %v", name, d)
		}
	}
	return resource.ReadResponse{State: st}
}

func TestAnExplicitZeroThresholdReachesWardryx(t *testing.T) {
	fb := newFakeBackend(t, func(r *http.Request) (int, string) {
		if r.Method == http.MethodGet {
			return http.StatusNotFound, `{"error":"policy not found"}`
		}
		return http.StatusOK, `{"id":"p","target":"agent://x/*","require_human_above_usd":0,"deny_above_usd":0}`
	})
	r := &wardryxPolicyResource{client: newTestWardryxClient(fb.URL)}
	planned := policyStateWith(t, r, map[string]any{
		"id": "p", "target": "agent://x/*", "require_human_above_usd": 0.0, "deny_above_usd": 0.0,
	}).State
	resp := resource.CreateResponse{State: nullState(resourceSchema(t, r))}
	r.Create(context.Background(), resource.CreateRequest{Plan: planOfState(planned)}, &resp)

	put := ""
	for _, q := range fb.requests {
		if q.Method == http.MethodPut {
			put = q.Body
		}
	}
	for _, want := range []string{`"require_human_above_usd":0`, `"deny_above_usd":0`} {
		if !strings.Contains(put, want) {
			t.Errorf("PUT body lacks %s, so wardryx applies no threshold at all: %s", want, put)
		}
	}
}

func TestAnAbsentThresholdIsNotReadAsZero(t *testing.T) {
	fb := newFakeBackend(t, func(*http.Request) (int, string) {
		return http.StatusOK, `{"id":"p","target":"agent://x/*"}`
	})
	r := &wardryxPolicyResource{client: newTestWardryxClient(fb.URL)}
	// The state an earlier release wrote: a threshold nobody set, held as 0.
	st := policyStateWith(t, r, map[string]any{"id": "p", "require_human_above_usd": 0.0, "deny_above_usd": 0.0}).State
	resp := resource.ReadResponse{State: st}
	r.Read(context.Background(), resource.ReadRequest{State: st}, &resp)
	for _, name := range []string{"require_human_above_usd", "deny_above_usd"} {
		var v types.Float64
		resp.State.GetAttribute(context.Background(), path.Root(name), &v)
		if !v.IsNull() {
			t.Errorf("%s = %v for a policy with no threshold; zero means %q there", name, v, "deny or hold every priced call")
		}
	}
}

func TestWardryxPolicySchemaMatchesThePinnedFields(t *testing.T) {
	pin := pinnedFields(t)
	s := resourceSchema(t, &wardryxPolicyResource{})

	var want []string
	for name := range pin["policy"] {
		if _, refused := refusedByWardryxPUT[name]; !refused {
			want = append(want, name)
		}
	}
	for name := range refusedByWardryxPUT {
		if _, ok := pin["policy"][name]; !ok {
			t.Errorf("refused field %s is not in the pinned sample: remove it from the list", name)
		}
	}
	for name := range pin["dto"] {
		want = append(want, name)
	}
	slices.Sort(want)
	if got := sortedKeys(s.Attributes); !slices.Equal(got, want) {
		t.Errorf("schema attributes\n  got  %v\n  want %v", got, want)
	}

	tfType := map[string]string{
		"string": "String", "[]string": "List", "*float64": "Float64", "int": "Int64",
		"bool": "Bool", "*SignalRule": "Object",
	}
	for name, goType := range pin["policy"] {
		a, ok := s.Attributes[name]
		if !ok {
			continue
		}
		wantType, known := tfType[goType]
		if !known {
			t.Errorf("%s has Go type %s, which this test does not know how to hold", name, goType)
			continue
		}
		if got := a.GetType().String(); !strings.Contains(got, wantType) {
			t.Errorf("%s: schema type %s, wardryx %s", name, got, goType)
		}
		// A pointer in wardryx means null and zero are different rules, so the
		// attribute must be able to stay null: no Computed default.
		if strings.HasPrefix(goType, "*") && a.IsComputed() {
			t.Errorf("%s is a pointer in wardryx and must be Optional only", name)
		}
	}

	hold, ok := s.Attributes["hold_if_signal"]
	if !ok {
		return
	}
	got := hold.GetType().String()
	for name := range pin["signal"] {
		if !strings.Contains(got, `"`+name+`":`) {
			t.Errorf("hold_if_signal lacks %s: %s", name, got)
		}
	}
	if n := strings.Count(got, `":`); n != len(pin["signal"]) {
		t.Errorf("hold_if_signal has %d attributes, wardryx has %d: %s", n, len(pin["signal"]), got)
	}
}

// unknownReply is a stored policy holding a field this provider does not know,
// at the top and inside hold_if_signal.
const unknownReply = `{"id":"p","target":"agent://x/*","deny_brand_new":["x"],` +
	`"hold_if_signal":{"name":"n","values":["v"],"min_probability":0.5,"new_knob":1}}`

func TestAFieldTheProviderDoesNotKnowIsReportedOnRead(t *testing.T) {
	fb := newFakeBackend(t, func(*http.Request) (int, string) { return http.StatusOK, unknownReply })
	r := &wardryxPolicyResource{client: newTestWardryxClient(fb.URL)}
	st := policyStateWith(t, r, map[string]any{"id": "p"}).State
	resp := resource.ReadResponse{State: st}
	r.Read(context.Background(), resource.ReadRequest{State: st}, &resp)

	said := ""
	for _, d := range resp.Diagnostics {
		said += d.Summary() + " " + d.Detail()
	}
	for _, name := range []string{"deny_brand_new", "hold_if_signal.new_knob"} {
		if !strings.Contains(said, name) {
			t.Errorf("plan says nothing about %s: %q", name, said)
		}
	}
}

func TestAWriteThatWouldEraseAnUnknownFieldIsRefused(t *testing.T) {
	for _, op := range []string{"Create", "Update"} {
		t.Run(op, func(t *testing.T) {
			fb := newFakeBackend(t, func(*http.Request) (int, string) { return http.StatusOK, unknownReply })
			r := &wardryxPolicyResource{client: newTestWardryxClient(fb.URL)}
			st := policyStateWith(t, r, map[string]any{"id": "p", "target": "agent://x/*"}).State
			said := ""
			if op == "Create" {
				resp := resource.CreateResponse{State: nullState(resourceSchema(t, r))}
				r.Create(context.Background(), resource.CreateRequest{Plan: planOfState(st)}, &resp)
				for _, d := range resp.Diagnostics.Errors() {
					said += d.Detail()
				}
			} else {
				resp := resource.UpdateResponse{State: st}
				r.Update(context.Background(), resource.UpdateRequest{Plan: planOfState(st), State: st}, &resp)
				for _, d := range resp.Diagnostics.Errors() {
					said += d.Detail()
				}
			}
			if !strings.Contains(said, "deny_brand_new") {
				t.Errorf("%s did not refuse naming the field it would erase: %q", op, said)
			}
			for _, q := range fb.requests {
				if q.Method == http.MethodPut {
					t.Errorf("%s wrote over the policy: %s", op, q.Body)
				}
			}
		})
	}
}

func TestCreateDoesNotEraseAPolicyThatAlreadyExists(t *testing.T) {
	fb := newFakeBackend(t, func(*http.Request) (int, string) {
		return http.StatusOK, `{"id":"p","target":"agent://x/*","allow_tool":["read"],"org":"acme"}`
	})
	r := &wardryxPolicyResource{client: newTestWardryxClient(fb.URL)}
	st := policyStateWith(t, r, map[string]any{"id": "p", "target": "agent://x/*"}).State
	resp := resource.CreateResponse{State: nullState(resourceSchema(t, r))}
	r.Create(context.Background(), resource.CreateRequest{Plan: planOfState(st)}, &resp)
	said := ""
	for _, d := range resp.Diagnostics.Errors() {
		said += d.Detail()
	}
	for _, want := range []string{"allow_tool", "org", "terraform import"} {
		if !strings.Contains(said, want) {
			t.Errorf("Create over an existing policy did not say %q: %q", want, said)
		}
	}
	for _, q := range fb.requests {
		if q.Method == http.MethodPut {
			t.Errorf("Create wrote over the policy: %s", q.Body)
		}
	}
}

// Create over a stored policy that would end up weaker is refused even when
// the configuration names the same field.
func TestCreateDoesNotChangeAStoredRuleUnseen(t *testing.T) {
	fb := newFakeBackend(t, func(*http.Request) (int, string) {
		return http.StatusOK, `{"id":"p","target":"agent://x/*","deny_above_usd":0}`
	})
	r := &wardryxPolicyResource{client: newTestWardryxClient(fb.URL)}
	st := policyStateWith(t, r, map[string]any{"id": "p", "target": "agent://x/*", "deny_above_usd": 100.0}).State
	resp := resource.CreateResponse{State: nullState(resourceSchema(t, r))}
	r.Create(context.Background(), resource.CreateRequest{Plan: planOfState(st)}, &resp)
	if !resp.Diagnostics.HasError() || len(fb.requests) != 1 {
		t.Errorf("Create turned deny_above_usd 0 into 100: %v, %+v", resp.Diagnostics, fb.requests)
	}
}

// An org left out of the configuration keeps the stored one: sending none
// would, for a cross-org key, widen the policy to every org.
func TestAnOrgLeftOutOfTheConfigurationKeepsTheStoredOne(t *testing.T) {
	s := resourceSchema(t, &wardryxPolicyResource{})
	org, ok := s.Attributes["org"].(schema.StringAttribute)
	if !ok {
		t.Fatal("org is not a string attribute")
	}
	st := policyStateWith(t, &wardryxPolicyResource{}, map[string]any{"id": "p"}).State
	resp := planmodifier.StringResponse{PlanValue: types.StringUnknown()}
	for _, m := range org.PlanModifiers {
		m.PlanModifyString(context.Background(), planmodifier.StringRequest{
			State: st, Plan: planOfState(st),
			StateValue: types.StringValue("acme"), PlanValue: resp.PlanValue, ConfigValue: types.StringNull(),
		}, &resp)
	}
	if resp.PlanValue.ValueString() != "acme" {
		t.Errorf("planned org = %v, want the stored acme", resp.PlanValue)
	}
}

// A field Wardryx takes from its policy file only is not something a provider
// upgrade will ever manage, and the advice says so.
func TestAFileOnlyFieldIsNotBlamedOnTheProviderVersion(t *testing.T) {
	for stored, want := range map[string]string{
		`{"id":"p","target":"agent://x/*","when_no_grant":"hold"}`: "policy file",
		`{"id":"p","target":"agent://x/*","deny_brand_new":["x"]}`: "Upgrade the provider",
	} {
		fb := newFakeBackend(t, func(*http.Request) (int, string) { return http.StatusOK, stored })
		r := &wardryxPolicyResource{client: newTestWardryxClient(fb.URL)}
		st := policyStateWith(t, r, map[string]any{"id": "p"}).State
		resp := resource.ReadResponse{State: st}
		r.Read(context.Background(), resource.ReadRequest{State: st}, &resp)
		said := ""
		for _, d := range resp.Diagnostics.Warnings() {
			said += d.Detail()
		}
		if !strings.Contains(said, want) {
			t.Errorf("%s: said %q, want %q", stored, said, want)
		}
	}
}

// The refusal of a create says how an org got onto the stored policy.
func TestTheCreateRefusalNamesTheStampedOrg(t *testing.T) {
	fb := newFakeBackend(t, func(*http.Request) (int, string) {
		return http.StatusOK, `{"id":"p","target":"agent://x/*","org":"acme"}`
	})
	r := &wardryxPolicyResource{client: newTestWardryxClient(fb.URL)}
	st := policyStateWith(t, r, map[string]any{"id": "p", "target": "agent://x/*"}).State
	resp := resource.CreateResponse{State: nullState(resourceSchema(t, r))}
	r.Create(context.Background(), resource.CreateRequest{Plan: planOfState(st)}, &resp)
	said := ""
	for _, d := range resp.Diagnostics.Errors() {
		said += d.Detail()
	}
	if !strings.Contains(said, `set org = "acme"`) {
		t.Errorf("the refusal gives no way out but import: %q", said)
	}
}
