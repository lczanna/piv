package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"strings"

	"piv/internal/xmla/soap"
)

func main() {
	xmlPath := flag.String("xml", "", "path to source XML envelope")
	binPath := flag.String("bin", "", "path to reference BINXML payload")
	addDecl := flag.Bool("xmldecl", false, "prepend UTF-16 XMLDECL to our encoded payload before comparison")
	flag.Parse()

	if strings.TrimSpace(*xmlPath) == "" || strings.TrimSpace(*binPath) == "" {
		fmt.Fprintln(os.Stderr, "usage: binxmlcmp --xml <xml-path> --bin <binxml-path> [--xmldecl]")
		os.Exit(2)
	}

	xmlPayload, err := os.ReadFile(*xmlPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read xml: %v\n", err)
		os.Exit(1)
	}
	refPayload, err := os.ReadFile(*binPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read bin: %v\n", err)
		os.Exit(1)
	}

	ourPayload, err := soap.EncodeTextXMLResponseToBinary(xmlPayload)
	if err != nil {
		fmt.Fprintf(os.Stderr, "encode xml->binxml: %v\n", err)
		os.Exit(1)
	}
	if *addDecl {
		ourPayload = soap.PrependBinaryXMLDeclUTF16(ourPayload)
	}

	fmt.Printf("ours=%d ref=%d equal=%v\n", len(ourPayload), len(refPayload), bytes.Equal(ourPayload, refPayload))

	limit := min(len(ourPayload), len(refPayload))
	diffAt := -1
	for i := 0; i < limit; i++ {
		if ourPayload[i] != refPayload[i] {
			diffAt = i
			break
		}
	}
	if diffAt == -1 {
		if len(ourPayload) != len(refPayload) {
			diffAt = limit
			fmt.Printf("first difference at EOF boundary offset=%d\n", diffAt)
		} else {
			fmt.Println("payloads are identical")
			return
		}
	}

	fmt.Printf("first difference offset=%d our=%02X ref=%02X\n", diffAt, byteAt(ourPayload, diffAt), byteAt(refPayload, diffAt))
	fmt.Printf("our window: %s\n", hexWindow(ourPayload, diffAt, 24))
	fmt.Printf("ref window: %s\n", hexWindow(refPayload, diffAt, 24))

	ourText, ourErr := soap.DecodeBinaryXMLToText(ourPayload)
	refText, refErr := soap.DecodeBinaryXMLToText(refPayload)
	if ourErr == nil && refErr == nil {
		fmt.Printf("decoded xml equal=%v\n", bytes.Equal(compactXML(ourText), compactXML(refText)))
	} else {
		fmt.Printf("decoded xml unavailable ourErr=%v refErr=%v\n", ourErr, refErr)
	}
}

func hexWindow(buf []byte, center int, radius int) string {
	if len(buf) == 0 {
		return ""
	}
	start := center - radius
	if start < 0 {
		start = 0
	}
	end := center + radius
	if end > len(buf) {
		end = len(buf)
	}
	parts := make([]string, 0, end-start)
	for _, b := range buf[start:end] {
		parts = append(parts, fmt.Sprintf("%02X", b))
	}
	return strings.Join(parts, " ")
}

func byteAt(buf []byte, idx int) byte {
	if idx < 0 || idx >= len(buf) {
		return 0
	}
	return buf[idx]
}

func compactXML(buf []byte) []byte {
	return bytes.Join(bytes.Fields(buf), []byte(" "))
}

func min(a int, b int) int {
	if a < b {
		return a
	}
	return b
}
