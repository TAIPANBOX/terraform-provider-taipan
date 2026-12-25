terraform {
  required_providers {
    taipan = {
      source  = "TAIPANBOX/taipan"
      version = "~> 0.3"
    }
  }
}

# cloud_url/cloud_key and wardryx_url/wardryx_key can also come from
# TOKENFUSE_CLOUD_URL/TOKENFUSE_CLOUD_KEY and WARDRYX_URL/WARDRYX_KEY, which
# keeps both keys out of version control. cloud_key must be an admin-role
# TokenFuse Cloud API key for taipan_budget to work; wardryx_key must be an
# admin-role Wardryx key (just the key segment of one WARDRYX_KEYS entry,
# not the full key:org:role triple) for taipan_wardryx_policy to work. All
# four are optional at this level -- only the pair the resources you
# actually use need are required.
provider "taipan" {
  cloud_url   = "https://cloud.tokenfuse.example"
  cloud_key   = var.tokenfuse_cloud_key
  wardryx_url = "https://wardryx.acme-bank.example"
  wardryx_key = var.wardryx_admin_key
}

variable "tokenfuse_cloud_key" {
  type      = string
  sensitive = true
}

variable "wardryx_admin_key" {
  type      = string
  sensitive = true
}

# A central spend budget for one run. The TokenFuse gateway enforces this in
# real time: an over-budget call on this run gets a hard 402, not a warning
# after the fact.
resource "taipan_budget" "support_bot_daily" {
  run_id    = "support-bot-2026-07-09"
  limit_usd = 25.00
}

# A central MONTHLY spend budget for one business unit, across every run the
# identity map attributes to it (TokenFuse's docs/20-identity-map.md section
# 4) -- a distinct governance control from taipan_budget above, not a
# variant of it: that one caps a single run, this one caps a whole team.
resource "taipan_unit_budget" "treasury" {
  unit_id   = "treasury"
  limit_usd = 2000.00
}

# An Agent Passport: identity, owner, runtime, and attestation posture for
# one agent. This resource calls no API; it renders and validates a static
# JSON document that Idryx/Qryx read from disk.
resource "taipan_agent_passport" "support_bot" {
  id                 = "agent://acme-bank.example/support/tier1-bot"
  owner              = "team-support@acme-bank.example"
  display_name       = "Tier-1 support bot"
  runtime            = "langgraph"
  attestation_method = "spiffe-svid"
  attestation_detail = "spiffe://acme-bank.example/support/tier1-bot"

  labels = {
    env         = "prod"
    cost_center = "cs-eu"
  }

  # Folders this agent is declared to access and the LLM providers/models it
  # uses. Both are declarations carried on the passport for audit and
  # inventory (agent-passport SPEC.md 4.4-4.5), not controls enforced at
  # runtime, and both match the blocks the Genaryx onboard wizard generates.
  filesystem {
    path = "/data/support/tickets"
    mode = "read"
  }

  models {
    provider = "anthropic"
    model    = "claude-sonnet-4-5"
    endpoint = "api.anthropic.com"
  }

  output_path = "${path.module}/passports/tier1-bot.json"
}

output "support_bot_passport_json" {
  value = taipan_agent_passport.support_bot.json
}

# A Wardryx policy-as-code document, layered on top of Wardryx's own
# -policy/WARDRYX_POLICY file-loaded rules (which this resource never
# touches). Unlike taipan_budget, Wardryx has a real DELETE endpoint, so
# destroying this resource actually removes the rule from Wardryx.
resource "taipan_wardryx_policy" "ops_guard" {
  id     = "ops-guard"
  target = "agent://acme-bank.example/ops/*"

  deny_tool          = ["shell_exec"]
  allow_tool         = ["search", "read_file"]
  max_steps          = 40
  deny_if_unattested = true

  # Unset means no threshold. 0 would hold or deny every priced call.
  require_human_above_usd = 5
  deny_above_usd          = 50

  hold_if_signal = {
    name            = "action.risk_class"
    values          = ["destructive"]
    min_probability = 0.8
  }
}
