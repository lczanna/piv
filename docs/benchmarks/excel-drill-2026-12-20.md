# Where Excel drill-down spends time

On 20 December 2026, Excel 16.0 build 20813 completed three rotating
rounds of the [drill benchmark](drill-down-2026-12-19.md). The optimized
query saved **400 ms (38%)** at the same 5,019 rows. The smaller preview
saved **another 182 ms (28%)**. Both comparisons held in all three rounds.

| Variant | Round 1 | Round 2 | Round 3 | Median drill | Median SQL | Median refresh |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Original query, 5,019 rows | 1,320.1 | 1,057.9 | 1,011.0 | 1,057.9 | 440 | 930.5 |
| Optimized, 5,019 rows | 894.5 | 625.4 | 657.6 | 657.6 | 177 | 495.0 |
| Optimized, 1,015 rows | 556.7 | 444.6 | 476.0 | 476.0 | 177 | 396.0 |

Times are in milliseconds. The run identifier is `run-20261220-110232-256`.
The fixture had 5 million source rows and 2.6 million Region/Bucket pairs.
Each case used a fresh workbook and service, an in-memory table and
disabled result caches and predictive prewarming. Adding Bucket below
Region and refreshing each returned two measures with totals 5,000,000
and 465,000,031. All nine region checks found all 13 members.
The earlier 1,185 ms result came from a different run. This comparison
uses the control measured alongside the new query.

## One drill from start to finish

Round 3 was the middle optimized run by duration. The three intervals
below add up to its actual elapsed time.

| Interval | Time | What the trace shows |
| --- | ---: | --- |
| Field change to main request | 272.7 ms | 20 preliminary requests, 46.0 ms in Piv and 226.7 ms outside Piv |
| Main request | 202.1 ms | 170 ms SQL, 10.1 ms other handling, 22 ms writing the result |
| End of main response to completion | 182.8 ms | 154.6 ms to the final small request, 0.6 ms serving it and 27.6 ms to finish |
| **Total** | **657.6 ms** | Includes the 1.8 ms wait for outstanding queries |

The 22 ms write included 19 ms encoding or buffering, 2 ms compression
and 1 ms socket time. The sum outside all measured HTTP handling was
409 ms. This includes Excel, MSOLAP, connection handling and automation.
Excel was hidden. The trace cannot separate client decoding from layout,
measure visible painting or establish why the client waited.

## What repeats

These are independent medians of individual measurements. They need
not sum to the median elapsed time.

| Measurement | Original | Optimized | Smaller preview |
| --- | ---: | ---: | ---: |
| Field change to main request | 228.2 ms | 222.8 ms | 226.0 ms |
| Two gaps before schema requests combined (included above) | 114.7 ms | 119.4 ms | 129.9 ms |
| Main request including SQL | 467.2 ms | 205.9 ms | 186.6 ms |
| Compressed response | 121,173 B | 121,174 B | 26,997 B |
| End of main response to completion | 315.6 ms | 197.8 ms | 64.2 ms |

Every drill made 22 requests. Twice, a `DISCOVER_PROPERTIES` response
was followed by a gap before `DISCOVER_SCHEMA_ROWSETS` arrived. The
119.4 ms is time **between** requests. Serving schema rows faster
cannot directly recover that time. Refreshing the optimized layout made
10 requests, with one such gap, and reached the main query in 107.5 ms.
Refreshing an existing layout and adding a field are different operations.

The compact preview reduces visible children per region from 384 to 76
and keeps the remainder in Others. It shortened the time after the main
response by 134 ms while median SQL stayed at 177 ms. The two 5,019-row
variants also had different times after their responses despite similar
payloads. With three rounds, the data do not support attributing all the
full-size improvement to SQL or all post-response time to layout.

## Connection reuse in a local client

Piv explicitly closes binary HTTP responses in `internal/server/server.go`.
An isolated Go build tested reusing the connection and optionally sending
small buffered replies with a known content length and no early flush.
The installed app and the default preview are unchanged.

| Local client, 20 preliminary calls | Median elapsed | TCP connections |
| --- | ---: | ---: |
| Current binary response handling | 151.4 ms | 18 |
| Connection reuse | 19.5 ms | 1 |
| Reuse plus buffered small replies | 15.2 ms | 1 |

This was a Python loopback client with a reconstructed sequence of
request types and simplified SOAP requests. It omitted Excel's pauses.
Each variant had 27 timed sequences across three fresh services, with
two warmups per service. The response bodies matched byte for byte
across variants for the same session. A separate pass with client ports
logged confirmed the connection counts. The isolated service test also
validated full and filtered totals, the 5,019-row result and the region list.
Do not subtract these local-client savings from the Excel timings.

## Desktop connection test

In `run-20261220-112404-887`, **Excel used a new TCP connection for
every request**. All nine drills had 22 distinct client ports for 22
requests. Both gaps appeared even when Piv allowed reuse and returned
buffered metadata with a content length. The experiment shows that
allowing reuse on the server alone did not solve the problem. It cannot
establish how Excel would behave if it actually reused a socket.

| Server behavior | Ports for 20 preliminary calls | Gap 1 | Gap 2 | Combined gaps |
| --- | ---: | ---: | ---: | ---: |
| Close | 20 | 63.7 ms | 46.4 ms | 114.3 ms |
| Allow reuse | 20 | 59.4 ms | 51.0 ms | 111.0 ms |
| Allow reuse and buffer | 20 | 58.6 ms | 52.5 ms | 115.8 ms |

Each column is the median of three trials. The last column takes the
median after summing the gaps within each trial. Across all nine, the
two schema requests themselves took medians of just 1.8 and 1.3 ms.
The gaps were between the property response and the schema request.
The logs do not identify the cause inside the provider or client.

The script reported three storage mismatches after the timed work.
The service used Parquet in round 1 reuse, round 2 buffered and round 3
close. The logs do not say which retention check caused the fallback.
All nine drills and all nine refreshes had 5,019 rows, two measures
and correct totals. All nine member checks passed. Use all nine for
the pre-query observations above and avoid ranking elapsed times across
these mixed storage modes.

Across the six in-memory drills the **mean** was 808.5 ms, with 228.9 ms
before the main request, 315.9 ms handling it (264.0 ms SQL) and 263.8 ms
after it. Components are rounded. A future drill comparison defaults to
a 512 MiB retention allowance and logs the actual storage decision.
Use `-DrillActiveMB 256` to reproduce the original budget. The app's
default and the separate memory-versus-Parquet test remain unchanged.

## Initial experiments

- **Start work earlier if the field is known.** In the nine Excel
  drills, `MDSCHEMA_PROPERTIES` arrived a median 102.9 ms before the
  main request. The first pause had already happened. Inspect a synthetic
  trace for the selected hierarchy in the restrictions. If it is
  unambiguous, start one cancellable query and let the matching request
  join it. Require the same source generation, axes, filters, measures,
  ordering and limits. The 103 ms is potential overlap, not measured savings.
- **Check actual cache hits.** Excel sent identical drill and refresh MDX.
  The desktop test intentionally disabled result caches. With the drill
  build and the same MDX over local HTTP, median repeat time in fresh
  sessions was 307.5 ms with the response cache off and 15.5 ms with it
  on. Server handling went from 304.4 to 3.0 ms. Three services per setting
  each ran three fresh-session repeats after the first query. The fixed
  session responses matched across runs. The cache is already enabled by
  default. The test excludes Excel, and it does not speed up an unseen query.
- **Encode frequently grouped fields selectively.** A separate test
  used the captured child query and Piv's Go DuckDB driver with 32 threads.
  Ten rotating rounds returned identical keys, values, ranks and counts
  for all 5,005 selected and boundary rows. Median query time was 193 ms
  with text, 182 ms with reversed grouping keys, 173 ms with only Region
  encoded and 159 ms with both fields encoded as sorted enums. Preparing
  both dictionaries and the encoded copy cost about 310 ms in this test.
  The earlier six-round comparison cost 400 ms to prepare and saved 57 ms
  per query. Reuse across several different queries would be necessary.
  A 137 ms variant packed count and key into one integer. Its assumptions
  about size, ordering and nulls are specific to this fixture.

## Field hints, dictionaries and repeat requests

The follow-up build keeps the 5,000-tuple budget. It can use the last
single-row-field plan and a schema request identifying one more field to
start work early. The real request must match the source generation,
parent SQL, child SQL and preview size. Generic or conflicting hints are
ignored. A recently cached layout can skip speculation altogether.

The following figures are **local HTTP replay times** for the main
drill request. The test replayed captured Region and Region/Bucket MDX
against the in-memory five-million-row file. It supplied a synthetic
`[Sales].[Bucket].[Bucket]` level restriction 103 ms before the main
request in every mode. The timer excludes that lead time, other Excel
requests and worksheet work. Starting a query early overlaps the lead
time with SQL. The original Excel trace did not record the restrictions.

| Configuration | First drill | Drills 3–5 | Repeat in a fresh session |
| --- | ---: | ---: | ---: |
| Control | 313 ms | 314 ms | 274 ms |
| Field hint | 220 ms | 181 ms | 303 ms |
| Dictionary | 352 ms | 259 ms | 296 ms |
| Field hint and dictionary | 239 ms | 167 ms | 265 ms |
| Both with response and staged query caches | 257 ms | 18 ms | 14 ms |

Three rotating rounds each used a fresh service per configuration.
The first and last columns have three observations per mode. The middle
column has nine. The fresh-session repeat had no hint. The five fixed-session
responses in each run matched byte for byte across all 15 services.
All 15 repeats in the cache-enabled runs hit the existing response cache,
including three session changes. Those hits took a median 18.2 ms on the
client and 2.3 ms in Piv. They triggered no extra scans or projections.

With result caches off, the dictionary cases waited for the background
build between requests two and three. The median build took 439 ms.
The 55 ms difference between the control and dictionary medians on
drills 3–5 would take roughly eight additional scans to repay in elapsed
work. Results vary, particularly on the fresh-session repeat. Use the
dictionary for repeated expensive grouping of the same two text keys.
Exact repeats benefit more from the response cache.

## What Excel actually used

Runs `run-20261220-122649-852` and `run-20261220-134007-966` each
completed three rotating rounds with Excel 16.0. All 18 cases used memory
and kept 5,019 rows. Every first drill with prediction enabled joined
early work. Every eligible repeat hit the response cache. The following
medians combine both runs, six observations per configuration and action.

| Configuration | Drill | Immediate refresh | Second refresh |
| --- | ---: | ---: | ---: |
| Control | 821 ms | 766 ms | 699 ms |
| Prediction and dictionary, caches off | 644 ms | 761 ms | 594 ms |
| Prediction and dictionary, caches on | 678 ms | 327 ms | 357 ms |

The dictionary only applied to the second uncached refresh. The SQL
medians for control and dictionary were 210 and 206 ms in the first run,
282 and 186 ms in the second. With the normal caches on, the repeat
scans disappeared. Given the varying benefit and cost to build, the
dictionary is now opt-in. Prediction and result caching stay enabled.

Across the six cache-enabled drills, the two gaps together took a median
89 ms. The time from the end of the main response to Excel completion
was 236 ms. On immediate refresh that latter interval was 214 ms. The
analyzer splits it at the next HTTP request and the final HTTP response.
These intervals include provider, application and automation work. The
trace alone cannot attribute all of them to worksheet layout.

## Smaller responses and Excel setup

The opt-in [normalized tuple representation](https://learn.microsoft.com/en-us/openspecs/sql_server_protocols/ms-ssas/57e96001-65f2-4b60-be36-4b4f54c3ffd5)
stores each recurring member once per hierarchy. On the same drill,
14 Region and 423 Bucket records covered all 5,019 row positions.
Decoding two captured SX+XPRESS bodies and expanding the references
gave identical member names, captions, levels, display flags, other axes,
metadata and all 10,038 cells including their ordinals.

| Response | Standard | Normalized |
| --- | ---: | ---: |
| Binary XML before compression | 1,214,342 B | 455,128 B |
| Compressed body | 121,173 B | 89,658 B |
| Local provider query open, median | 45.7 ms | 38.3 ms |
| Response end to first count read, median | 41.2 ms | 34.1 ms |

For the provider timing probe, an isolated test build directed the
ADOMD drill's Multidimensional request to the Native response writer.
The shipped service preserves the requested format. The probe opened
fresh MSOLAP connections on loopback, alternated Optimize Response 8
and 9, warmed each response once and measured 30 cached pairs. Query
open includes HTTP handling and excludes opening the connection and
reading the first cell. The normalized form won 26 pairs. Only the
first count was checked by the provider. Full cell and axis equality
was checked separately on decoded responses.

With a separate direct ADODB probe against the normal service, the
delay between the property response and the schema request was about
2 ms when the client called OpenSchema immediately on a warm connection.
An intentional 55 ms delay at the caller made this gap roughly 65–70 ms.
This establishes that client work between calls is visible in that
interval. It cannot identify what Excel does during either pause.

## Excel connection and formatting test

In `run-20261220-135640-946`, Excel 16.0 ran three rotating rounds
of five cases. The previous query optimizations were active, with the
DuckDB dictionary off. Each case used a new workbook and service.
All 15 final 5,020 by 3 report grids matched, including headings, row
labels and totals. All 45 timed drills and refreshes returned 5,019 rows
of two values and the expected totals. Times below are independent
medians in milliseconds.

| Case | Add measure | Drill | Before query | Main request | After response | Refresh | Second refresh |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Standard | 192 | 713 | 263 | 204 | 247 | 346 | 324 |
| Keep connection | 109 | 675 | 33 | 316 | 290 | 237 | 239 |
| Disable automatic and preserved formatting | 178 | 621 | 243 | 195 | 157 | 301 | 326 |
| Normalized tuples | 184 | 611 | 249 | 182 | 234 | 328 | 305 |
| Combined | 89 | 544 | 31 | 292 | 224 | 172 | 203 |

The three middle columns break down drill-down. Keeping the Excel
connection open removed both schema gaps in all six applicable cases.
Each drill made seven requests, down from 22. The gaps took a combined
median 105 ms in the standard case. The shorter setup also reduced
prediction lead time from 156 to 16 ms. More SQL then ran while the main
request was waiting. Adding the reduction in setup time to the previous
prediction gain would double count some of the benefit.

Time after the main response fell from 247 to 224 ms for drill-down,
215 to 154 ms for immediate refresh and 223 to 173 ms for second refresh.
The combined case finished faster than the standard case for every one
of these actions in all three rounds. The trial also shows variability.
The formatting-only arm had the lowest post-drill median, and no single
setting was the fastest throughout. A Go test run overlapped the start
of round one. Restricting the comparison to rounds two and three gives
mean drill times of 704 and 515 ms and refresh times of 340 and 176 ms.

The Windows launcher offers **Connected** and **Fast** as opt-in settings
for new PivotTables. Fast applies the combined case, which may reset
custom formatting on refresh. Connected leaves that formatting behavior
unchanged. The trial measured the settings in hidden Excel workbooks.
It did not time startup from the context menu, screen painting or
reopening a saved workbook.

## Reproduce the analysis

From the repository root, point the analyzer at a completed desktop run.

```powershell
uv run --no-project --python 3.12 python lab/first-pivot-review/analyze_drill.py var/benchmarks/active-desktop/run-20261220-110232-256
uv run --no-project --python 3.12 python lab/first-pivot-review/analyze_drill.py --transport-only var/benchmarks/drill-connections/run-20261220-112404-887
```

The three consecutive elapsed intervals are `to_query`, `main_http` and
`from_response`. The fields `before` and `after` exclude all HTTP handling.
The `schema_gap_ms` field is part of `before`. When the experiment logs
client endpoints, `pre_connections` counts unique endpoints before the
main request. Small differences reflect rounding and clock resolution.

To compare the new paths in desktop Excel, run the following from the
repository root with the build in `var/dist/drill-fast`. Pass the output
directory printed by the script to `analyze_drill.py` as above.

```powershell
& .\lab\first-pivot-review\run-excel-active.ps1 -Accelerate -Pairs 3
```

Each round rotates the control, both optimizations with result caches
disabled, and both with caches enabled. The second refresh follows a
2.5-second wait outside the timed action. Check the `acceleration`
records for started and joined predictions, dictionary hits and response
cache hits. A cache hit contributes zero SQL time. A joined prediction
counts only the wait remaining on the foreground request. Use
`-ServiceOnly` for an XMLA correctness check without Excel.

To measure the Excel connection and formatting options, use the build in
`var/dist/drill-client` and the following command.

```powershell
& .\lab\first-pivot-review\run-excel-active.ps1 -Client -Pairs 3
```

The five cases use the same drill prediction and response caching, with
the DuckDB dictionary off. The standard case is the control. The other
cases hold the workbook connection, disable automatic and preserved
formatting in a new unsaved report, request normalized tuples, or combine
all three. Connection setup is included in the first-pivot timer.
Inspect `settings` for whether Excel accepted each change and
`acceleration.normalized` for actual normalized output. The final report
grid is compared outside the timed actions. Treat a different grid, a
failed case, or a setting that did not take effect as an invalid comparison.
The benchmark leaves the installed defaults and existing workbooks alone.

## Parent reuse and earlier drill prediction

Build the current code into `var/dist/drill-sql` and run the following
from desktop PowerShell.

```powershell
& .\lab\first-pivot-review\run-excel-active.ps1 -Sql -Pairs 3
```

The three rotating modes all use the combined Excel settings, an identical
5,019-row drill, warm response caching and no dictionary projection.
`fast` is the previous control. `parents` reuses the single-field result,
its total and the parent ordering. `ahead` adds a prediction when only one
source column remains unused. Each case has its own Piv service and cache.
Add `-ServiceOnly` to exercise the parent, drill and filters without
Excel. It compares the entire XML axes and cell data and checks which
cases actually reused the parent and joined the prediction.

The analyzer checks the final workbook grids and the actual code paths.
Compare `add_plus_drill` to capture any cost moved to the previous action.
`prediction_sql` measures work done by the background query, `lead` measures
its head start and `prediction_wait` measures how long the drill still waits.
The three values overlap. The foreground SQL figure includes this wait.

### Local HTTP replay on 20 December

The replay sent the captured Excel parent and child MDX over loopback
with normalized axes, compression, the in-memory CSV and no dictionary.
Three rounds per delay rotated all modes, using a new service for each
case. Each replay sent a schema hint near the end of the delay.
The table reports independent medians in ms. The time between requests
is excluded from the sum of the two actions. These are server response
measurements and exclude Excel rendering.

| Delay before drill | Mode | Parent | Drill | Both actions | Background SQL | Wait for SQL |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| 65 ms | Fast | 65 | 242 | 302 | 191 | 172 |
| 65 ms | Reuse parents | 41 | 218 | 260 | 180 | 162 |
| 65 ms | Reuse and predict | 50 | 154 | 203 | 185 | 104 |
| 450 ms | Fast | 64 | 229 | 293 | 191 | 148 |
| 450 ms | Reuse parents | 50 | 227 | 277 | 186 | 167 |
| 450 ms | Reuse and predict | 53 | 49 | 100 | 187 | 0 |

All parent and drill response bytes matched across modes, including the
89,658-byte drill. The preceding parent and drill together went from five
relevant queries to three. Most of the drill improvement came from
overlap. The query for 2.6 million pairs still did similar work. A
separate five-second delay check found the result still available.
Only reports with one unused field qualify for this earlier prediction.
Wider files can benefit from parent reuse and Excel's usual schema hint.

### Desktop Excel validation on 20 December

Run `run-20261220-170301-349` used Excel 16.0 build 20813 and three
rotating rounds. All nine reports matched the previous desktop grid
hash (5,020 by 3 including headers), totals and 13 region members.
All used resident data, with zero schema gaps and both refreshes cached.

| Mode | Drill 1 (ms) | Drill 2 (ms) | Drill 3 (ms) | Median drill (ms) | Median add measure + drill (ms) |
| --- | ---: | ---: | ---: | ---: | ---: |
| Fast | 996.2 | 442.5 | 438.6 | 442.5 | 541.0 |
| Reuse parents | 492.5 | 677.2 | 395.0 | 492.5 | 556.0 |
| Reuse and predict | 379.5 | 399.4 | 335.1 | 379.5 | 464.4 |

Earlier prediction won each round. The first control was unusually slow.
The other two rounds saved 43.1 and 103.5 ms on the drill. Compared
with Fast, the median head start rose from 17 to 118 ms and the wait for
the background query fell from 245 to 142 ms. Median background SQL
was similar at 261 and 265 ms. Parent reuse alone did not reliably
speed up the drill.

In the middle prediction result by duration (round 1), 38.9 ms passed
before the main request, 182.1 ms in the request and 158.5 ms after the
response. There were no further HTTP calls during that drill.
