"""Control two resident engines on identical Parquet and eight threads."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import time

os.environ["POLARS_MAX_THREADS"] = "8"
import polars as pl

QUERIES = {
    "filtered-sum": """SELECT SUM("Amount") AS answer FROM sales WHERE "Region"='R03'""",
    "ranked-1000": """WITH g AS (SELECT "Bucket",SUM("Amount") AS s FROM sales GROUP BY "Bucket"), best AS (SELECT * FROM g ORDER BY s DESC NULLS LAST,"Bucket" LIMIT 1000) SELECT SUM(s) AS answer FROM best""",
    "per-parent-top-100": """WITH g AS (SELECT "Region","Bucket",SUM("Amount") AS s FROM sales GROUP BY "Region","Bucket"), r AS (SELECT *,ROW_NUMBER() OVER(PARTITION BY "Region" ORDER BY s DESC NULLS LAST,"Bucket") AS rank FROM g) SELECT SUM(s) AS answer FROM r WHERE rank<=100""",
    "grouping-sets": """WITH g AS (SELECT "Region","Units",SUM("Amount") AS s FROM sales GROUP BY GROUPING SETS((),("Region"),("Region","Units"))) SELECT SUM(s) AS answer FROM g""",
}
def main():
    parser=argparse.ArgumentParser()
    for key in ("worker","csv","parquet","output"):
        parser.add_argument("--"+key,required=True,type=Path)
    args=parser.parse_args()
    if pl.__version__ != "2.2.0" or pl.thread_pool_size()!=8:
        raise RuntimeError("Expected Polars 2.2.0, eight threads")
    with subprocess.Popen([str(args.worker),str(args.csv),str(args.parquet)],stdin=subprocess.PIPE,stdout=subprocess.PIPE,text=True) as proc:
        try:
            if proc.stdout.readline().strip()!="ready":
                raise RuntimeError("DuckDB worker failed during initialization")
            ctx=pl.SQLContext(sales=pl.scan_parquet(args.parquet))
            out=[]
            for n in range(6):
                names=list(QUERIES)
                names=names[n%len(names):]+names[:n%len(names)]
                for i,name in enumerate(names):
                    sql=QUERIES[name]
                    pair={}
                    engines=["duckdb","polars"] if (n+i)%2 else ["polars","duckdb"]
                    for engine in engines:
                        if engine=="duckdb":
                            proc.stdin.write(sql+"\n")
                            proc.stdin.flush()
                            entry=json.loads(proc.stdout.readline())
                            ms,value=entry["MS"],entry["Value"]
                        else:
                            start=time.perf_counter()
                            v=ctx.execute(sql).collect().item()
                            ms=(time.perf_counter()-start)*1000
                            value=str(v)
                        pair[engine]=value
                        if n:
                            out.append({"round":n,"case":name,"engine":engine,"ms":ms,"answer":value})
                    if pair["duckdb"]!=pair["polars"]:
                        raise RuntimeError((name,pair))
            args.output.write_text(json.dumps(out,indent=2),encoding="utf-8")
        finally:
            proc.stdin.close()
        if proc.wait()!=0: raise RuntimeError("DuckDB worker failed")
if __name__=="__main__":
    main()
