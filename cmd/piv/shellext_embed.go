package main

import "embed"

// shellextFS carries the Windows 11 modern context-menu integration: the
// sparse package manifest, its logo images, and — in release builds only —
// the native IExplorerCommand DLL that tools/build_windows_release.ps1
// compiles from shellext/pivshellext.c into cmd/piv/embedded/PivShellExt.dll.
// Development builds without the DLL automatically fall back to the classic
// registry verb during install.
//
//go:embed embedded
var shellextFS embed.FS

func shellextDLLBytes() []byte {
	data, err := shellextFS.ReadFile("embedded/PivShellExt.dll")
	if err != nil {
		return nil
	}
	return data
}

func shellextAssetBytes(name string) ([]byte, error) {
	return shellextFS.ReadFile("embedded/" + name)
}
