param(
    [string]$ServerExe = "var\benchmarks\workbook-desktop\piv-bench.exe"
)
$ErrorActionPreference = "Stop"
$root = (Get-Item (Join-Path $PSScriptRoot "..\..")).FullName
Push-Location $root
$previousCap = $env:PIV_DATA_LIMIT_VISIBLE_COLUMNS
try {
    $exe = (Get-Item $ServerExe).FullName
    $out = Join-Path $root ("var\benchmarks\workbook-desktop\run-" + (Get-Date -Format "yyyyMMdd-HHmmss"))
    $null = New-Item -ItemType Directory -Path $out
    $uv = (Get-Command uv.exe).Source
    $chicago = (Get-Item "var\benchmarks\first-pivot-after\chicago\sample.csv").FullName
    $small = Join-Path $out "review.csv"
    $data = @("Bucket,Amount")
    $data += @(1..1500 | ForEach-Object { "id$_,$_" })
    [IO.File]::WriteAllLines($small, $data, [Text.UTF8Encoding]::new($false))
    function Invoke-PivRefresh($name, $inputFile, $cube, $fields, $extraArgs) {
        $cmdArgs = @("run","--python","3.11","--extra","dev","python","tools\benchmark_excel_refresh.py",
            "--server-exe",$exe,"--csv",$inputFile,"--cube",$cube,"--row-fields",$fields,
            "--enable-response-sx","1","--enable-response-xpress","1","--binary-all","1",
            "--log-transport-headers","1","--warmups","0","--passes","2",
            "--server-log",(Join-Path $out "$name.log"),"--output-json",(Join-Path $out "$name.json")) + $extraArgs
        & $uv @cmdArgs
        if ($LASTEXITCODE -ne 0) { throw "$name failed. Outputs are in $out" }
        $result = Get-Content (Join-Path $out "$name.json") -Raw | ConvertFrom-Json
        $result.records | Select-Object pass_index, excel_total_ms, validation_ms, table_rows, table_cols
        return
    }
    $env:PIV_DATA_LIMIT_VISIBLE_COLUMNS = ""
    Invoke-PivRefresh "wide-default" $chicago "Sample" "Arrest" @("--column-fields","Case Number")
    $env:PIV_DATA_LIMIT_VISIBLE_COLUMNS = "250"
    Invoke-PivRefresh "wide-250" $chicago "Sample" "Arrest" @("--column-fields","Case Number")
    Invoke-PivRefresh "full" $small "Review" "Bucket" @("--filter-fields","Data Limit","--filter-selections","Data Limit=Full data")
    $full = Get-Content (Join-Path $out "full.json") -Raw | ConvertFrom-Json
    if (@($full.records | Where-Object { $_.body_rows -lt 1500 }).Count -gt 0) { throw "Full data omitted fixture members. See $out" }
    Write-Host "Excel results saved in $out"
} finally {
    $env:PIV_DATA_LIMIT_VISIBLE_COLUMNS = $previousCap
    Pop-Location
}
