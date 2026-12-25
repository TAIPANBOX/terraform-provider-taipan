# CLAUDE.md, working instructions for terraform-provider-taipan

These instructions apply to any model working in this repo. Read this file
before writing code. It holds process and invariants only: **no status.**
Status goes stale, and a stale instruction file is worse than none. For where
things stand, read the git tags, `VALIDATION.md`, and the README.

## Read before you change anything

1. `README.md`, and the generated docs under `docs/`. The docs are the
   contract a Registry user reads before they ever see the code.
2. `scripts/testacc-local.sh`. It is how the acceptance tests get real
   backends, and acceptance tests are the only thing here that proves anything.
3. `SPEC.md` in the sibling repo `TAIPANBOX/agent-passport`, for the passport
   shape this provider writes.

## What this is

The governance-as-code Terraform provider for the agent-governance stack. It
manages TokenFuse budgets, Wardryx policies and Agent Passports as declarative
resources, applied against live backends through the normal plan and apply
loop. It is published on the Terraform Registry.

## Blast radius, and why this repo is stricter than the others

Two things make a mistake here more expensive than in a sibling repo.

**A published Registry version is permanent.** It cannot be edited or replaced,
only superseded. A broken schema that reaches the Registry is public forever
and someone's `terraform init` will pin to it.

**The provider runs inside other people's `terraform apply`.** A wrong diff
does not print a warning, it changes their infrastructure.

## The working loop

1. Branch off `main`, one logical increment per branch.
2. Run every gate below. All must pass locally before the push.
3. Regenerate docs if you touched a schema, and commit the regenerated files in
   the same commit. A schema change with stale docs is a lie on the Registry.
4. Commit with Conventional Commits. End the message with the standard
   co-author trailer naming the model that actually did the work.
5. Push the branch, open a PR with `gh`.
6. Wait for all CI checks to go green, including acceptance tests.
7. **Merge it yourself once every check is green on the current head, and never
   tag on your own: see blast radius.** One PR at a time, the fresh base merged
   in first, never with a red or pending check. `@decided 2026-10-22`
   (paraphrased): the model that made a change opens its PR, merges it on green
   and cleans up its branch; a tag, a release and a Registry publish still wait
   for the owner's go. What a tag would carry is kept in `CHANGELOG.md` under
   "Unreleased".

## Gates

```sh
test -z "$(gofmt -l .)"
go vet ./...
staticcheck ./...
go test -race ./...
go build ./...
./scripts/deps-tight.sh
./scripts/docs-generated.sh
./scripts/scenarios-have-tests.sh  # invariant 9
./scripts/readme-numbers.sh        # invariant 10
./scripts/no-reader-leaves-a-pipe-early.sh  # invariant 12
./scripts/wardryx-policy-fields.sh <dir>       # invariant 13; <dir> holds the
                                               # release the sample names:
                                               # git -C ../wardryx archive <tag> | tar -x -C <dir>
./scripts/wardryx-policy-mutants.sh            # invariant 13
./scripts/gates-have-teeth.sh   # invariant 8; needs a clean tree
```

CI additionally runs `govulncheck ./...` and the acceptance suite
(`./scripts/testacc-local.sh`) against a live TokenFuse Cloud and Wardryx.

**A green unit-test run means very little in a Terraform provider.** Unit tests
here check schema shape and mapping; they cannot see a perpetual diff, a
missing `RequiresReplace`, or an import that does not round-trip. Only the
acceptance tests can. Do not report a resource change as verified on the
strength of `go test` alone.

## Hard invariants

Each one carries how it is held today. Use `(gate: ...)`, `(test: ...)`,
`(partly gated: ...)` or `(not enforced)`, and use the weakest one that is
true. An invariant with no check, written as though it had one, is worse than
an absent invariant.

1. **A resource that has not changed must produce an empty plan.** A perpetual
   diff is the classic provider bug, it is invisible to unit tests, and it
   teaches operators to ignore plans. Every resource needs an acceptance step
   that applies, then plans again, and asserts the plan is empty.
   *(partly gated: acceptance tests, where the step was written)*
2. **State reflects the backend, it never invents.** If the API does not return
   a field, the provider does not synthesize one to make the plan quiet. A
   quiet plan built on a guess is worse than a noisy honest one.
   *(not enforced)*
3. **No credential ever reaches state, a log line, or an error message.**
   Terraform state is frequently stored unencrypted and shared. Anything
   sensitive must be marked sensitive in the schema, and error text must not
   echo the value it failed on.
   *(partly gated: `TestEverySecretShapedResourceAttributeIsSensitive`,
   `TestEverySecretShapedProviderAttributeIsSensitive`,
   `TestDataSourcesDeclareNothingUnmarked`. They hold the schema half. The
   error-text half is unchecked, see below.)*
4. **Dependencies stay at the declared five**: `agent-stack-go` plus the four
   `hashicorp/terraform-plugin-*` modules. A provider is a supply-chain
   dependency for everyone who uses it. *(gate: `scripts/deps-tight.sh`)*
5. **`agent-stack-go` is the only source of the wire types**, pinned by tag.
   Never hand-roll a local passport or event type. *(gate:
   `scripts/deps-tight.sh` for its presence, not for its use)*
6. **Docs are generated, never hand-edited.** A hand edit survives until the
   next generation and then vanishes, usually silently and usually right after
   somebody relied on it. **The invocation is `tfplugindocs generate
   --provider-name taipan`, and the flag is not optional:** the default derives
   `terraform-provider-taipan` from the directory, and the provider is called
   `taipan` everywhere a user sees it.
   *(gate: `scripts/docs-generated.sh`)*
7. **A published version is never reused.** Not re-tagged, not force-pushed,
   not deleted from the Registry. Ship a new patch instead. *(not enforced)*

8. **A check must be able to tell "did not fail" from "did not run", and both
   gates here have been made to fail on purpose to prove they can.**
   `docs-generated.sh` already refuses in three distinct ways when it cannot
   measure: tfplugindocs not installable, the tracked tree not copyable,
   generation itself failing. Every one of those sentences was true, was
   established by hand once in the session that wrote it, and nothing re-ran
   them.

   It is also the gate here with the most ways to go quiet, and that is why it
   earns this rather than the dependency check. It installs a tool, copies a
   tree, regenerates docs and diffs them. Any link in that chain can stop
   producing output without the diff having anything to compare, and a diff of
   nothing against nothing is empty, which reads exactly like agreement.
   *(gate: `scripts/gates-have-teeth.sh`, 18 cases: eleven real faults, three
   non-faults, and four where a gate's whole subject is removed. It was 5 until
   2026-08-20, when invariants 9 and 10 brought five and eight more. One of the
   subject-removal cases is the docs one, and it is the odd one. That
   last one is answered with the disagreement rather than with "measured
   nothing", which is correct: the schema does generate pages and none is
   committed, so it is a real mismatch. The two genuinely-measured-nothing
   paths, tfplugindocs failing to install and the tree failing to copy, cannot
   be provoked by mutating the repository and stay unexercised, which is
   recorded here rather than glossed.)*

   **What it does not cover.** It cannot test itself. It proves each gate
   catches the faults named in it, not every fault of that kind. It found no
   hole in either.

9. **Every scenario in `features/` is held by a test that exists.** The
   scenarios are there so what this provider promises can be read without
   reading Go, which matters more here than anywhere else in the estate: the
   docs under `docs/` are generated from the schema and say what an attribute
   IS, and nothing said what the provider is supposed to DO in the operator's
   own terms. The drift that breaks it is a RENAMED test, not a deleted
   scenario: the rename is housekeeping, the scenario goes on reading like a
   specification, and nothing runs it. Only that direction is checked; a test
   with no scenario is ordinary here, since most tests hold invariants rather
   than documented behaviour.

   **What a scenario here may and may not claim.** Bound to a unit test, it may
   claim things about schema shape and mapping. It may NOT claim a resource
   works: only the acceptance suite can say that, and this gate cannot tell the
   two apart. That distinction stays a matter for review, and is written into
   both feature files rather than left implied.
   *(gate: `scripts/scenarios-have-tests.sh`, with 5 cases in
   `gates-have-teeth.sh`: a tag naming a renamed test, a scenario with no tag,
   the allowed unbound test, and both subjects taken away.)*

10. **A number this README states about itself is re-read, or it is not
    stated.** A figure on a README is a claim with no owner: right the day it
    is written, and nothing says when it stopped being right, because the suite
    grows in commits that never open the file. The estate has measured that
    twice, on 2026-08-04 and again on 2026-08-20, when five of eleven figures
    on it-rat.com were stale ten days after the previous sweep.

    **Coverage is stated as a FLOOR.** An exact percentage goes red on the
    commit that adds a test, which teaches people to edit the number instead of
    reading it, and then to delete the check. A floor stays true as coverage
    rises and goes red the moment it falls through, which is the direction
    worth catching. A floor far below actual is understating rather than lying,
    so it gets a loud line and not a red exit.

    **And the figure is a floor under unit-level behaviour, never evidence
    that a resource works.** `go test` runs the unit tests only; the
    acceptance suite is TF_ACC-gated and does not run. Since 2026-11-26 the
    unit tests drive every CRUD and ImportState method directly against an
    `httptest` backend (`*_crud_test.go`), so the percentage now includes the
    plan-to-state mapping inside each method; it still excludes everything
    Terraform core does around those calls (plan modifiers, planning
    defaults, the plan/apply consistency check, a perpetual diff). The README
    says so where the number is, not only here.

    **A LIST is a claim too, and a weaker one.** The README enumerates the
    acceptance tests, and the drift there is not a number moving: it is a test
    being added and the table going on reading like a complete list. So both
    directions are held, and the direction that matters is the one nobody would
    think to check, a test in the package that the table does not name.

    That check was wrong on its first run, and it is worth recording HOW,
    because the shape recurs. Scoped to the whole README rather than to the
    table, it stayed green when a row was deleted, because a paragraph further
    down still mentioned the same test by name. It was holding "named somewhere
    on the page", which nobody had claimed and nobody wanted. Nothing about
    reading it said so; taking a row out and watching nothing happen did.
    *(gate: `scripts/readme-numbers.sh`, which re-measures coverage and the
    scenario count, enumerates the acceptance table both ways, and refuses a
    disagreement, with 8 cases in `gates-have-teeth.sh`.)*

    **A number it does NOT state, on purpose: combined coverage.** The figure
    with the acceptance suite included is the honest one and it is materially
    higher, but re-measuring it needs live backends, so no gate here can. Under
    this invariant that leaves one option, and it is not to state it and hope.
    The README carries the command instead, which is worth more than the
    number: it is reproducible on the day somebody reads it, rather than true
    on the day it was written.

11. **The `attestation_method` description lists exactly the attestation
    methods of the agent-passport schema that the pinned `agent-stack-go`
    carries, in its order.** That list is a copy of agent-passport's closed
    enum, and it drifted as one: `dpop-key` joined the spec on 2026-08-26 and
    the description, and with it the Registry page, went on naming five until
    2026-10-13. The test reads the enum from
    `passport/testdata/schema/agent-passport.schema.json` inside the pinned
    module, not from a copy, so a bump of `agent-stack-go` that moves the enum
    goes red in the bump's own pull request. Neither this provider nor
    `passport.Parse` checks the value against the list; the description says
    so, and `TestRenderPassport_EveryCanonicalAttestationMethodRoundTrips`
    pins that every listed method still renders and parses.
    *(test: `TestAttestationMethodDescriptionListsExactlyTheCanonicalMethods`)*
12. **A check says what the text holds, not which of a writer and its reader finished first.** `@claude 2026-11-06`, carried from stack-k8s#226 and stack-single#167; it records no decision of the owner. Under `set -o pipefail` a pipe into `grep -q` reports the writer too: grep leaves at its first match, a writer with more to write takes SIGPIPE, the pipeline returns 141, and a line that is there reads as missing. In the negative form, `if ... | grep -q bad`, the 141 reads as clean and a refused line passes. The rate follows the load on the machine. Here the one place was `scripts/gates-have-teeth.sh`, which reads a gate's output to judge a failure, so no gate here carried it; this one is carried so the next check written here does not bring the construct in. Every such pipe in live shell code here moved, 1 in one file: to a here-string, `grep -q x <<<"$text"`, or to a pipe into `grep -c x >/dev/null`.
    *(gate: `scripts/no-reader-leaves-a-pipe-early.sh`: a control that breaks a real pipe, known lines through the reader, then every tracked shell file and workflow `run:` step masked down to live code. It refuses to report OK on no shell file, no pipe, no step or a file it lost its place in. Eighteen cases in `scripts/gates-have-teeth.sh`. Not held: `| head`, the same race, which here takes a few lines from a writer of a few lines.)*

13. **Every field wardryx's `PUT /v1/policies/{id}` accepts is a
    `taipan_wardryx_policy` attribute, and no write removes one unseen.**
    `@decided 2026-12-25`: the write replaces the whole policy, so the provider
    carries the full field set rather than merging on write, which would hide
    drift and race. A field wardryx types as a pointer is Optional only, so null
    stays unsent and zero is sent. A stored field the provider does not know is
    a warning on read and refuses the write. Create over an existing policy
    goes ahead only when the two are equal field for field, in both directions.
    Update refuses a policy that is gone or whose `updated_at` is not the state's, and state
    from before 0.3.0 refuses to meet a field it never held. The three fields
    wardryx refuses at PUT are listed, with the reason, in the schema test.
    *(gate: `scripts/wardryx-policy-fields.sh` holds the pinned sample to the
    wardryx release it names, in the acceptance job, and only warns about
    wardryx main; test:
    `TestWardryxPolicySchemaMatchesThePinnedFields` holds the schema to the
    sample; `scripts/wardryx-policy-mutants.sh`, named mutants, in CI;
    teeth cases for all three in `gates-have-teeth.sh`)* Not held: the
    write check reads and then writes with no lock on wardryx, and
    `updated_at` has one-second granularity.

## Decisions that have no gate yet

This list is debt, and it is here to stay visible rather than to be tidy.

**Held by this file alone: invariants 2, 6 and 7.** Invariant 3 is half held.

Invariant 3's schema half is now three tests. They walk the REAL schema objects
returned by each `Schema()` method rather than the source text, so they see what
the framework will actually use, including nested attributes, and cannot be
fooled by a differently formatted declaration. Anything whose name says key,
secret, token, password or credential must be `Sensitive`. Verified by breaking:
an unmarked `legacy_api_token` on the provider and an unmarked `override_secret`
on a resource are both caught, and the same attribute WITH the marker passes.

Two limits, stated rather than implied. The check is **name-driven**, because
nothing can know which attributes carry secrets; an attribute holding a secret
under a name that says nothing is beyond it and stays a matter for review. And
the **error-text half is unchecked**: nothing stops a diagnostic interpolating
the value it failed on. That one probably needs a reviewer, since a format
string can carry a secret through any number of hops.

The `notActuallySecret` allow-list exists so that exempting a name is a decision
with a written reason rather than a shortcut.

Invariant 6 is now `scripts/docs-generated.sh`, and it was not the two-line
check this paragraph imagined. Two things had to be got right.

**The invocation is not the default.** Running `tfplugindocs generate` plain
rewrites all three page titles from `taipan` to `terraform-provider-taipan`. The
first version of the check did that and reported the committed docs as stale;
they were correct and the invocation was wrong. `make docs` had the same bug and
would have corrupted the titles for anybody who ran it, so the Makefile is fixed
too, and it no longer prints "skipping" and exits zero when the tool is absent.

**It generates into a temporary copy and diffs**, rather than regenerating in
place and reading `git status`. The in-place version needed a clean tree to
prove anything, which pushes whoever is testing it toward committing and
resetting around it; that is how the first draft deleted itself. The copy is of
tracked files as they are ON DISK, not of `HEAD`, so an uncommitted schema edit
is caught: in CI the two are the same, and locally the version that stays quiet
is the wrong one to keep. That is strictly better than asking people to remember.

Invariant 1 is gated only where somebody wrote the empty-plan step. A helper
that every resource's acceptance test must call would make it uniform.

**Invariant 5's "the only source" half had no teeth until 2026-08-06, and the
gap was real, not hypothetical.** The pin sat at `v0.1.0` while
`agent-stack-go` was tagged through `v0.5.1`, and `passport_resource.go` had
hand-rolled `passportFilesystemDoc`/`passportModelDoc`, field-for-field
copies of `passport.FsScope`/`passport.Model`, which agent-stack-go had
carried since `v0.3.0`. Fixed by bumping the pin and deleting the local
copies in favor of the upstream types.

`scripts/deps-tight.sh` still only checks presence, not currency, and that
stays a deliberate gap rather than a new gate: checking currency needs to
ask what `agent-stack-go`'s latest tag IS, which this repo cannot answer
from its own tree the way presence can. Either a network call or a sibling
checkout (agent-stack-go's own `schemas-in-sync.sh` does the latter) would
make this gate fail when a new tag ships over there, with no commit made
here at all, a different failure shape from every other gate in this file.
Left as a debt note instead: re-check
`https://github.com/TAIPANBOX/agent-stack-go/tags` by hand periodically. See
`scripts/deps-tight.sh`'s own comment for the same reasoning in place.

## Standing rule

An approved architecture decision is **not finished** until it is two things: a
numbered invariant in this file, and a gate in a script or a test if it can be
checked structurally. Until then it is a document, and documents do not stop
code.

## Escalate, do not push through

Stop and tell the user, then wait, when a task hits any of these:

- **Any tag or Registry publish, always.** It is irreversible.
- Any schema change, including adding an attribute, because it lands in
  generated docs and in other people's state.
- Anything touching `RequiresReplace`, since getting it wrong destroys real
  resources on somebody else's apply.
- Adding a dependency, or bumping the `agent-stack-go` tag.

Routine work: tests, doc comments, error-message wording that reveals nothing
sensitive, refactors that leave the schema byte-identical.

## Conventions

- **No long dashes** anywhere: not in code comments, docs, commit messages, or
  PR bodies. Use a comma, a colon, parentheses, or a short hyphen.
- Nothing paid or metered gets enabled without telling the user first and
  getting agreement. The acceptance tests talk to live backends; know what they
  cost before running them against anything but a disposable local stack.
- Do not delete or revoke keys, tokens, or certificates on your own initiative.

## Coverage floor

Total test coverage measured in CI may not fall below the number in `.coverage-floor`, and that number may only rise: it was set to the first CI measurement minus one point, and is raised when coverage rises. The goal is 90% (the `# target:` line in that file); the floor is raised towards it, and the job summary prints the total, the slack above the floor and the gap to the target. *(gate: `scripts/coverage-floor.sh check` and `ratchet` in CI; teeth cases in `scripts/gates-have-teeth.sh`)*
