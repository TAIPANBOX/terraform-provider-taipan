#!/usr/bin/env bash
# The fields of a Wardryx policy, as PUT and GET /v1/policies/{id} carry them,
# against the pinned sample internal/provider/testdata/wardryx-policy-fields.txt.
#
# PUT replaces the whole policy, so a field wardryx has and this provider does
# not is a field an apply removes. Two halves hold that:
#   1. TestWardryxPolicySchemaMatchesThePinnedFields holds the provider's schema
#      and wire types to the pinned sample (go test, no wardryx needed);
#   2. this script holds the pinned sample to a wardryx checkout.
#
#   ./scripts/wardryx-policy-fields.sh <wardryx-dir>          compare
#   ./scripts/wardryx-policy-fields.sh --write <wardryx-dir>  refresh the sample
#
# The sample is taken from a released wardryx tag, named in its header. CI
# reads the tag there, checks that release out, and holds the sample and the
# acceptance tests to it. wardryx main is compared too, as a warning only. To
# move to a new release: check out its tag, run --write, commit the sample.
#
# After --write, `go test ./internal/provider/` names every field the provider
# now has to learn (or to list as refused by wardryx, with the reason).
# It reads struct fields line by line and refuses a line it cannot read, a
# missing struct or an empty one: each of those is MEASURED NOTHING, not OK.
set -uo pipefail
cd "$(git rev-parse --show-toplevel)" || exit 1

python3 - "$@" <<'PY'
import pathlib
import re
import subprocess
import sys

PIN = pathlib.Path("internal/provider/testdata/wardryx-policy-fields.txt")
STRUCTS = [
    ("policy", "internal/policy/policy.go", "Policy"),
    ("signal", "internal/policy/policy.go", "SignalRule"),
    ("dto", "internal/api/api.go", "policyDTO"),
]
FIELD = re.compile(r'^\t[A-Z]\w*\s+(\S+)\s+`[^`]*json:"([a-z0-9_]+)(?:,omitempty)?"[^`]*`\s*$')


def nothing(why):
    print(f"FAIL: MEASURED NOTHING: {why}")
    sys.exit(1)


args = sys.argv[1:]
write = args[:1] == ["--write"]
if write:
    args = args[1:]
if len(args) != 1:
    nothing("give one wardryx checkout directory")
root = pathlib.Path(args[0])

lines = []
for label, rel, name in STRUCTS:
    src = root / rel
    if not src.is_file():
        nothing(f"{src} is not a file")
    body = re.search(rf"^type {name} struct \{{\n(.*?)^\}}", src.read_text(), re.M | re.S)
    if not body:
        nothing(f"no struct {name} in {src}")
    found = 0
    for line in body.group(1).splitlines():
        s = line.strip()
        if not s or s.startswith("//"):
            continue
        # policyDTO embeds Policy, which is read on its own above.
        if label == "dto" and s == "policy.Policy":
            continue
        m = FIELD.match(line)
        if not m:
            nothing(f"cannot read this line of {name}: {s}")
        lines.append(f"{label} {m.group(2)} {m.group(1)}")
        found += 1
    if not found:
        nothing(f"struct {name} in {src} has no field")

if write:
    def git(*a):
        return subprocess.run(["git", "-C", str(root), *a], capture_output=True, text=True).stdout.strip()

    sha = git("rev-parse", "HEAD")
    tag = git("describe", "--tags", "--exact-match")
    if not sha or not tag:
        nothing(f"{root} is not a checkout of a released tag, and the sample is pinned to one")
    head = [
        "# Wardryx's policy fields: <struct> <json name> <Go type>.",
        "# Written by scripts/wardryx-policy-fields.sh --write; never edit by hand.",
        f"# Read from TAIPANBOX/wardryx at {tag} ({sha}).",
    ]
    PIN.parent.mkdir(parents=True, exist_ok=True)
    PIN.write_text("\n".join(head + lines) + "\n")
    print(f"wrote {len(lines)} fields to {PIN}")
    sys.exit(0)

if not PIN.is_file():
    nothing(f"{PIN} is not here")
pinned = [ln for ln in PIN.read_text().splitlines() if ln and not ln.startswith("#")]
if not pinned:
    nothing(f"{PIN} lists no field")
added = [ln for ln in lines if ln not in pinned]
gone = [ln for ln in pinned if ln not in lines]
for ln in added:
    print(f"FAIL: wardryx has a field the pinned sample does not: {ln}")
for ln in gone:
    print(f"FAIL: the pinned sample has a field wardryx does not: {ln}")
if added or gone:
    print("Refresh with: ./scripts/wardryx-policy-fields.sh --write <wardryx-dir>")
    print("then teach the provider what go test names.")
    sys.exit(1)
print(f"OK: the pinned sample lists wardryx's {len(lines)} policy fields.")
PY
