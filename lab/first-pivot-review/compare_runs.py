"""Compare two first-pivot kit runs (results.jsonl) side by side.

usage: python compare_runs.py <before/results.jsonl> <after/results.jsonl>

Prints replacement-timeline correctness, first-open medians per shape and
mode, Chicago warm-reopen medians per cache variant, metadata bytes, and
result parity (ordered and membership digests) within and across runs.
"""

import collections
import json
import statistics
import sys


def load(path):
    rows = [json.loads(line) for line in open(path, encoding="utf-8") if line.strip()]
    resp = [r for r in rows if r.get("Stage") == "response"]
    persisted = [r for r in rows if r.get("Stage") == "persisted"]
    return resp, persisted


def med(values):
    return statistics.median(values) if values else float("nan")


before, before_p = load(sys.argv[1])
after, after_p = load(sys.argv[2])

print("== Changed-source timelines (first measure Row Count, second Amount)")
for label, resp in (("before", before), ("after", after)):
    clean = {(r["Run"].split("/")[0], r["Measure"]): r["Result"] for r in resp if r["Run"].endswith("/clean-B")}
    for r in resp:
        timeline, step = r["Run"].split("/")[0], r["Run"].split("/")[-1]
        if timeline not in ("replace", "delayed") or step not in ("first-B", "reopen-B"):
            continue
        res, ref = r["Result"], clean[(timeline, r["Measure"])]
        ok = res["PayloadHash"] == ref["PayloadHash"] and res["MembershipHash"] == ref["MembershipHash"]
        print(f"  {label:6s} {timeline:8s} {step:9s} {r['Measure']:9s} grand={res['Grand']:>7s} leavesNotB={res['MismatchedPrefix']:4d} matchesCleanB={ok}")

print("\n== First open: median TotalMS of the first measure (3 fresh processes)")
def shape_table(resp):
    out = collections.defaultdict(list)
    for r in resp:
        parts = r["Run"].split("/")
        if len(parts) == 3 and parts[0] not in ("replace", "delayed", "disk") and r["TotalMS"] >= 0:
            out[(parts[0], parts[1])].append(r["TotalMS"])
    return out
bt, at = shape_table(before), shape_table(after)
print(f"  {'shape':10s} {'mode':6s} {'before':>8s} {'after':>8s}   raw before / after")
for key in sorted(set(bt) | set(at)):
    print(f"  {key[0]:10s} {key[1]:6s} {med(bt[key]):8.0f} {med(at[key]):8.0f}   {bt[key]} / {at[key]}")

print("\n== Chicago 120k warm reopen (cache variants of one source), medians")
def disk_table(resp):
    out = collections.defaultdict(lambda: collections.defaultdict(list))
    for r in resp:
        parts = r["Run"].split("/")
        if parts[0] != "disk" or len(parts) != 3:
            continue
        variant = parts[1]
        if r["Measure"] == "Row Count":
            out[variant]["fields"].append(r["FieldsMS"])
            out[variant]["first"].append(r["TotalMS"])
        else:
            out[variant]["second_exec"].append(r["ExecuteMS"])
    return out
bd, ad = disk_table(before), disk_table(after)
for variant in ("original", "compact", "one-field", "header"):
    b, a = bd.get(variant, {}), ad.get(variant, {})
    if not b and not a:
        continue
    print(f"  {variant:10s} discover {med(b.get('fields', [])):6.0f} -> {med(a.get('fields', [])):6.0f} ms | first pivot {med(b.get('first', [])):6.0f} -> {med(a.get('first', [])):6.0f} ms | Ward exec {med(b.get('second_exec', [])):5.0f} -> {med(a.get('second_exec', [])):5.0f} ms")
    print(f"  {'':10s} raw first pivot before={b.get('first')} after={a.get('first')}")
for label, resp in (("before", before), ("after", after)):
    seed = [r for r in resp if r["Run"] == "disk/seed" and r["Measure"] == "Row Count"]
    if seed:
        print(f"  {label} cold Chicago first pivot (sync enrichment seed): {seed[0]['TotalMS']} ms")
for label, persisted in (("before", before_p), ("after", after_p)):
    sizes = {r["Run"]: r["MetadataBytes"] for r in persisted if r["Run"].startswith("disk/")}
    if sizes:
        print(f"  {label} metadata index bytes: {sizes}")

print("\n== Result parity")
def digests(resp):
    out = collections.defaultdict(set)
    for r in resp:
        parts = r["Run"].split("/")
        if parts[0] in ("replace", "delayed"):
            continue
        out[(parts[0], r["Measure"])].add((r["Result"]["PayloadHash"], r["Result"]["MembershipHash"]))
    return out
bd2, ad2 = digests(before), digests(after)
for key in sorted(set(bd2) | set(ad2)):
    within = len(ad2.get(key, set())) == 1
    across = bd2.get(key) == ad2.get(key)
    print(f"  {key[0]:10s} {key[1]:9s} after-run variants agree={within} identical to before={across}")
