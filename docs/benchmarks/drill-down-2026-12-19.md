# Excel drill-down, 19 December 2026

## What the original trace explains

The [active CSV run](active-csv-2026-12-19.md) used Excel 16.0 build
20813 in a hidden instance. Adding Bucket under Region produced 5,019
rows with Row Count and Amount. Four passes with the table in memory
gave these medians.

| Measurement | Time |
| --- | ---: |
| Excel field change through the end of the wait | 1,185 ms |
| Main request handled by Piv, including SQL and response writing | 580 ms |
| DuckDB work inside that request | 536 ms |
| Main request outside SQL, by difference of medians | 44 ms |
| Time outside the main request, by difference of medians | 605 ms |

The 605 ms includes communication, other requests, MSOLAP and Excel
work, and the automation wait. Each pass logged 21 smaller requests
between the add-measure query and the main drill request. Their summed
server durations were 18, 25, 21 and 19 ms. Their placement relative to
the Excel timer and any overlap are unknown. Subtracting about 20 ms
leaves roughly 585 ms unattributed. This is an estimate, not a direct
measurement of Excel layout or painting.

The main response used 19 compressed blocks. Compression took 1–3 ms
and socket writes took 0–2 ms. These times are already included in Piv's
HTTP time. The original run logged timestamps at one-second resolution.

## Compressed localhost replay

The test reused Excel's drill MDX, a fixed session identifier, the
5,000,000-row synthetic CSV and the same binary XML and XPRESS
negotiation. It used a fresh loopback service and empty Piv cache per
pass and waited for the in-memory snapshot. Result caching, depth-count
caching and predictive prewarming were disabled. The three variants
rotated first position across six rounds. Medians include the entire
response read by a local HTTP client in the last timing column.

| Variant | Rows | SQL | Main HTTP request | Client round trip | Response bytes |
| --- | ---: | ---: | ---: | ---: | ---: |
| Previous executable | 5,019 | 490.5 ms | 546.0 ms | 558.5 ms | 121,136 |
| New executable | 5,019 | 199.5 ms | 237.5 ms | 252.7 ms | 121,136 |
| New executable, smaller preview | 1,015 | 179.0 ms | 191.0 ms | 202.8 ms | 26,963 |

At the same row count the median round trip fell **55%**. All twelve
full-size compressed responses matched byte for byte. Subtracting SQL
from the server medians puts the remaining server work at about 56 ms
before and 38 ms after. The smaller preview cut bytes by 78% relative
to the full preview and explicitly changes the number of displayed
items. Both preview sizes returned the full count of 5,000,000 and an
Amount total of 465,000,031. The replay does not measure Excel.

| Round | Previous round trip | New round trip | Smaller preview |
| ---: | ---: | ---: | ---: |
| 1 | 588.8 ms | 234.6 ms | 202.9 ms |
| 2 | 617.1 ms | 271.5 ms | 215.5 ms |
| 3 | 524.3 ms | 221.4 ms | 206.2 ms |
| 4 | 515.0 ms | 275.9 ms | 190.9 ms |
| 5 | 572.0 ms | 250.7 ms | 202.7 ms |
| 6 | 544.9 ms | 254.7 ms | 198.6 ms |

## What changed

The old query grouped Region and Bucket to count 2.6 million distinct
pairs, then grouped them again to rank each region's children. When
all parents are visible and the measures are additive, Piv now counts
and ranks in one pass over the grouped pairs. DuckDB selects a bounded
list for each parent. It includes the first hidden key for Others and
uses the original measure order, null placement and child tie-breaker.
Only the selected lists need row numbers. Piv also reuses measure maps,
avoids copying unused leaf keys and converts values to strings on demand.
Unsupported cases keep the previous query path.

**Settings → Drill-down preview** controls the shared child budget per
level. The default remains 5,000. On this data, 13 parents receive 384
visible items each, plus 13 subtotals, 13 Others entries and a grand
total. Choosing 1,000 gives 76 items per parent with the same additional
entries. Quit Piv and reopen the file to apply the choice. Full data
continues to bypass the preview.

## Reproduce and check attribution

From the repository root in PowerShell, run the engine comparison on a
machine eligible for in-memory CSV staging.

```powershell
$env:PIV_BENCH_DRILL = "1"
go test -buildvcs=false -tags duckdb -count=1 -run '^TestDrillPreview' -v ./internal/filecube
```

For a desktop comparison, run the following with Excel and MSOLAP
installed and the DuckDB-enabled drill build available. Each round
rotates the original SQL, the new SQL at the same size and the new SQL
with a smaller preview. Use `-ServerExe` to select a different build.
Add `-ServiceOnly` to check shapes, filters and totals without Excel.

```powershell
& .\lab\first-pivot-review\run-excel-active.ps1 -Drill -Pairs 3
```

Pass the printed run directory to
`uv run --no-project --python 3.12 python lab/first-pivot-review/analyze_drill.py`.
The analyzer joins the logged HTTP intervals with the Excel action and
counts overlapping requests once. The before and after times exclude
Piv request handling. The wait is part of the action, so adding it
again would double count. The trace cannot split MSOLAP internals from
Excel layout work or measure painting in a visible workbook.
