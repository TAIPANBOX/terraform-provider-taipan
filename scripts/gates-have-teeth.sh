#!/usr/bin/env bash
# Checks that the gates in `scripts/` still FAIL on the faults they exist to
# catch, still PASS on what they must not catch, and REFUSE to report success
# when they measured nothing at all.
#
# WHY
#
# Every gate here parses text, and a text parser does not break loudly: it
# stops matching and reports success. The mutants that proved each one existed
# as prose, in commit messages and in the `*(gate: ...)*` markers in CLAUDE.md,
# which is a record of what was true once. Nothing ran them again.
#
# A gate that has quietly stopped catching anything looks exactly like a gate
# with nothing to catch, and stays that way until the fault it guards ships.
#
# WHY THE THIRD PROPERTY IS SEPARATE FROM THE FIRST
#
# `docs-generated.sh` already refuses in three distinct ways when it cannot
# measure: tfplugindocs not installable, the tracked tree not copyable,
# generation itself failing. Every one of those sentences was true, was
# established by hand once in the session that wrote it, and nothing re-ran
# them.
#
# It is also the gate with the most ways to go quiet. It installs a tool,
# copies a tree, regenerates docs and diffs them. Any link in that chain can
# stop producing output without the diff having anything to compare, and a diff
# of nothing against nothing is empty, which reads exactly like agreement.
#
# HOW IT MUTATES WITHOUT LEAVING A MESS
#
# It edits tracked files in place, so it refuses to start unless the tree is
# clean, restores with `git checkout` after every case, restores again from a
# trap on any exit path including a kill, and asserts the tree is clean before
# reporting success.
#
#
# A GATE THAT IS ALREADY FAILING CANNOT BE JUDGED
#
# No case proves anything if the gate was already failing before the mutation.
# So every case runs the gate on the UNMUTATED tree first and reports
# UNJUDGEABLE. Found on 2026-08-09 in it-rat, where one gate was legitimately
# red and a case against it would have been indistinguishable from a working
# one.
#
# It covered only the fail-cases at first, which left the mirror of the same
# bug: on a red gate a pass-case reports OVEREAGER, "the gate failed on
# something it must not catch", and sends the reader to look at a harmless
# mutation. The verdict was being given without the predicate it depends on.
#
# A MUTATION THAT DID NOT APPLY PROVES NOTHING
#
# Every edit asserts it changed the file. A case whose edit applied nothing is
# a failure here, not a pass. That is not hypothetical: five such mutations
# were caught across idryx and tokenfuse on 2026-08-09, and three of the five
# had been verified BY HAND against the same gate minutes earlier. The hand
# version and the harness version differ only in how many layers of quoting sit
# between the text and python, which is exactly the difference nobody sees.

set -uo pipefail
cd "$(git rev-parse --show-toplevel)" || exit 1

if [ -n "$(git status --porcelain)" ]; then
	printf 'this script mutates tracked files, so it needs a clean tree.\n'
	printf 'commit or stash first; it restores with `git checkout` and cannot\n'
	printf 'tell your edits from its own.\n'
	exit 1
fi

# Untracked files too: a mutation may RENAME a tracked file, and `git checkout`
# restores the original while leaving the new name behind. And the INDEX, since
# a gate may read `git ls-files` rather than the disk, so a mutation has to move
# the file in both. Safe because this
# script refuses to start unless the tree is clean, so anything untracked
# during a run was created by the run. `-x` is deliberately absent: ignored
# build output is not ours to delete.
restore() {
	git reset -q --hard HEAD 2>/dev/null
	git clean -fdq 2>/dev/null
}
baseline_dir="$(mktemp -d)"

# One trap for both, because a second `trap ... EXIT` REPLACES the first
# rather than adding to it. Writing them separately disarmed `restore` on
# every interrupt path, which would leave a mutated tree behind on Ctrl-C.
cleanup() {
	restore
	rm -rf "$baseline_dir"
}
trap cleanup EXIT INT TERM


failures=0
cases=0

# run_case <name> <expect: fail|pass> <gate> <python edit> [required output]
#
# The needle separates "it failed" from "it failed for the reason this case is
# about". Without it, a case expecting failure is satisfied by any failure,
# including one this harness caused itself.
run_case() {
	local name="$1" expect="$2" gate="$3" edit="$4" needle="${5:-}"
	cases=$((cases + 1))

	# The baseline applies to EVERY case, not only the ones expecting a failure.
	# It was `fail`-only until 2026-08-09, which left the mirror of the bug it was
	# written for: on a gate that is already red, a `pass` case reports OVEREAGER,
	# "the gate failed on something it must not catch", and sends the reader to
	# look at a harmless mutation while the gate was failing without it. Neither
	# verdict means anything on a red gate, so neither is given.
	skip_baseline=0
	if [ "$expect" = fail_env ]; then
		# `fail` with the baseline skipped, for cases whose fault IS the command
		# rather than a mutation: red before and after is the point there.
		expect=fail
		skip_baseline=1
	fi

	if [ "$skip_baseline" = 0 ]; then
		local key base_out
		key="$baseline_dir/$(printf '%s' "$gate" | cksum | tr -d ' ')"
		if [ ! -f "$key" ]; then
			if eval "$gate" >/dev/null 2>&1; then printf 'green' >"$key"; else printf 'red' >"$key"; fi
		fi
		base_out="$(cat "$key")"
		if [ "$base_out" = red ]; then
			printf 'UNJUDGEABLE  %s\n             the gate is already failing on a clean tree, so neither a\n             failure nor a pass after the mutation would prove anything\n' "$name"
			failures=$((failures + 1))
			return
		fi
	fi

	if ! python3 -c "$edit"; then
		printf 'BROKEN  %s\n        its mutation did not apply, so this case proved nothing\n' "$name"
		failures=$((failures + 1))
		restore
		return
	fi

	local out rc
	out=$(eval "$gate" 2>&1)
	rc=$?
	restore

	# Exit code first, then wording. Checking the needle before the expectation
	# turns "it did not fail at all" into "it failed for the wrong reason",
	# which sends the reader to look at prose when the gate is toothless.
	if [ "$expect" = fail ] && [ "$rc" -ne 0 ] && [ -n "$needle" ] &&
		! grep -qF -- "$needle" <<<"$out"; then
		printf 'WRONG REASON  %s\n              it failed, but not saying: %s\n' "$name" "$needle"
		failures=$((failures + 1))
		return
	fi
	if [ "$expect" = fail ] && [ "$rc" -eq 0 ]; then
		printf 'TOOTHLESS  %s\n           the gate passed on a fault it exists to catch\n' "$name"
		failures=$((failures + 1))
	elif [ "$expect" = pass ] && [ "$rc" -ne 0 ]; then
		printf 'OVEREAGER  %s\n           the gate failed on something it must not catch\n' "$name"
		failures=$((failures + 1))
		printf '%s\n' "$out" | head -4 | sed 's/^/           /'
	else
		printf 'ok  %-58s (%s)\n' "$name" "$expect"
	fi
}

py() { printf 'def edit(p, a, b):\n    s = open(p).read()\n    assert a in s, "pattern not found in " + p\n    open(p, "w").write(s.replace(a, b, 1))\n%s\n' "$1"; }

echo "=== faults each gate must catch ==="

# invariant 4: this provider goes into other people's Terraform, so a
# dependency here is a dependency for everyone who uses it. The indirect one is
# promoted rather than invented, so go.sum does not move.
run_case "deps-tight: an undeclared direct dependency" fail \
	'./scripts/deps-tight.sh' \
	"$(py 'edit("go.mod", "github.com/agext/levenshtein v1.2.3 // indirect", "github.com/agext/levenshtein v1.2.3")')" \
	"undeclared direct dependency"

# The reverse: the allow-list describing a repo that no longer exists.
run_case "deps-tight: a declared dependency gone from go.mod" fail \
	'./scripts/deps-tight.sh' \
	"$(py 'import re
s = open("go.mod").read()
m = re.search(r"\tgithub\.com/hashicorp/terraform-plugin-log v[^\n]*\n", s)
assert m, "pattern not found in go.mod"
open("go.mod", "w").write(s.replace(m.group(0), "", 1))')" \
	"is gone from go.mod"

# invariant 6: docs are generated, never hand-edited. A hand edit survives
# until the next regeneration and then vanishes, taking the correction with it.
run_case "docs-generated: a doc page edited by hand" fail \
	'./scripts/docs-generated.sh' \
	"$(py 'edit("docs/resources/budget.md", "# taipan_budget (Resource)", "# taipan_budget (Resource)\n\nA sentence somebody added by hand, which the next regeneration deletes.")')" \
	"the committed docs are not what the schema generates"

# The scenarios exist so what this provider promises can be read without
# reading Go. The drift that breaks that is not a deleted scenario, it is a
# RENAMED test: the rename is ordinary housekeeping, the scenario goes on
# reading like a specification, and nothing runs it any more.
run_case "scenarios-have-tests: a tag naming a test that was renamed" fail \
	'./scripts/scenarios-have-tests.sh' \
	"$(py 'edit("internal/provider/mapping_test.go", "func TestStringOrNullKeepsAnAbsentServerFieldOutOfState(", "func TestStringOrNullKeepsAnAbsentServerFieldOutOfStateRenamed(")')" \
	"names no Go test that exists"

run_case "scenarios-have-tests: a scenario with no tag at all" fail \
	'./scripts/scenarios-have-tests.sh' \
	"$(py 'p = "features/configuring-the-provider.feature"
s = open(p).read()
open(p, "w").write(s + "\n  Scenario: A promise nobody bound to a test\n    Given nothing holds this\n")')" \
	"no @test: tag"

# invariant 10: a number this README states about itself is re-read. Both
# directions of the floor: a claim above what the tests reach, and tests that
# fall through a claim that was true when written.
run_case "readme-numbers: a coverage floor above what the tests reach" fail \
	'./scripts/readme-numbers.sh' \
	"$(py 'edit("README.md", "at least 92% of statements", "at least 99% of statements")')" \
	"and the README claims at least"

# The count is read out of the README rather than written in here. Hardcoding
# it made this case BROKEN the moment two scenarios were added, which the
# harness reported honestly and is the only reason it was noticed. A case that
# has to be edited every time the subject grows is a case that will one day be
# edited to stay quiet instead.
run_case "readme-numbers: a scenario count that does not match features/" fail \
	'./scripts/readme-numbers.sh' \
	"$(py 'import re
s = open("README.md").read()
m = re.search(r"\*\*([0-9]+) scenarios\*\*", s)
assert m, "README states no scenario count for this case to break"
open("README.md", "w").write(
    s.replace(m.group(0), "**%d scenarios**" % (int(m.group(1)) + 5))
)')" \
	"scenarios and features/"

# The acceptance table, both directions. The second is the one worth having:
# a test added and never listed leaves the table reading like a census when it
# has quietly become a sample.
run_case "readme-numbers: a test dropped from the acceptance table" fail \
	'./scripts/readme-numbers.sh' \
	"$(py 'edit("README.md", "| `TestAccAgentPassportResource_Import` | a passport round-trips through import |\n", "")')" \
	"does not name"

run_case "readme-numbers: the table names a test that no longer exists" fail \
	'./scripts/readme-numbers.sh' \
	"$(py 'edit("README.md", "| `TestAccBudgetResource` |", "| `TestAccBudgetResourceRenamedAwayLongAgo` |")')" \
	"no longer exists"

# The two subject-removal cases for this check. The first was a real hole, not
# a hypothetical one: scoped to the whole README rather than to the table, the
# check stayed green when a row was deleted, because a paragraph elsewhere on
# the page still named the same test. The header line is the anchor, so losing
# it has to be "measured nothing" and never OK.
run_case "readme-numbers: the acceptance table's anchor line removed" fail \
	'./scripts/readme-numbers.sh' \
	"$(py 'edit("README.md", "| test | what it establishes |", "| the anchor is gone |")')" \
	"measured nothing"

run_case "readme-numbers: no test file left to enumerate" fail \
	'./scripts/readme-numbers.sh' \
	"$(py 'import pathlib
for f in pathlib.Path("internal/provider").glob("*_test.go"):
    f.unlink()')" \
	"measured nothing"

echo
echo "=== and what they must NOT catch ==="

run_case "deps-tight: another indirect dependency added" pass \
	'./scripts/deps-tight.sh' \
	"$(py 'edit("go.mod", "\tgithub.com/agext/levenshtein v1.2.3 // indirect", "\tgithub.com/agext/levenshtein v1.2.3 // indirect\n\tgithub.com/kr/pretty v0.3.1 // indirect")')"

# Only ONE direction is checked, on purpose. Most tests here are not promises
# to an operator: the sensitive-attribute walkers and the client tests hold
# invariants, not documented behaviour. A gate demanding a scenario per test
# would get scenarios deleted to keep it quiet.
run_case "scenarios-have-tests: a test with no scenario, which is allowed" pass \
	'./scripts/scenarios-have-tests.sh' \
	"$(py 'p = "internal/provider/mapping_test.go"
s = open(p).read()
open(p, "w").write(s + "\nfunc TestAnAssertionThatIsNotAPromise(t *testing.T) { _ = t }\n")')"

# A floor UNDER what the tests reach is understating, not lying. It gets a loud
# line and must not be a red exit: refusing it would teach people to leave the
# number off the README entirely, which is the outcome this gate exists against.
run_case "readme-numbers: a floor well under actual, which is not a failure" pass \
	'./scripts/readme-numbers.sh' \
	"$(py 'edit("README.md", "at least 92% of statements", "at least 20% of statements")')"

echo
echo "=== and the one this estate learned the hard way ==="
echo "    a gate whose subject is gone must SAY so, not report OK on nothing"

# The whole subject of the docs gate removed. A diff of nothing against nothing
# is empty, and empty reads exactly like agreement, so this must fail instead.
# It answers with the disagreement rather than with "measured nothing", which
# is correct here and worth stating: the schema DOES generate pages, and none
# of them is committed, so that is a real mismatch and not an empty read. The
# genuinely-measured-nothing paths in this gate are the ones it names itself,
# tfplugindocs failing to install and the tree failing to copy, and neither can
# be provoked from a mutation to the repository.
run_case "scenarios-have-tests: no feature file left" fail \
	'./scripts/scenarios-have-tests.sh' \
	"$(py 'import subprocess
subprocess.run(["git", "mv", "features", "features-elsewhere"], check=True)')" \
	"measured nothing"

run_case "scenarios-have-tests: no _test.go left anywhere" fail \
	'./scripts/scenarios-have-tests.sh' \
	"$(py 'import subprocess, glob
for f in glob.glob("internal/**/*_test.go", recursive=True):
    subprocess.run(["git", "mv", f, f + ".moved"], check=True)')" \
	"measured nothing"

run_case "readme-numbers: no README left to read" fail \
	'./scripts/readme-numbers.sh' \
	"$(py 'import subprocess
subprocess.run(["git", "mv", "README.md", "README-elsewhere.md"], check=True)')" \
	"measured nothing"

run_case "docs-generated: no committed docs left to compare" fail \
	'./scripts/docs-generated.sh' \
	"$(py 'import subprocess, glob
n = 0
for f in glob.glob("docs/**/*.md", recursive=True):
    subprocess.run(["git", "rm", "-q", f], check=True)
    n += 1
assert n, "no generated docs in this repo"')"

# Invariant 12. Under pipefail a pipe into grep -q fails when the writer is still writing, so a healthy tree
# goes red at random on a loaded machine. The first cases plant the construct; the middle ones are what
# must not be flagged; the last ones break the gate itself, because a reader that has stopped matching
# reports what a clean tree reports.

run_case "no-reader-leaves-a-pipe-early: a gate pipes its text into grep -q again" fail \
	'./scripts/no-reader-leaves-a-pipe-early.sh' \
	"$(py 'edit("scripts/deps-tight.sh", "#!/usr/bin/env bash\n", "#!/usr/bin/env bash\nprintf \x27%s\\n\x27 \"$x\" | grep -q y\n")')" \
	'scripts/deps-tight.sh:'

run_case "no-reader-leaves-a-pipe-early: the pipe is carried over a line" fail \
	'./scripts/no-reader-leaves-a-pipe-early.sh' \
	"$(py 'edit("scripts/deps-tight.sh", "#!/usr/bin/env bash\n", "#!/usr/bin/env bash\nprintf \x27%s\\n\x27 \"$x\" \\\n  | grep -q y\n")')" \
	'scripts/deps-tight.sh:'

run_case "no-reader-leaves-a-pipe-early: a workflow step reads through the pipe" fail \
	'./scripts/no-reader-leaves-a-pipe-early.sh' \
	"$(py 'edit(".github/workflows/ci.yml", "run: ./scripts/deps-tight.sh", "run: printf x | grep -q x")')" \
	'.github/workflows/ci.yml:'

run_case "no-reader-leaves-a-pipe-early: the words are only in a comment" pass \
	'./scripts/no-reader-leaves-a-pipe-early.sh' \
	"$(py 'edit("scripts/deps-tight.sh", "#!/usr/bin/env bash\n", "#!/usr/bin/env bash\n# printf x | grep -q x\n")')"

run_case "no-reader-leaves-a-pipe-early: the words are a command handed to another shell" pass \
	'./scripts/no-reader-leaves-a-pipe-early.sh' \
	"$(py 'edit("scripts/deps-tight.sh", "#!/usr/bin/env bash\n", "#!/usr/bin/env bash\nsh -c \"printf x | grep -q x\"\n")')"

run_case "no-reader-leaves-a-pipe-early: the words are in a here-document" pass \
	'./scripts/no-reader-leaves-a-pipe-early.sh' \
	"$(py 'edit("scripts/deps-tight.sh", "#!/usr/bin/env bash\n", "#!/usr/bin/env bash\ncat <<\x27EOF\x27\nprintf x | grep -q x\nEOF\n")')"

run_case "no-reader-leaves-a-pipe-early: grep -c reads to the end of a pipe" pass \
	'./scripts/no-reader-leaves-a-pipe-early.sh' \
	"$(py 'edit("scripts/deps-tight.sh", "#!/usr/bin/env bash\n", "#!/usr/bin/env bash\nprintf x | grep -c x >/dev/null\n")')"

run_case "no-reader-leaves-a-pipe-early: a here-string has no pipe to leave" pass \
	'./scripts/no-reader-leaves-a-pipe-early.sh' \
	"$(py 'edit("scripts/deps-tight.sh", "#!/usr/bin/env bash\n", "#!/usr/bin/env bash\ngrep -q x <<<x\n")')"

run_case "no-reader-leaves-a-pipe-early: a substitution in quotes reads through the pipe" fail \
	'./scripts/no-reader-leaves-a-pipe-early.sh' \
	"$(py 'edit("scripts/deps-tight.sh", "#!/usr/bin/env bash\n", "#!/usr/bin/env bash\nx=\"$(printf y | grep -m1 y)\"\n")')" \
	'scripts/deps-tight.sh:2 pipes into `grep -m1`'

run_case "no-reader-leaves-a-pipe-early: a long option leaves as early as a short one" fail \
	'./scripts/no-reader-leaves-a-pipe-early.sh' \
	"$(py 'edit("scripts/deps-tight.sh", "#!/usr/bin/env bash\n", "#!/usr/bin/env bash\nprintf y | grep --quiet y\n")')" \
	'scripts/deps-tight.sh:2 pipes into `grep --quiet`'

run_case "no-reader-leaves-a-pipe-early: a quote left open loses the reader its place" fail \
	'./scripts/no-reader-leaves-a-pipe-early.sh' \
	"$(py 's = open("scripts/deps-tight.sh").read()
open("scripts/deps-tight.sh", "w").write(s + "echo \"open\n")')" \
	'lost its place'

run_case "no-reader-leaves-a-pipe-early: the reader stops knowing -q" fail \
	'./scripts/no-reader-leaves-a-pipe-early.sh' \
	"$(py 'edit("scripts/no-reader-leaves-a-pipe-early.sh", "if ch in \"qmlL\":", "if ch in \"mlL\":")')" \
	'the reader missed'

run_case "no-reader-leaves-a-pipe-early: the reader stops reporting what it finds" fail \
	'./scripts/no-reader-leaves-a-pipe-early.sh' \
	"$(py 'edit("scripts/no-reader-leaves-a-pipe-early.sh", "found.append((m.start(), flag))", "pass")')" \
	'the reader missed'

run_case "no-reader-leaves-a-pipe-early: the reader starts reading quoted text" fail \
	'./scripts/no-reader-leaves-a-pipe-early.sh' \
	"$(py 'edit("scripts/no-reader-leaves-a-pipe-early.sh", "blank(i, end + 1)", "pass")')" \
	'the reader flagged'

run_case "no-reader-leaves-a-pipe-early: the control writes less than a pipe holds" fail \
	'./scripts/no-reader-leaves-a-pipe-early.sh' \
	"$(py 'edit("scripts/no-reader-leaves-a-pipe-early.sh", "WRITER = \"seq 1 400000\"", "WRITER = \"seq 1 3\"")')" \
	'it must fail every time'

run_case "no-reader-leaves-a-pipe-early: no pipe is read" fail \
	'./scripts/no-reader-leaves-a-pipe-early.sh' \
	"$(py 'edit("scripts/no-reader-leaves-a-pipe-early.sh", "pipes += len(PIPE.findall(masked))", "pipes += 0")')" \
	'measured NOTHING'

run_case "no-reader-leaves-a-pipe-early: no shell file is read" fail \
	'./scripts/no-reader-leaves-a-pipe-early.sh' \
	"$(py 'edit("scripts/no-reader-leaves-a-pipe-early.sh", "if path.endswith(\".sh\") or path.startswith(\".githooks/\") or (first.startswith(\"#!\") and \"bash\" in first):", "if False:")')" \
	'measured NOTHING'

run_case "no-reader-leaves-a-pipe-early: no workflow step is read" fail \
	'./scripts/no-reader-leaves-a-pipe-early.sh' \
	"$(py 'edit("scripts/no-reader-leaves-a-pipe-early.sh", "elif path.startswith(\".github/workflows/\") and", "elif path.startswith(\".github/flows/\") and")')" \
	'measured NOTHING'

echo
echo "=== the wardryx policy fields ==="

# A wardryx checkout made out of the pinned sample, so these cases need no
# sibling repository. Rebuilt before each case: restore() only resets this tree.
WX="$(mktemp -d)"
export WX
fake_wardryx() {
	python3 - <<'PY'
import os
import pathlib
root = pathlib.Path(os.environ["WX"])
pin = pathlib.Path("internal/provider/testdata/wardryx-policy-fields.txt").read_text()
rows = [ln.split() for ln in pin.splitlines() if ln and not ln.startswith("#")]


def struct(name, label, extra=""):
    body = "".join(f'\tF{i} {t} `json:"{n},omitempty"`\n' for i, (s, n, t) in enumerate(rows) if s == label)
    return f"type {name} struct {{\n\t// a comment\n{extra}{body}}}\n"


(root / "internal/policy").mkdir(parents=True, exist_ok=True)
(root / "internal/api").mkdir(parents=True, exist_ok=True)
(root / "internal/policy/policy.go").write_text(struct("Policy", "policy") + struct("SignalRule", "signal"))
(root / "internal/api/api.go").write_text(struct("policyDTO", "dto", "\tpolicy.Policy\n"))
PY
}
wx_case() {
	fake_wardryx
	run_case "$1" "$2" './scripts/wardryx-policy-fields.sh "$WX"' "$3" "${4:-}"
}
WXP='import os
p = os.environ["WX"] + "/internal/policy/policy.go"
'
wx_case "wardryx-policy-fields: the sample and wardryx agree" pass 'pass'
wx_case "wardryx-policy-fields: wardryx gains a field" fail \
	"$(py "$WXP"'edit(p, "type Policy struct {\n", "type Policy struct {\n\tBrand []string `json:\"deny_brand_new,omitempty\"`\n")')" \
	"wardryx has a field the pinned sample does not: policy deny_brand_new []string"
wx_case "wardryx-policy-fields: a threshold stops being a pointer" fail \
	"$(py "$WXP"'import re
s = open(p).read()
new, n = re.subn(r"\*float64 (`json:\"deny_above_usd)", r"float64 \1", s)
assert n == 1
open(p, "w").write(new)')" \
	"the pinned sample has a field wardryx does not: policy deny_above_usd *float64"
wx_case "wardryx-policy-fields: the Policy struct is renamed" fail \
	"$(py "$WXP"'edit(p, "type Policy struct", "type Rule struct")')" \
	"MEASURED NOTHING"
wx_case "wardryx-policy-fields: a field line it cannot read" fail \
	"$(py "$WXP"'edit(p, "type Policy struct {\n", "type Policy struct {\n\tEmbedded\n")')" \
	"MEASURED NOTHING"
wx_case "wardryx-policy-fields: no wardryx source" fail \
	"$(py "$WXP"'os.remove(p)')" \
	"MEASURED NOTHING"
rm -rf "$WX"

# The other half, which runs with go test: the schema against the sample.
SCHEMA_GATE="go test ./internal/provider/ -run '^TestWardryxPolicySchemaMatchesThePinnedFields\$' -count=1"
run_case "policy schema: an attribute is dropped from the schema" fail "$SCHEMA_GATE" \
	"$(py 'edit("internal/provider/wardryx_policy_resource.go", "\"allow_tool\":    optionalList(", "\"allow_toolz\":    optionalList(")')" \
	"schema attributes"
run_case "policy schema: the sample holds a field the schema lacks" fail "$SCHEMA_GATE" \
	"$(py 'p = "internal/provider/testdata/wardryx-policy-fields.txt"
s = open(p).read()
open(p, "w").write(s + "policy deny_brand_new []string\n")')" \
	"schema attributes"
run_case "policy schema: an empty sample" fail "$SCHEMA_GATE" \
	"$(py 'open("internal/provider/testdata/wardryx-policy-fields.txt", "w").write("# empty\n")')" \
	"lists no field"

run_case "policy mutants: the killing test stops asserting" fail 'MUTANTS=M2 ./scripts/wardryx-policy-mutants.sh' \
	"$(py 'edit("internal/provider/wardryx_policy_fields_test.go", "if !v.IsNull() {", "if !v.IsNull() && v.IsUnknown() {")')" \
	"SURVIVED M2"
run_case "policy mutants: an anchor that has gone" fail 'MUTANTS=M7 ./scripts/wardryx-policy-mutants.sh' \
	"$(py 'edit("internal/provider/wardryx_policy_resource.go", "if len(result.Unknown) > 0 {", "if 0 < len(result.Unknown) {")')" \
	"STALE"
run_case "policy mutants: no mutant of that name" fail_env 'MUTANTS=M999 ./scripts/wardryx-policy-mutants.sh' 'pass' \
	"MEASURED NOTHING"

echo
if [ -n "$(git status --porcelain)" ]; then
	printf 'FAIL: this script left the tree dirty, so it cannot be trusted about anything above\n'
	git status --porcelain | head -5
	exit 1
fi

# --- ./scripts/coverage-floor.sh -------------------------------------------
# The coverage floor reads a report the toolchain wrote, so its cases plant
# reports in a scratch directory instead of mutating a tracked file: one per
# format the gate reads (go, rust, python, js), each below the floor (must
# fail), above it (must pass), and with nothing in it (must say MEASURED
# NOTHING). Then the ratchet: a floor that went down must fail, one that rose
# must pass, and no floor file at all is MEASURED NOTHING.
cov_dir="$(mktemp -d)"
cov_failures=0
cov_case() { # name, expect (fail|pass|nothing), command...
	local name="$1" expect="$2" out rc ok=0 said=0
	shift 2
	cases=$((cases + 1))
	if out="$("$@" 2>&1)"; then rc=0; else rc=$?; fi
	if grep -q 'MEASURED NOTHING' <<<"$out"; then said=1; fi
	case "$expect" in
	fail) if [ "$rc" -ne 0 ] && [ "$said" -eq 0 ]; then ok=1; fi ;;
	pass) if [ "$rc" -eq 0 ]; then ok=1; fi ;;
	nothing) if [ "$rc" -ne 0 ] && [ "$said" -eq 1 ]; then ok=1; fi ;;
	esac
	if [ "$ok" -eq 1 ]; then
		printf 'ok    coverage-floor: %s\n' "$name"
	else
		printf 'FAIL  coverage-floor: %s (expected %s, exit %s)\n' "$name" "$expect" "$rc"
		printf '%s\n' "$out" | sed 's/^/      /'
		cov_failures=$((cov_failures + 1))
	fi
}
printf '50\n' >"$cov_dir/floor"
printf 'a.go:1:\tF\t40.0%%\ntotal:\t(statements)\t40.0%%\n' >"$cov_dir/go-low"
printf 'a.go:1:\tF\t60.0%%\ntotal:\t(statements)\t60.0%%\n' >"$cov_dir/go-high"
printf 'total:\t(statements)\t0.0%%\n' >"$cov_dir/go-empty"
printf '{"data":[{"totals":{"lines":{"count":10,"covered":4,"percent":40.0}}}]}' >"$cov_dir/rust-low"
printf '{"data":[{"totals":{"lines":{"count":10,"covered":6,"percent":60.0}}}]}' >"$cov_dir/rust-high"
printf '{"data":[{"totals":{"lines":{"count":0,"covered":0,"percent":0}}}]}' >"$cov_dir/rust-empty"
printf '{"totals":{"num_statements":10,"percent_covered":40.0}}' >"$cov_dir/py-low"
printf '{"totals":{"num_statements":10,"percent_covered":60.0}}' >"$cov_dir/py-high"
printf '{"totals":{"num_statements":0,"percent_covered":100.0}}' >"$cov_dir/py-empty"
printf '{"total":{"lines":{"total":10,"covered":4,"pct":40}}}' >"$cov_dir/js-low"
printf '{"total":{"lines":{"total":10,"covered":6,"pct":60}}}' >"$cov_dir/js-high"
printf '{"total":{"lines":{"total":0,"covered":0,"pct":100}}}' >"$cov_dir/js-empty"
for f in go rust py js; do
	cov_case "$f below the floor" fail ./scripts/coverage-floor.sh check "$cov_dir/$f-low" "$cov_dir/floor"
	cov_case "$f above the floor" pass ./scripts/coverage-floor.sh check "$cov_dir/$f-high" "$cov_dir/floor"
	cov_case "$f counting nothing" nothing ./scripts/coverage-floor.sh check "$cov_dir/$f-empty" "$cov_dir/floor"
done
cov_case "no report at all" nothing ./scripts/coverage-floor.sh check "$cov_dir/absent" "$cov_dir/floor"
printf 'not a report\n' >"$cov_dir/garbage"
cov_case "a file that is not a report" nothing ./scripts/coverage-floor.sh check "$cov_dir/garbage" "$cov_dir/floor"
cov_case "no floor recorded" nothing ./scripts/coverage-floor.sh check "$cov_dir/go-high" "$cov_dir/absent"
printf '49.5\n' >"$cov_dir/lower"
printf '# comment\n51\n' >"$cov_dir/higher"
cov_case "ratchet: floor went down" fail ./scripts/coverage-floor.sh ratchet "$cov_dir/floor" "$cov_dir/lower"
cov_case "ratchet: floor rose" pass ./scripts/coverage-floor.sh ratchet "$cov_dir/floor" "$cov_dir/higher"
cov_case "ratchet: no floor file" nothing ./scripts/coverage-floor.sh ratchet "$cov_dir/floor" "$cov_dir/absent"
# The floor this repository actually records must be one the gate can read.
cov_case "the recorded floor parses" pass ./scripts/coverage-floor.sh ratchet "$cov_dir/absent" "${COVERAGE_FLOOR_FILE:-.coverage-floor}"
rm -rf "$cov_dir"
if [ "$cov_failures" -gt 0 ]; then
	if [ -n "${failures+x}" ]; then
		failures=$((failures + cov_failures))
	else
		echo "TOOTHLESS: coverage-floor, $cov_failures case(s) above" >&2
		exit 1
	fi
fi
# ---------------------------------------------------------------------------

if [ "$failures" -gt 0 ]; then
	printf '%d of %d cases failed.\n' "$failures" "$cases"
	printf 'A gate that has quietly stopped catching anything looks exactly like a gate\n'
	printf 'with nothing to catch, and stays that way until the fault it guards ships.\n'
	exit 1
fi

printf 'OK: %d cases. Every gate fails on its own fault, passes on a non-fault,\n' "$cases"
printf '    and refuses to report success when it measured nothing.\n'
