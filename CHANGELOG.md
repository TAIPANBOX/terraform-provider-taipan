# Changelog

## 0.3.0 (2026-12-25)

The first release since v0.2.0 (2026-09-13). It breaks `taipan_wardryx_policy`
in the ways listed below; the other resources keep their schemas.

### Breaking: `taipan_wardryx_policy`

Read this before the first plan after upgrading.

- **A written `0` now takes effect.** `deny_above_usd = 0` and
  `require_human_above_usd = 0` were accepted and never sent, so Wardryx applied
  no threshold. They are sent now: `0` denies, or holds, every priced call. The
  first plan shows them as a change from unset to `0`. Remove the line if you
  meant "no threshold".
- **The plan shows rules it never saw.** The resource gained `org`, `allow_tool`,
  `allow_models`, `require_identity_source`, `deny_if_chain_unproven`,
  `max_chain_depth`, `require_root_principal`, `hold_if_signal` and `grant_tool`.
  Because a write replaces the whole policy, earlier versions removed any of
  these that had been set outside Terraform, without a word. A policy that holds
  one now shows it as a change to empty: add it to the configuration before you
  apply, or the apply removes it (this time visibly). A rule an earlier apply
  already removed does not come back on its own.
- **`org` is kept when unset**, and shown in state. A change of `org` made
  outside Terraform is then kept too, without a diff: set it, including
  `org = ""`, to have Terraform hold it.
- **The two thresholds are no longer computed.** Unset is null, not `0`.
  Configuration that reads them as outputs gets null for an unset one.
- **Creating over an existing policy is refused** unless the two are identical,
  field for field. That includes a field only your configuration has: naming an
  `org` on a policy that governs every org narrows it. Use `terraform import`,
  then plan.
- **An update is refused when the policy was written or deleted since Terraform
  read it** (writes are seen by `updated_at`, one-second granularity). Make a
  new plan. Without a refresh,
  state written by 0.2.x refuses to write over any of the new fields.
- **A field this provider does not know** is a warning at plan and an error at
  apply, instead of being removed by the write.

**Wardryx versions.** The full set of attributes needs Wardryx 2.6.0 or later, a
threshold of `0` needs 1.1.1, and 2.10.1 or later is recommended: it makes
policy writes take turns and answers `503` to one that waits too long.

### Also in this release

- **Policy writes are sent one at a time** by one provider process.
- **Importing a passport warns** about top-level keys the resource does not
  model (such as `created_at`): an update rewrites the file without them.

### Fixed

- **`taipan_agent_passport.attestation_method` names all six methods.** The
  description, and the Registry page generated from it, listed five while
  agent-passport's closed enum has six; `dpop-key` was missing (#53). The value
  is still not validated by the provider.
- **`components.json` declares the four environment fallbacks.** `provider.go`
  reads `TOKENFUSE_CLOUD_URL`, `TOKENFUSE_CLOUD_KEY`, `WARDRYX_URL` and
  `WARDRYX_KEY` behind the provider block, while the manifest claimed it read no
  environment; the manifest test now reads every environment read (#55).

### Security

- **Go toolchain 1.27.5** (`go.mod`), by way of 1.27.2 (#50), 1.27.3 for GO-2026-6809 in
  `crypto/x509` (#60), 1.27.4 for GO-2026-6859 (#65) and the dependency refresh of 2026-12-09 (#74).
- **`google.golang.org/grpc` v1.83.2** (indirect): govulncheck reported
  GO-2026-6348 and GO-2026-6061/6443 as reachable on v1.82.1, and reports none
  after the move (#44).
- **agent-stack-go v2.1.1**, through v1.0.1 (an RSA modulus bounded in
  delegation's key parsing, a path this provider does not reach), v1.0.2,
  v1.1.0, v1.3.0, the v2 module (#58) and the Go rebuilds v2.0.1 to v2.0.3
  (#44, #45, #47, #56, #58, #59, #62, #66), v2.1.0 (#77) and v2.1.1 (#79).
  Nothing on the provider's wire moved.
- **The estate secret scan** runs on every pull request and push to `main` (#51).
- **A superseded pull request run is cancelled** in CI (#75).

### Documentation and gates

- README pins `~> 0.2`, lists the six attestation methods and says which
  resources take an import id (#54), and lists `taipan_unit_budget` with the
  other TokenFuse Cloud resource (#49).
- Publishing is the tag path, recorded as proven on v0.2.0 (#42).
- No gate pipes into a reader that leaves early (invariant 12, #63).
- GitHub Actions and Dependabot bumps (#43, #46, #48, #52, #61, #64, #76).
- Every CRUD and import method is unit-tested against an httptest backend (#71),
  and CI holds a coverage floor (#69, #72).
