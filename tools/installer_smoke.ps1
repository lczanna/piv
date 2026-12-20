param(
    [switch]$SkipTask,
    [switch]$SkipMenu
)

$ErrorActionPreference = "Stop"

$InstallExe = Join-Path $env:LOCALAPPDATA "Programs\Piv\piv.exe"
$Icon = Join-Path $env:LOCALAPPDATA "Piv\piv.ico"

function Test-NativeSuccess {
    param(
        [string]$FilePath,
        [string[]]$Arguments
    )
    try {
        & $FilePath @Arguments *> $null
        return $LASTEXITCODE -eq 0
    } catch {
        return $false
    }
}

function Invoke-NativeChecked {
    param(
        [string]$FilePath,
        [string[]]$Arguments
    )
    try {
        & $FilePath @Arguments *> $null
        $code = $LASTEXITCODE
    } catch {
        $code = if ($LASTEXITCODE -ne $null) { $LASTEXITCODE } else { 1 }
    }
    if ($code -ne 0) {
        throw "$FilePath $($Arguments -join ' ') failed with exit code $code"
    }
}

if (-not (Test-Path $InstallExe)) {
    throw "Missing installed binary: $InstallExe"
}
if (-not (Test-Path $Icon)) {
    throw "Missing installed icon: $Icon"
}

if (-not $SkipTask) {
    if (-not (Test-NativeSuccess "schtasks" @("/Query", "/TN", "Piv"))) {
        Invoke-NativeChecked "reg" @("query", "HKCU\Software\Microsoft\Windows\CurrentVersion\Run", "/v", "Piv")
    }
}

if (-not $SkipMenu) {
    foreach ($ext in ".csv", ".parquet", ".pq") {
        foreach ($key in @(
            "HKCU\Software\Classes\SystemFileAssociations\$ext\shell\PivAnalyze",
            "HKCU\Software\Classes\$ext\shell\PivAnalyze"
        )) {
            Invoke-NativeChecked "reg" @("query", $key, "/v", "MUIVerb")
            Invoke-NativeChecked "reg" @("query", $key, "/v", "Icon")
            Invoke-NativeChecked "reg" @("query", "$key\command")
        }
    }
}

Write-Host "installer-smoke-ok"
