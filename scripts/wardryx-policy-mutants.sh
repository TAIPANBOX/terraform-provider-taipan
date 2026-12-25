#!/usr/bin/env bash
# Named mutants of taipan_wardryx_policy, each a way the policy could be written
# or read wrong without an error, and the test that catches it.
#
# Every named test must pass on the unchanged tree. Then each mutant is planted
# alone: its anchor must stand exactly once, the package must still build, and
# the named test must fail ("--- FAIL: <test>"; a build failure or a panic is
# not a kill). Everything runs in a copy of the tracked files, so a run that is
# killed half way leaves no mutant in the checkout.
#
# MUTANTS="M1 M3" runs those alone.
set -uo pipefail
cd "$(git rev-parse --show-toplevel)" || exit 1

# The tracked files as they are on disk.
COPY="$(mktemp -d)"
trap 'rm -rf "$COPY"' EXIT
if ! git ls-files -z | tar --null -cf - -T - 2>/dev/null | tar -xf - -C "$COPY" 2>/dev/null; then
	echo "FAIL: MEASURED NOTHING: could not copy the tracked tree"
	exit 1
fi
cd "$COPY" || exit 1

python3 - <<'PY'
import os
import pathlib
import subprocess
import sys

D = "internal/provider/"
R = D + "wardryx_policy_resource.go"
C = D + "wardryx_client.go"

MUTANTS = [
    ("M1", "a zero ceiling is dropped on the way out", R, "\treturn doc, diags\n",
     "\tif p := doc.DenyAboveUSD; p != nil && *p == 0 {\n\t\tdoc.DenyAboveUSD = nil\n\t}\n\treturn doc, diags\n",
     "TestAnExplicitZeroThresholdReachesWardryx"),
    ("M2", "an absent threshold is read as zero", R, "types.Float64PointerValue(rec.RequireHumanAboveUSD),",
     "types.Float64Value(0),", "TestAnAbsentThresholdIsNotReadAsZero"),
    ("M3", "allow_tool is not sent", R, "list(data.AllowTool, &doc.AllowTool)", "list(data.DenyTool, &doc.AllowDomains)",
     "TestModelToDocumentCarriesEveryFieldTheOperatorWrote"),
    ("M4", "when_absent is not sent", R, "WhenAbsent:     h.WhenAbsent.ValueStringPointer(),", "",
     "TestModelToDocumentCarriesEveryFieldTheOperatorWrote"),
    ("M5", "an unknown field passes the write check", R, "if len(stored.Unknown) > 0 {", "if len(stored.Unknown) > 99 {",
     "TestAWriteThatWouldEraseAnUnknownFieldIsRefused"),
    ("M6", "a nested unknown field is not noticed", C, "for name := range hold {", "for name := range map[string]any(nil) {\n\t\t_ = hold",
     "TestAFieldTheProviderDoesNotKnowIsReportedOnRead"),
    ("M7", "the plan says nothing about an unknown field", R, "if len(result.Unknown) > 0 {", "if len(result.Unknown) > 99 {",
     "TestAFieldTheProviderDoesNotKnowIsReportedOnRead"),
    ("M8", "create overwrites an existing policy", R, "if len(differ) == 0 {", "if len(differ) >= 0 {",
     "TestCreateDoesNotEraseAPolicyThatAlreadyExists"),
    ("M9", "create minds only dropped fields, not changed ones", R, "if !reflect.DeepEqual(stored[name], sent[name]) {",
     "if !reflect.DeepEqual(stored[name], sent[name]) && sent[name] == nil {", "TestCreateDoesNotChangeAStoredRuleUnseen"),
    ("M10", "a failed guard read lets the write through", R,
     '"reading the stored policy before replacing it: "+err.Error())\n\t\treturn false',
     '"reading the stored policy before replacing it: "+err.Error())\n\t\treturn true',
     "TestWardryxPolicyApplyStopsWhenTheStoredPolicyCannotBeRead"),
    ("M11", "a new policy is refused as if unreadable", R, "apiErr.StatusCode == http.StatusNotFound {\n\t\t\tif prior == nil",
     "apiErr.StatusCode == http.StatusGone {\n\t\t\tif prior == nil", "TestWardryxPolicyApplyTakesTheServerNameDefault"),
    ("M12", "an unset org is not kept", R, "[]planmodifier.String{stringplanmodifier.UseStateForUnknown()}",
     "[]planmodifier.String{}", "TestAnOrgLeftOutOfTheConfigurationKeepsTheStoredOne"),
    ("M13", "create does not mind a field the configuration adds", R,
     "for name := range sent {\n\t\tnames[name] = true", "for name := range sent {\n\t\tnames[name] = stored[name] != nil\n\t\tif !names[name] {\n\t\t\tdelete(names, name)\n\t\t}",
     "TestCreateAdoptsOnlyAnIdenticalPolicy"),
    ("M14", "update writes over a change made since the plan", R, "prior.UpdatedAt.ValueString() != stored.UpdatedAt {",
     "prior.UpdatedAt.ValueString() == \"never\" {", "TestUpdateRefusesAPolicyWrittenSinceThePlan"),
    ("M15", "old state removes a field it never held", R, "if len(unseen) > 0 {", "if len(unseen) > 99 {",
     "TestUpdateFromStateOfAnEarlierVersion"),
    ("M16", "policy writes do not take turns", C, "c.writes.Lock()\n\tdefer c.writes.Unlock()\n\trespBody, status, err := c.do(httpReq)\n\tif err != nil {\n\t\treturn nil, err",
     "respBody, status, err := c.do(httpReq)\n\tif err != nil {\n\t\treturn nil, err", "TestPolicyWritesTakeTurns"),
    ("M17", "org is not read", R, "types.StringValue(rec.Org),", "types.StringValue(\"\"),", "TestReadCarriesEveryFieldIntoState"),
    ("M18", "grant_tool is not read", R, "list(rec.GrantTool),", "list(nil),", "TestReadCarriesEveryFieldIntoState"),
    ("M19", "when_absent is not read", R, "types.StringPointerValue(h.WhenAbsent),", "types.StringNull(),",
     "TestReadCarriesEveryFieldIntoState"),
    ("M20", "min_probability is not read", R, "types.Float64PointerValue(h.MinProbability),", "types.Float64Null(),",
     "TestReadCarriesEveryFieldIntoState"),
    ("M21", "require_identity_source is not read", R, "list(rec.RequireIdentitySource),", "list(nil),",
     "TestReadCarriesEveryFieldIntoState"),
    ("M22", "max_chain_depth is not read", R, "types.Int64Value(rec.MaxChainDepth),", "types.Int64Value(0),",
     "TestReadCarriesEveryFieldIntoState"),
    ("M23", "update writes back a policy deleted since the plan", R, "if prior == nil {\n\t\t\t\treturn true",
     "if prior == nil || id != \"\" {\n\t\t\t\treturn true", "TestUpdateRefusesAPolicyDeletedSinceThePlan"),
]

want = os.environ.get("MUTANTS", "").split()
chosen = [m for m in MUTANTS if not want or m[0] in want]
if not chosen:
    print("FAIL: MEASURED NOTHING: no mutant matches MUTANTS")
    sys.exit(1)


def go_test(run):
    return subprocess.run(["go", "test", "-count=1", "-v", "-run", run, "./" + D], capture_output=True, text=True)


names = sorted({m[5] for m in chosen})
base = go_test("^(" + "|".join(names) + ")$")
if base.returncode != 0 or any(f"--- PASS: {n} " not in base.stdout for n in names):
    print("FAIL: MEASURED NOTHING: the named tests do not all pass on the unchanged tree")
    print((base.stdout + base.stderr)[-2000:])
    sys.exit(1)

failed = 0
for mid, what, path, old, new, test in chosen:
    p = pathlib.Path(path)
    src = p.read_text()
    if src.count(old) != 1:
        print(f"STALE    {mid} {what}: the anchor stands {src.count(old)} times in {path}")
        failed += 1
        continue
    try:
        p.write_text(src.replace(old, new))
        built = subprocess.run(["go", "test", "-vet=off", "-run", "^$", "./" + D], capture_output=True, text=True)
        res = go_test(f"^{test}$") if built.returncode == 0 else built
    finally:
        p.write_text(src)
    if built.returncode != 0:
        print(f"BROKEN   {mid} {what}: does not build\n{built.stdout}{built.stderr}")
        failed += 1
    elif f"--- FAIL: {test} " in res.stdout and "panic:" not in res.stdout:
        print(f"killed   {mid} {what}  <- {test}")
    else:
        print(f"SURVIVED {mid} {what}: {test} did not fail")
        failed += 1

if failed:
    print(f"FAIL: {failed} of {len(chosen)} mutants not killed")
    sys.exit(1)
print(f"OK: {len(chosen)} of {len(chosen)} mutants killed")
PY
