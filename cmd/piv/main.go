package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"piv/internal/config"
)

// configProblems holds config.ini issues found at startup; the tray logs
// them and CLI commands print them.
var configProblems []string

func main() {
	if isSetupExecutable() && (len(os.Args) < 2 || strings.HasPrefix(os.Args[1], "-")) {
		if err := runSetup(os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}
	configProblems = config.Apply(config.DefaultPath())
	if config.ExcelMode() == "fast" {
		if _, set := os.LookupEnv("PIV_XMLA_BINXML_NORMALIZE_AXIS"); !set {
			_ = os.Setenv("PIV_XMLA_BINXML_NORMALIZE_AXIS", "1")
		}
	}
	for _, problem := range configProblems {
		fmt.Fprintln(os.Stderr, "piv: config.ini:", problem)
	}

	var err error
	switch os.Args[1] {
	case "serve":
		err = runServe(os.Args[2:])
	case "service":
		err = runService(os.Args[2:])
	case "tray":
		err = runTray(os.Args[2:])
	case "open":
		err = runOpen(os.Args[2:])
	case "install":
		err = runInstall(os.Args[2:])
	case "uninstall":
		err = runUninstall(os.Args[2:])
	case "setup":
		err = runSetup(os.Args[2:])
	case "init":
		err = runInit(os.Args[2:])
	case "replay":
		err = runReplay(os.Args[2:])
	case "-h", "--help", "help":
		printUsage()
		return
	default:
		err = fmt.Errorf("unknown command %q; run \"piv help\" for the list of commands", os.Args[1])
	}

	if err != nil {
		if os.Args[1] != "setup" && !errors.Is(err, errSetupCancelled) {
			showCommandError(err)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Print(usageText())
}

// usageText is the top-level help. It leads with what an end user does and
// keeps developer commands at the bottom; `piv <command> -h` lists flags.
func usageText() string {
	settings := config.DefaultPath()
	if settings == "" {
		settings = "(unavailable on this platform)"
	}
	return `piv - Excel PivotTables on local CSV and Parquet files

Everyday use (after running piv-setup.exe):
  Right-click a .csv/.parquet file > "Analyze in Excel with Piv".
  Excel opens a PivotTable connected to the file; the data stays on disk.

Commands:
  open <file>       Open a CSV/Parquet file in an Excel PivotTable (starts
                    Piv in the background if needed). Same as the right-click.
  tray              Run Piv in the notification area (normally started at
                    login by setup).
  setup             Install for the current user: startup task, right-click
                    menu, tray. No administrator rights needed.
  uninstall         Remove startup, right-click menu, caches, and the app.

Developer commands:
  serve <file>      Serve one file on http://127.0.0.1:8080/xmla
                    (--model cubes.yaml for a hand-written model).
  service           Run the multi-file XMLA service without a tray icon.
  init <file>       Write the inferred model as YAML (--output cubes.yaml).
  install           Register startup and the right-click menu for the
                    current binary (what setup does, without copying it).
  replay <dir>      Replay captured XMLA requests against a server.

Run "piv <command> -h" for a command's flags.
XMLA endpoint: http://127.0.0.1:19840/xmla
Settings file: ` + settings + `
`
}
