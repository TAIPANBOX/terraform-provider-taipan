package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// wardryxDo calls the live Wardryx behind the provider's back and returns the
// status and the decoded object.
func wardryxDo(method, path, body string) (int, map[string]any, error) {
	req, err := http.NewRequestWithContext(context.Background(), method, os.Getenv("WARDRYX_URL")+path, strings.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	key := os.Getenv("WARDRYX_KEY")
	if path == "/v1/decide" {
		key += "-gate" // see scripts/testacc-local.sh
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, err
	}
	out := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			return resp.StatusCode, nil, err
		}
	}
	return resp.StatusCode, out, nil
}

// testAccCheckStored asserts what Wardryx itself holds for id: each name in
// want with that JSON value, and none of the names in absent.
func testAccCheckStored(id string, want map[string]string, absent ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		status, got, err := wardryxDo(http.MethodGet, "/v1/policies/"+id, "")
		if err != nil || status != http.StatusOK {
			return fmt.Errorf("GET policy %s: status %d, %v", id, status, err)
		}
		for name, w := range want {
			b, err := json.Marshal(got[name])
			if err != nil {
				return err
			}
			if string(b) != w {
				return fmt.Errorf("wardryx holds %s = %s, want %s", name, b, w)
			}
		}
		for _, name := range absent {
			if v, ok := got[name]; ok {
				return fmt.Errorf("wardryx holds %s = %v, want the field absent", name, v)
			}
		}
		return nil
	}
}

// testAccCheckDecision asks Wardryx about one priced call.
func testAccCheckDecision(agent, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		status, got, err := wardryxDo(http.MethodPost, "/v1/decide", fmt.Sprintf(`{"agent_id":%q,"run_id":"taipan-acctest","est_cost_usd":0.01}`, agent))
		if err != nil || status != http.StatusOK {
			return fmt.Errorf("decide: status %d, %v", status, err)
		}
		if got["decision"] != want {
			return fmt.Errorf("decision = %v (%v), want %s", got["decision"], got["reason"], want)
		}
		return nil
	}
}

func testAccPolicyHCL(id, target, rest string) string {
	return fmt.Sprintf("resource \"taipan_wardryx_policy\" \"test\" {\n  id     = %q\n  target = %q\n%s\n}\n", id, target, rest)
}

func TestAccWardryxPolicyResource_ZeroIsNotAbsent(t *testing.T) {
	n := time.Now().UnixNano()
	id := fmt.Sprintf("taipan-acctest-zero-%d", n)
	domain := fmt.Sprintf("taipan-acctest-zero-%d", n)
	target := "agent://" + domain + "/*"
	agent := "agent://" + domain + "/bot"
	const name = "taipan_wardryx_policy.test"

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheckWardryx(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckWardryxPolicyDestroyed(id),
		Steps: []resource.TestStep{
			{
				Config: testAccPolicyHCL(id, target, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCheckStored(id, nil, "require_human_above_usd", "deny_above_usd"),
					resource.TestCheckNoResourceAttr(name, "deny_above_usd"),
					// The key is an org admin's, so wardryx stamped its org.
					testAccCheckStored(id, map[string]string{"org": `"taipan-acctest-org"`}),
					resource.TestCheckResourceAttr(name, "org", "taipan-acctest-org"),
					testAccCheckDecision(agent, "allow"),
				),
			},
			{
				Config: testAccPolicyHCL(id, target, "  deny_above_usd = 0"),
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCheckStored(id, map[string]string{"deny_above_usd": "0"}, "require_human_above_usd"),
					resource.TestCheckResourceAttr(name, "deny_above_usd", "0"),
					testAccCheckDecision(agent, "deny"),
				),
			},
			{Config: testAccPolicyHCL(id, target, "  deny_above_usd = 0"), PlanOnly: true},
			{
				Config: testAccPolicyHCL(id, target, "  require_human_above_usd = 0"),
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCheckStored(id, map[string]string{"require_human_above_usd": "0"}, "deny_above_usd"),
					testAccCheckDecision(agent, "hold"),
				),
			},
			{ResourceName: name, ImportStateId: id, ImportState: true, ImportStateVerify: true},
			{
				Config: testAccPolicyHCL(id, target, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCheckStored(id, nil, "require_human_above_usd", "deny_above_usd"),
					testAccCheckDecision(agent, "allow"),
				),
			},
		},
	})
}

const testAccEveryField = `
  name                    = "every field"
  org                     = "taipan-acctest-org"
  deny_tool               = ["shell_exec"]
  allow_tool              = ["read", "search"]
  allow_models            = ["claude-*"]
  allow_domains           = ["api.example.com"]
  require_human_above_usd = 0.5
  deny_above_usd          = 2
  max_steps               = 7
  deny_if_unattested      = true
  require_identity_source = ["agent-token"]
  deny_if_chain_unproven  = true
  max_chain_depth         = 3
  require_root_principal  = "user://acme/*"
  grant_tool              = ["search"]
  hold_if_signal = {
    name            = "action.risk_class"
    values          = ["destructive"]
    min_probability = 0
    when_absent     = "hold"
  }`

func TestAccWardryxPolicyResource_EveryFieldRoundTripsAndImports(t *testing.T) {
	id := fmt.Sprintf("taipan-acctest-every-%d", time.Now().UnixNano())
	config := testAccPolicyHCL(id, "agent://taipan-acctest-every/*", testAccEveryField)
	const name = "taipan_wardryx_policy.test"

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheckWardryx(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckWardryxPolicyDestroyed(id),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: testAccCheckStored(id, map[string]string{
					"org":                     `"taipan-acctest-org"`,
					"allow_tool":              `["read","search"]`,
					"allow_models":            `["claude-*"]`,
					"require_identity_source": `["agent-token"]`,
					"deny_if_chain_unproven":  `true`,
					"max_chain_depth":         `3`,
					"require_root_principal":  `"user://acme/*"`,
					"grant_tool":              `["search"]`,
					"hold_if_signal":          `{"min_probability":0,"name":"action.risk_class","values":["destructive"],"when_absent":"hold"}`,
				}),
			},
			// A second apply has nothing to do.
			{Config: config, PlanOnly: true},
			{ResourceName: name, ImportStateId: id, ImportState: true, ImportStateVerify: true},
		},
	})
}

// A rule written into a policy behind Terraform's back is in the next plan,
// not silently removed by the next apply; and a policy that already exists is
// not replaced by a resource that does not mention all of it.
func TestAccWardryxPolicyResource_AnExistingRuleIsNeverErasedUnseen(t *testing.T) {
	n := time.Now().UnixNano()
	id := fmt.Sprintf("taipan-acctest-hand-%d", n)
	byHand := fmt.Sprintf("taipan-acctest-byhand-%d", n)
	config := testAccPolicyHCL(id, "agent://taipan-acctest-hand/*", "")
	body := `{"target":"agent://taipan-acctest-hand/*","allow_tool":["read"],"max_chain_depth":2}`
	put := func(id string) {
		status, got, err := wardryxDo(http.MethodPut, "/v1/policies/"+id, body)
		if err != nil || status != http.StatusOK {
			t.Fatalf("PUT by hand: status %d, %v, %v", status, got, err)
		}
	}
	t.Cleanup(func() {
		err := testAccWardryxClient().DeletePolicy(context.Background(), byHand)
		var apiErr *APIError
		if err != nil && !(errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound) {
			t.Logf("cleanup of %s: %v", byHand, err)
		}
	})

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheckWardryx(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckWardryxPolicyDestroyed(id),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { put(byHand) },
				Config:      testAccPolicyHCL(byHand, "agent://taipan-acctest-hand/*", ""),
				ExpectError: regexp.MustCompile(`already exists`),
			},
			{Config: config},
			{
				PreConfig:          func() { put(id) },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config,
				Check:  testAccCheckStored(id, nil, "allow_tool", "max_chain_depth"),
			},
		},
	})
}
