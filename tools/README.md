# Tools

- `build_windows_release.ps1`: runs the Go tests, then builds `var\dist\piv.exe`
  and the installer `var\dist\piv-setup.exe`. Signs them when a code-signing
  certificate is configured; pass `-NoSign` for an unsigned build.
- `installer_smoke.ps1`: after installing, checks that the installed `piv.exe`,
  its icon, the startup entry and the right-click menu are in place.
- `new_dev_signing_cert.ps1`: creates a self-signed certificate for local
  testing of the signed right-click menu package. Not for public releases.
