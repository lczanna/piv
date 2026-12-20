package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"piv/internal/xmla/soap"
)

func main() {
	binPath := flag.String("bin", "", "path to BINXML payload")
	outPath := flag.String("out", "", "optional path to write decoded XML")
	flag.Parse()

	if strings.TrimSpace(*binPath) == "" {
		fmt.Fprintln(os.Stderr, "usage: binxmldecode --bin <binxml-path> [--out <xml-path>]")
		os.Exit(2)
	}

	payload, err := os.ReadFile(*binPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read bin: %v\n", err)
		os.Exit(1)
	}

	decoded, err := soap.DecodeBinaryXMLToText(payload)
	if err != nil {
		fmt.Fprintf(os.Stderr, "decode binxml: %v\n", err)
		os.Exit(1)
	}

	if strings.TrimSpace(*outPath) != "" {
		if err := os.WriteFile(*outPath, decoded, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write xml: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if _, err := os.Stdout.Write(decoded); err != nil {
		fmt.Fprintf(os.Stderr, "write stdout: %v\n", err)
		os.Exit(1)
	}
}
