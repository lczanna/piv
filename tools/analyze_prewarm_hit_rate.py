"""
Analyze predictive prewarm candidate hit-rate over XMLA replay fixture sequences.

The analysis mirrors Go execute handler candidate generation:
  - Skip statements containing DRILLDOWNLEVEL / DRILLDOWNMEMBER.
  - Generate a speculative candidate by replacing the first ".Members" with
    ".Children" (case-sensitive), and similarly for uppercase ".MEMBERS".

By default, a hit is counted if any candidate from statement N appears within
the next `--lookahead` execute statements in fixture order.
"""

from __future__ import annotations

import argparse
import json
import re
import xml.etree.ElementTree as ET
from dataclasses import dataclass
from pathlib import Path


XMLA_NS = "urn:schemas-microsoft-com:xml-analysis"
SOAP_NS = "http://schemas.xmlsoap.org/soap/envelope/"
NS = {"soap": SOAP_NS, "xmla": XMLA_NS}
WHITESPACE_RE = re.compile(r"\s+")
ALL_MEMBERS_SELECT_RE = re.compile(
    r"(?is)SELECT\s+\{ADDCALCULATEDMEMBERS\(\{\[([^\]]+)\]\.\[([^\]]+)\]\.\[(?:\(ALL\)|ALL)\]\.MEMBERS\}\)\}"
)
FROM_CUBE_RE = re.compile(r"(?is)\bFROM\s+\[([^\]]+)\]")


@dataclass(frozen=True)
class ExecuteFixture:
    name: str
    statement: str


def _normalize_statement(statement: str) -> str:
    return WHITESPACE_RE.sub(" ", statement).strip()


def predictive_prewarm_candidates(statement: str) -> list[str]:
    statement = statement.strip()
    if not statement:
        return []
    upper = statement.upper()
    if "DRILLDOWNLEVEL(" in upper or "DRILLDOWNMEMBER(" in upper:
        return []

    candidates: list[str] = []
    if ".Members" in statement:
        candidates.append(statement.replace(".Members", ".Children", 1))
    if ".MEMBERS" in upper:
        candidates.append(upper.replace(".MEMBERS", ".CHILDREN", 1))
    member_probe = derive_all_members_cchildren_probe(statement)
    if member_probe:
        candidates.append(member_probe)

    deduped: list[str] = []
    seen: set[str] = set()
    for candidate in candidates:
        candidate = normalize_all_member_children(candidate)
        candidate = candidate.strip()
        if not candidate or candidate == statement:
            continue
        if candidate in seen:
            continue
        seen.add(candidate)
        deduped.append(candidate)
    return deduped


def normalize_all_member_children(statement: str) -> str:
    statement = statement.replace("[(All)].Children", "[All].Children", 1)
    statement = statement.replace("[(ALL)].CHILDREN", "[ALL].CHILDREN", 1)
    return statement


def derive_all_members_cchildren_probe(statement: str) -> str:
    match = ALL_MEMBERS_SELECT_RE.search(statement)
    if not match:
        return ""
    dimension = match.group(1).strip()
    hierarchy = match.group(2).strip()
    if not dimension or not hierarchy:
        return ""
    cube_match = FROM_CUBE_RE.search(statement)
    if not cube_match:
        return ""
    cube = cube_match.group(1).strip()
    if not cube:
        return ""
    return (
        f"WITH MEMBER [Measures].cChildren As 'AddCalculatedMembers([{dimension}].[{hierarchy}].currentmember.children).count' "
        f"Set FilteredMembers As '{{[{dimension}].[{hierarchy}].[All]}}' "
        "Select {[Measures].cChildren} on ROWS, "
        f"Hierarchize(Generate(FilteredMembers, Ascendants([{dimension}].[{hierarchy}].currentmember))) "
        "DIMENSION PROPERTIES PARENT_UNIQUE_NAME, MEMBER_TYPE ON COLUMNS "
        f"FROM [{cube}]"
    )


def extract_execute_fixtures(fixture_dir: Path) -> list[ExecuteFixture]:
    fixtures: list[ExecuteFixture] = []
    for fixture in sorted(fixture_dir.glob("*.xml")):
        try:
            root = ET.fromstring(fixture.read_text(encoding="utf-8"))
        except Exception:
            continue
        execute = root.find(".//xmla:Execute", NS)
        if execute is None:
            continue
        statement = execute.findtext("./xmla:Command/xmla:Statement", default="", namespaces=NS)
        statement = statement.strip()
        if not statement:
            continue
        fixtures.append(ExecuteFixture(name=fixture.name, statement=statement))
    return fixtures


def analyze_hit_rate(fixtures: list[ExecuteFixture], lookahead: int) -> dict[str, object]:
    if lookahead < 1:
        raise ValueError("lookahead must be >= 1")

    normalized = [_normalize_statement(f.statement) for f in fixtures]
    total = len(fixtures)
    opportunities = 0
    hits = 0
    misses: list[dict[str, object]] = []

    for idx, fixture in enumerate(fixtures):
        candidates = predictive_prewarm_candidates(fixture.statement)
        if not candidates:
            continue
        opportunities += 1
        candidate_norm = {_normalize_statement(candidate) for candidate in candidates}
        hit = False
        for offset in range(1, lookahead + 1):
            j = idx + offset
            if j >= total:
                break
            if normalized[j] in candidate_norm:
                hit = True
                break
        if hit:
            hits += 1
            continue
        misses.append(
            {
                "fixture": fixture.name,
                "candidates": candidates,
            }
        )

    return {
        "total_execute_fixtures": total,
        "lookahead": lookahead,
        "opportunities": opportunities,
        "hits": hits,
        "hit_rate_opportunities": (hits / opportunities) if opportunities else 0.0,
        "hit_rate_total": (hits / total) if total else 0.0,
        "sample_misses": misses[:10],
    }


def main() -> None:
    parser = argparse.ArgumentParser(description="Analyze predictive prewarm candidate hit-rate from replay fixtures.")
    parser.add_argument("--fixture-dir", default="testdata/replay_profiler_all")
    parser.add_argument("--lookahead", type=int, default=1)
    parser.add_argument("--output", default="")
    args = parser.parse_args()

    fixture_dir = Path(args.fixture_dir)
    fixtures = extract_execute_fixtures(fixture_dir)
    report = analyze_hit_rate(fixtures, args.lookahead)
    report["fixture_dir"] = str(fixture_dir)

    out = json.dumps(report, indent=2)
    if args.output:
        out_path = Path(args.output)
        out_path.parent.mkdir(parents=True, exist_ok=True)
        out_path.write_text(out + "\n", encoding="utf-8")
        print(f"prewarm hit-rate report written: {out_path}")
    print(out)


if __name__ == "__main__":
    main()
