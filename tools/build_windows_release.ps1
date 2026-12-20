param(
    [string]$Configuration = "release",
    [string]$OutputDir = "var\dist",
    [switch]$NoSign
)

$ErrorActionPreference = "Stop"

$Root = (Get-Item (Join-Path $PSScriptRoot "..")).FullName
$Out = Join-Path $Root $OutputDir
$Bin = Join-Path $Out "piv.exe"
$Setup = Join-Path $Out "piv-setup.exe"
$PackageDir = Join-Path $Root "cmd\piv"
$ResourceSyso = Join-Path $PackageDir "piv_windows_amd64.syso"

New-Item -ItemType Directory -Force -Path $Out | Out-Null

$env:GOCACHE = Join-Path $Root ".tmp_go_cache_release"
$env:GOTMPDIR = Join-Path $Root ".tmp_go_tmp_release"
$env:TEMP = $env:GOTMPDIR
$env:TMP = $env:GOTMPDIR
New-Item -ItemType Directory -Force -Path $env:GOCACHE,$env:GOTMPDIR | Out-Null

function Convert-ToRcPath([string]$Path) {
    return ((Get-Item $Path).FullName -replace '\\', '/')
}

function New-WindowsResourceSyso {
    $windres = Get-Command windres.exe -ErrorAction SilentlyContinue
    if (-not $windres) {
        throw "windres.exe was not found. Install LLVM-MinGW or MSYS2 so release binaries can embed the Piv icon and Windows common-controls manifest."
    }
    $manifest = Convert-ToRcPath (Join-Path $PackageDir "assets\piv.exe.manifest")
    $icon = Convert-ToRcPath (Join-Path $PackageDir "assets\piv.ico")
    $rc = Join-Path $env:GOTMPDIR "piv.rc"
    $rcText = @"
1 24 "$manifest"
1 ICON "$icon"
"@
    [System.IO.File]::WriteAllText($rc, $rcText, [System.Text.ASCIIEncoding]::new())
    & $windres.Source --target=pe-x86-64 -O coff -i $rc -o $ResourceSyso
    if ($LASTEXITCODE -ne 0) {
        throw "windres.exe failed with exit code $LASTEXITCODE while generating $ResourceSyso."
    }
}

function New-ShellExtensionDll {
    $clang = Get-Command clang.exe -ErrorAction SilentlyContinue
    if (-not $clang) {
        throw "clang.exe was not found. Install LLVM-MinGW so the Windows 11 context-menu shell extension can be built."
    }
    $src = Join-Path $Root "shellext\pivshellext.c"
    $def = Join-Path $Root "shellext\pivshellext.def"
    $dll = Join-Path $PackageDir "embedded\PivShellExt.dll"
    & $clang.Source -shared -O2 -o $dll $src $def -lole32 -lshlwapi -lshell32 -luuid
    if ($LASTEXITCODE -ne 0) {
        throw "clang failed with exit code $LASTEXITCODE while building $dll."
    }
}

# Resolves an SDK tool (makeappx.exe / signtool.exe), preferring an installed
# Windows SDK, then the cached NuGet BuildTools copy, then downloading
# Microsoft.Windows.SDK.BuildTools into var\tools.
function Resolve-SdkTool([string]$Name) {
    $override = [Environment]::GetEnvironmentVariable("PIV_" + $Name.ToUpper().Replace(".EXE", ""))
    if ($override -and (Test-Path $override)) {
        return $override
    }
    $kits = Get-ChildItem "C:\Program Files (x86)\Windows Kits\10\bin" -Recurse -Filter $Name -ErrorAction SilentlyContinue |
        Where-Object { $_.FullName -match '\\x64\\' } |
        Sort-Object FullName -Descending |
        Select-Object -First 1
    if ($kits) {
        return $kits.FullName
    }
    $toolsRoot = Join-Path $Root "var\tools\sdk"
    $cached = Get-ChildItem $toolsRoot -Recurse -Filter $Name -ErrorAction SilentlyContinue |
        Where-Object { $_.FullName -match '\\x64\\' } |
        Select-Object -First 1
    if ($cached) {
        return $cached.FullName
    }
    Write-Host "Downloading Microsoft.Windows.SDK.BuildTools for $Name ..."
    $nupkg = Join-Path $Root "var\tools\sdk-buildtools.nupkg.zip"
    New-Item -ItemType Directory -Force (Join-Path $Root "var\tools") | Out-Null
    Invoke-WebRequest -Uri "https://www.nuget.org/api/v2/package/Microsoft.Windows.SDK.BuildTools" -OutFile $nupkg -UseBasicParsing
    Expand-Archive -Path $nupkg -DestinationPath $toolsRoot -Force
    $tool = Get-ChildItem $toolsRoot -Recurse -Filter $Name -ErrorAction SilentlyContinue |
        Where-Object { $_.FullName -match '\\x64\\' } |
        Select-Object -First 1
    if (-not $tool) {
        throw "$Name was not found after downloading the SDK BuildTools package."
    }
    return $tool.FullName
}

# Returns the configured signing certificate's X.500 subject, or $null when no
# certificate is configured. The sparse package manifest Publisher must match
# this subject exactly or signing produces an unregistrable package.
function Get-SigningCertSubject {
    if ($env:PIV_SIGN_CERT_SHA1) {
        foreach ($store in "Cert:\CurrentUser\My", "Cert:\LocalMachine\My") {
            $cert = Get-ChildItem $store -ErrorAction SilentlyContinue |
                Where-Object { $_.Thumbprint -eq $env:PIV_SIGN_CERT_SHA1 } |
                Select-Object -First 1
            if ($cert) {
                return $cert.Subject
            }
        }
        throw "PIV_SIGN_CERT_SHA1 is set but no certificate with that thumbprint exists in CurrentUser\My or LocalMachine\My."
    }
    if ($env:PIV_SIGN_PFX) {
        $password = $env:PIV_SIGN_PFX_PASSWORD
        if ($null -eq $password) { $password = "" }
        $cert = [System.Security.Cryptography.X509Certificates.X509Certificate2]::new($env:PIV_SIGN_PFX, $password)
        return $cert.Subject
    }
    return $null
}

function Invoke-SignFiles([string[]]$Files) {
    $signtool = Resolve-SdkTool "signtool.exe"
    if ($env:PIV_SIGN_CERT_SHA1) {
        & $signtool sign /fd SHA256 /sha1 $env:PIV_SIGN_CERT_SHA1 /tr "http://timestamp.digicert.com" /td SHA256 @Files
    } else {
        & $signtool sign /fd SHA256 /f $env:PIV_SIGN_PFX /p $env:PIV_SIGN_PFX_PASSWORD /tr "http://timestamp.digicert.com" /td SHA256 @Files
    }
    if ($LASTEXITCODE -ne 0) {
        throw "signtool failed with exit code $LASTEXITCODE."
    }
}

# Packs the sparse shell-extension manifest into cmd\piv\embedded\piv-shell.msix
# so piv.exe embeds it. When a signing certificate is configured the staged
# manifest's Publisher is patched to the certificate subject and the package is
# signed; otherwise the unsigned package still serves the
# Add-AppxPackage -AllowUnsigned path on Windows 11.
function New-ShellExtensionMsix([string]$CertSubject) {
    $makeappx = Resolve-SdkTool "makeappx.exe"
    $staging = Join-Path $env:GOTMPDIR "piv-shell-msix"
    New-Item -ItemType Directory -Force $staging | Out-Null
    $manifest = Get-Content (Join-Path $PackageDir "embedded\AppxManifest.xml") -Raw
    if ($CertSubject) {
        $escaped = [System.Security.SecurityElement]::Escape($CertSubject)
        $manifest = $manifest -replace 'Publisher="[^"]*"', ('Publisher="' + $escaped + '"')
    }
    [System.IO.File]::WriteAllText((Join-Path $staging "AppxManifest.xml"), $manifest, [System.Text.UTF8Encoding]::new($false))
    $msix = Join-Path $PackageDir "embedded\piv-shell.msix"
    Remove-Item $msix -Force -ErrorAction SilentlyContinue
    & $makeappx pack /d $staging /p $msix /nv /o | Out-Null
    if ($LASTEXITCODE -ne 0) {
        throw "makeappx failed with exit code $LASTEXITCODE while packing $msix."
    }
    if ($CertSubject) {
        Invoke-SignFiles @($msix)
        Write-Host "Signed sparse package: $msix (Publisher: $CertSubject)"
    } else {
        Write-Warning "piv-shell.msix is unsigned; end-user machines need the -AllowUnsigned path or Developer Mode. Set PIV_SIGN_PFX or PIV_SIGN_CERT_SHA1 to sign."
    }
}

$certSubject = $null
if (-not $NoSign) {
    $certSubject = Get-SigningCertSubject
}

Push-Location $Root
try {
    go test -buildvcs=false -tags duckdb ./cmd/piv ./internal/filecube
    New-WindowsResourceSyso
    New-ShellExtensionDll
    New-ShellExtensionMsix $certSubject
    # -trimpath keeps the build machine's folder paths out of the binaries.
    go build -buildvcs=false -trimpath -tags duckdb -ldflags "-s -w" -o $Bin ./cmd/piv
    go build -buildvcs=false -trimpath -tags duckdb -ldflags "-s -w -H windowsgui" -o $Setup ./cmd/piv
} finally {
    Remove-Item -LiteralPath $ResourceSyso -Force -ErrorAction SilentlyContinue
    Pop-Location
}

if (-not $NoSign) {
    if ($certSubject) {
        Invoke-SignFiles @($Bin, $Setup)
    } else {
        Write-Warning "PIV_SIGN_CERT_SHA1 or PIV_SIGN_PFX is not set. Binaries are unsigned."
    }
}

Write-Host "Built:"
Write-Host "  $Bin"
Write-Host "  $Setup"
Write-Host ""
Write-Host "Run setup interactively:"
Write-Host "  $Setup"
