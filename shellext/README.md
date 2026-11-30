# Piv Shell Extension

`pivshellext.c` is a dependency-free C COM in-process server exposing one
`IExplorerCommand` ("Analyze in Excel with Piv") so the verb appears directly
in the Windows 11 modern right-click menu. `Invoke` launches
`piv.exe open "<file>"` from the directory the DLL lives in; the DLL has no
configuration or registry state of its own.

## Contract

- The CLSID `7A4D7E96-2A19-4B6A-9C4F-7D7E14E5C201` must match the `Clsid`
  attributes in `cmd/piv/embedded/AppxManifest.xml`. A drift-guard test
  (`TestShellExtensionManifestMatchesNativeCommandCLSID`) enforces this.
- `tools/build_windows_release.ps1` compiles the DLL with LLVM-MinGW clang
  into `cmd/piv/embedded/PivShellExt.dll` (gitignored), which `piv.exe`
  embeds via `go:embed`. Development builds without the DLL fall back to the
  classic registry verb under "Show more options".
- The release script also packs this manifest into a sparse
  `cmd/piv/embedded/piv-shell.msix` (gitignored) with `makeappx` — fetched
  automatically from the `Microsoft.Windows.SDK.BuildTools` NuGet package
  into `var/tools` when no Windows SDK is installed — and signs it together
  with the executables when `PIV_SIGN_PFX` or `PIV_SIGN_CERT_SHA1` is set.
  The staged manifest's `Publisher` is patched to the signing certificate's
  subject, which MSIX requires.
- `piv install` writes the package files beside the installed exe and works
  down a registration ladder: the signed `piv-shell.msix` with
  `-ExternalLocation` (end-user machines that trust the certificate), then
  `-AllowUnsigned` (Windows 11), then the loose manifest (Developer Mode),
  then the classic registry verb under "Show more options".
- `tools/new_dev_signing_cert.ps1` creates a self-signed `CN=Piv` PFX for
  local signed builds. End-user machines only trust it if its `.cer` is
  imported into `LocalMachine\TrustedPeople` (admin), so public releases
  still need a CA-issued certificate — the only remaining external step.

## Manual build

```powershell
clang -shared -O2 -o cmd\piv\embedded\PivShellExt.dll shellext\pivshellext.c shellext\pivshellext.def -lole32 -lshlwapi -lshell32 -luuid
```
