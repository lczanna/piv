# Creates a self-signed code-signing certificate for local Piv release
# builds and exports it as a password-protected PFX. This is for development
# and installer testing only: end-user machines will not trust it unless the
# certificate is imported into their LocalMachine Trusted People store (an
# admin action), so public releases still need a CA-issued certificate.
#
# Usage:
#   .\tools\new_dev_signing_cert.ps1 [-Subject "CN=Piv"] [-Password "..."]
#   $env:PIV_SIGN_PFX = "var\piv-dev-sign.pfx"
#   $env:PIV_SIGN_PFX_PASSWORD = "<password>"
#   .\tools\build_windows_release.ps1
#
# To trust the signed sparse package on THIS machine (elevated PowerShell):
#   Import-Certificate -FilePath var\piv-dev-sign.cer -CertStoreLocation Cert:\LocalMachine\TrustedPeople

param(
    [string]$Subject = "CN=Piv",
    [string]$Password = "piv-dev",
    [string]$OutDir = "var"
)

$ErrorActionPreference = "Stop"

$cert = New-SelfSignedCertificate `
    -Type CodeSigningCert `
    -Subject $Subject `
    -KeyAlgorithm RSA -KeyLength 2048 `
    -CertStoreLocation Cert:\CurrentUser\My `
    -NotAfter (Get-Date).AddYears(3)

New-Item -ItemType Directory -Force $OutDir | Out-Null
$pfxPath = Join-Path $OutDir "piv-dev-sign.pfx"
$cerPath = Join-Path $OutDir "piv-dev-sign.cer"
$secure = ConvertTo-SecureString -String $Password -Force -AsPlainText
Export-PfxCertificate -Cert $cert -FilePath $pfxPath -Password $secure | Out-Null
Export-Certificate -Cert $cert -FilePath $cerPath | Out-Null

Write-Host "Created dev signing certificate:"
Write-Host "  Subject:    $($cert.Subject)"
Write-Host "  Thumbprint: $($cert.Thumbprint)"
Write-Host "  PFX:        $pfxPath (password: $Password)"
Write-Host "  CER:        $cerPath"
Write-Host ""
Write-Host "Build a signed release with:"
Write-Host "  `$env:PIV_SIGN_PFX = `"$pfxPath`"; `$env:PIV_SIGN_PFX_PASSWORD = `"$Password`"; .\tools\build_windows_release.ps1"
