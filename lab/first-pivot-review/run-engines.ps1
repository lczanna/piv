param(
    [Parameter(Mandatory=$true)][string]$RunRoot,
    [string]$Python='3.12',
    [switch]$UseInstalledPolars
)
$ErrorActionPreference='Stop'
$repo=(Get-Item .).FullName
$RunRoot=(Get-Item -LiteralPath $RunRoot).FullName
$exe=Join-Path $RunRoot 'probe.exe'
if(!(Test-Path -LiteralPath $exe)){throw 'Run run.ps1 first. Point RunRoot at its output.'}
$env:GOCACHE=Join-Path $repo '.tmp_go_cache_release'
$env:GOTMPDIR=Join-Path $repo '.tmp_go_tmp_release'
[void](New-Item -ItemType Directory -Force $env:GOCACHE,$env:GOTMPDIR)
$env:TEMP=$env:GOTMPDIR
$env:TMP=$env:GOTMPDIR
$build=Join-Path $env:GOTMPDIR ('engine-probe-'+[guid]::NewGuid().ToString('N'))
[void](New-Item -ItemType Directory -Path $build)
$out=Join-Path $RunRoot ('engine-'+[guid]::NewGuid().ToString('N'))
[void](New-Item -ItemType Directory -Path $out)
foreach($name in 'oracle','latency_worker'){
    $src=Join-Path $build ($name+'.go')
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot ($name+'.go')) -Destination $src
    go build -buildvcs=false -tags duckdb -o (Join-Path $out ($name+'.exe')) $src
    if($LASTEXITCODE){throw "Could not build $name"}
}
$cases=Join-Path $PSScriptRoot 'engine_cases.json'
$pq=(Get-ChildItem -Path (Join-Path $RunRoot '10k-high\sync1\*.parquet')).FullName
$csv=Join-Path $RunRoot '10k-high\sales.csv'
$ref=Join-Path $out 'oracle.jsonl'
$res=@(& (Join-Path $out 'oracle.exe') $cases $pq $csv)
if($LASTEXITCODE){throw 'DuckDB reference queries failed.'}
[IO.File]::WriteAllLines($ref,[string[]]$res,[Text.UTF8Encoding]::new($false))
$uvArgs=@('run','--no-project','--python',$Python)
if (!$UseInstalledPolars){$uvArgs+=@('--with','polars==2.2.0')}
& uv @uvArgs python (Join-Path $PSScriptRoot 'polars_parity.py') --cases $cases --parquet $pq --csv $csv --reference $ref --output (Join-Path $out 'polars-results.json')
if($LASTEXITCODE){throw 'Polars comparison failed.'}
$timingData=Join-Path $out 'sales.csv'
& $exe -op generate -input $timingData -rows 1000000 -groups 250000 -prefix A-
if($LASTEXITCODE){throw 'Could not generate timing input.'}
& uv @uvArgs python (Join-Path $PSScriptRoot 'engine_latency.py') --worker (Join-Path $out 'latency_worker.exe') --csv $timingData --parquet (Join-Path $out 'sales.parquet') --output (Join-Path $out 'engine-latency.json')
if($LASTEXITCODE){throw 'Engine workload, parity check or timing failed.'}
Write-Output "Engine results saved in $out"