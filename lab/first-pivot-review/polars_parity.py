"""Run with Polars 2.2.0. Compare query results to the Piv Go driver oracle."""
import argparse
import collections
import json
from pathlib import Path

import polars as pl

def scalar(value):
    if value is None:
        return None
    if isinstance(value, bool):
        return str(value).lower()
    if isinstance(value, float) and value.is_integer():
        return str(int(value))
    return str(value)

def main():
    p = argparse.ArgumentParser()
    for key in ("cases", "reference", "parquet", "csv", "output"):
        p.add_argument("--" + key, type=Path, required=True)
    a = p.parse_args()
    if pl.__version__ != "2.2.0":
        raise RuntimeError("Use Polars 2.2.0 for this baseline.")
    ref = {r["Name"]: r for r in map(json.loads, a.reference.read_text(encoding="utf-8-sig").splitlines())}
    ctx = pl.SQLContext(sales=pl.scan_parquet(a.parquet))
    output = []
    for case in json.loads(a.cases.read_text(encoding="utf-8-sig")):
        name = case["Name"]
        item = {"case": name, "origin": case["Origin"]}
        reference = ref[name]
        if reference["Error"]:
            raise RuntimeError((name, reference["Error"]))
        sql = case["SQL"].replace("__PARQUET__", str(a.parquet).replace("'", "''")).replace("__CSV__", str(a.csv).replace("'", "''"))
        try:
            frame = ctx.execute(sql).collect()
            expected = reference["Rows"] or []
            got = [[scalar(v) for v in r] for r in frame.rows()]
            item["reference_rows"], item["polars_rows"] = len(expected), len(got)
            item["same_names"] = frame.columns == reference["Columns"]
            if got == expected and item["same_names"]:
                item["result"] = "equal"
            elif collections.Counter(map(tuple, got)) == collections.Counter(map(tuple, expected)) and item["same_names"]:
                item["result"] = "order-only"
            else:
                item["result"] = "difference"
                for i, (left, right) in enumerate(zip(expected, got)):
                    if left != right:
                        j = next((j for j, (x, y) in enumerate(zip(left, right)) if x != y), 0)
                        item["example"] = {"row": i, "column": frame.columns[j], "duckdb": left[j], "polars": right[j]}
                        break
            if name == "file-source-stats":
                item["differing_columns"] = [col for i,col in enumerate(frame.columns) if expected[0][i] != got[0][i]]
        except Exception as e:
            item["result"] = "error"
            item["detail"] = str(e).splitlines()[0][:260]
        output.append(item)
    a.output.write_text(json.dumps({"polars":pl.__version__, "cases":output},indent=2),encoding="utf-8")
    for item in output:
        print(item)
if __name__ == "__main__":
    main()
