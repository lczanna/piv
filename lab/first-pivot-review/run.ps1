param(
    [Parameter(Mandatory=$true)][string]$RunRoot,
    [string]$ChicagoCsv
)
$ErrorActionPreference='Stop'
$repo=(Get-Item .).FullName
if (!(Test-Path -LiteralPath (Join-Path $repo 'go.mod'))) { throw 'Run from the Piv repository root.' }
if (Test-Path -LiteralPath $RunRoot) { throw 'Choose a new empty run directory name.' }
[void](New-Item -ItemType Directory -Path $RunRoot)
$RunRoot=(Get-Item -LiteralPath $RunRoot).FullName
$env:GOCACHE=Join-Path $repo '.tmp_go_cache_release'
$env:GOTMPDIR=Join-Path $repo '.tmp_go_tmp_release'
[void](New-Item -ItemType Directory -Force $env:GOCACHE,$env:GOTMPDIR)
$env:TEMP=$env:GOTMPDIR
$env:TMP=$env:GOTMPDIR
# Copy into the module for Go's internal package visibility when this kit is elsewhere.
$build=Join-Path $env:GOTMPDIR ('first-pivot-probe-'+[guid]::NewGuid().ToString('N'))
[void](New-Item -ItemType Directory -Path $build)
$goFile=Join-Path $build 'probe.go'
Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'probe.go') -Destination $goFile
$exe=Join-Path $RunRoot 'probe.exe'
go build -buildvcs=false -tags duckdb -o $exe $goFile
if ($LASTEXITCODE) { throw 'Failed to build probe.' }
$env:PIV_EXECUTE_CACHE_SIZE='0'
$env:PIV_EXECUTE_CACHE_PIN_BASE='0'
$env:PIV_EXECUTE_PREWARM_ENABLED='0'
$env:PIV_EXECUTE_INITIAL_PREWARM_ENABLED='0'
$env:PIV_DATA_LIMIT_VISIBLE_ROWS='1000'
$env:PIV_FILE_METADATA_DEFER='1'
$raw=Join-Path $RunRoot 'results.jsonl'
$utf8=[Text.UTF8Encoding]::new($false)

function Invoke-Probe([string[]]$Arguments) {
    $lines=@(& $exe @Arguments)
    if ($LASTEXITCODE) { throw "Probe failed for $Arguments" }
    if ($lines.Count) { [IO.File]::AppendAllLines($raw,[string[]]$lines,$utf8) }
}
function Measure-Case($Label,$File,$Cache,$Mode,$Prefix,$Field='Bucket',$Measures='Row Count,Amount') {
    $env:PIV_FILE_METADATA_DEFER_MIN_ROWS=if ($Mode -eq 'sync') {'250000'} else {'1'}
    # Single-token -prefix=: Windows PowerShell 5.1 drops an empty separate
    # argument, which shifted every later flag for the Chicago cases.
    $arguments=@('-input',$File,'-cache',$Cache,'-run',$Label,"-prefix=$Prefix",'-field',$Field,'-measures',$Measures)
    if ($Label -like 'disk/*' -and $Label -ne 'disk/seed') {
        Invoke-Probe ($arguments + '-wait=false')
        $size=(Get-ChildItem -Path (Join-Path $Cache '*.metadata.json')).Length
        $record=@{Stage='persisted';Run=$Label;MetadataBytes=$size} | ConvertTo-Json -Compress
        [IO.File]::AppendAllLines($raw,[string[]]@($record),$utf8)
    } else {
        Invoke-Probe $arguments
    }
}
function New-Fixture($File,$Rows,$Groups,$Prefix) {
    Invoke-Probe @('-op','generate','-input',$File,'-rows',"$Rows",'-groups',"$Groups",'-prefix',$Prefix)
}

# Update an already cached CSV in place. Source size and mtime both change.
$changed=Join-Path $RunRoot 'replacement\sales.csv'
$reuse=Join-Path $RunRoot 'replacement\cached'
New-Fixture $changed 50000 12500 'A-'
Measure-Case 'replace/original-A' $changed $reuse 'sync' 'A-'
New-Fixture $changed 50008 12500 'B-'
Measure-Case 'replace/first-B' $changed $reuse 'async' 'B-'
Measure-Case 'replace/reopen-B' $changed $reuse 'async' 'B-'
Measure-Case 'replace/clean-B' $changed (Join-Path $RunRoot 'replacement\reference') 'sync' 'B-'

# Force the replacement outside the Parquet timestamp tolerance to isolate ranking reuse.
$changed=Join-Path $RunRoot 'delayed\sales.csv'
$reuse=Join-Path $RunRoot 'delayed\cached'
New-Fixture $changed 50000 12500 'A-'
Measure-Case 'delayed/original-A' $changed $reuse 'sync' 'A-'
Start-Sleep -Milliseconds 1800
New-Fixture $changed 50008 12500 'B-'
Measure-Case 'delayed/first-B' $changed $reuse 'async' 'B-'
Measure-Case 'delayed/reopen-B' $changed $reuse 'async' 'B-'
Measure-Case 'delayed/clean-B' $changed (Join-Path $RunRoot 'delayed\reference') 'sync' 'B-'

# Six fresh processes per fixture, alternating order by pair. The entire OS cache is not flushed.
$shapes=@(
    @{Name='small';Rows=1000;Groups=700},
    @{Name='10k-high';Rows=10000;Groups=5000},
    @{Name='50k-low';Rows=50000;Groups=16},
    @{Name='50k-high';Rows=50000;Groups=25000}
)
foreach ($shape in $shapes) {
    $base=Join-Path $RunRoot $shape.Name
    $file=Join-Path $base 'sales.csv'
    New-Fixture $file $shape.Rows $shape.Groups 'A-'
    for ($round=1; $round -le 3; $round++) {
        $order=if($round%2){@('sync','async')}else{@('async','sync')}
        foreach ($mode in $order) {
            $label=$shape.Name+'/'+$mode+'/'+$round
            Measure-Case $label $file (Join-Path $base ($mode+$round)) $mode 'A-'
        }
    }
}

if ($ChicagoCsv) {
    $fixture=Join-Path $RunRoot 'chicago\sample.csv'
    $base=Join-Path $RunRoot 'chicago\original'
    Invoke-Probe @('-op','subset','-source',$ChicagoCsv,'-input',$fixture,'-rows','120000')
    Measure-Case 'disk/seed' $fixture $base 'sync' '' 'Case Number' 'Row Count,Ward'
    # All copies refer to the same unchanged source; only private cache layout varies.
    foreach ($mode in 'compact','one-field','header') {
        $dest=Join-Path $RunRoot ('chicago\'+$mode)
        Copy-Item -LiteralPath $base -Destination $dest -Recurse
        Invoke-Probe @('-op','variant','-cache',$dest,'-run',$mode,'-field','Case Number')
    }
    foreach($round in 1,2,3) {
        $modes=switch($round){
            1 {@('original','compact','one-field','header')}
            2 {@('one-field','header','original','compact')}
            3 {@('header','one-field','compact','original')}
        }
        foreach ($mode in $modes) {
            $dest=Join-Path $RunRoot ('chicago\'+$mode)
            Measure-Case ('disk/'+$mode+'/'+$round) $fixture $dest 'async' '' 'Case Number' 'Row Count,Ward'
        }
    }
}
Write-Output "Measurements written to $raw"
