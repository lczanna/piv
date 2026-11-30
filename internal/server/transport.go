package server

import (
	"fmt"
	"os"
	"strings"

	"piv/internal/xmla/soap"
)

type transportCaps struct {
	NegotiationComplete bool
	RequestSX           bool
	RequestXpress       bool
	ResponseSX          bool
	ResponseXpress      bool
}

type responseTransportMode string

const (
	responseTransportTextXML      responseTransportMode = "text_xml"
	responseTransportBinaryXML    responseTransportMode = "binary_xml"
	responseTransportTextXpress   responseTransportMode = "text_xpress"
	responseTransportBinaryXpress responseTransportMode = "binary_xpress"

	defaultXpressMinPayloadBytes = 4096
)

type serverTransportFeatures struct {
	EnableResponseSX     bool
	EnableResponseXpress bool
}

func parseTransportCaps(raw string) transportCaps {
	parts := strings.Split(strings.TrimSpace(raw), ",")
	flags := [5]bool{}
	for idx := 0; idx < len(flags) && idx < len(parts); idx++ {
		flags[idx] = strings.TrimSpace(parts[idx]) == "1"
	}
	return transportCaps{
		NegotiationComplete: flags[0],
		RequestSX:           flags[1],
		RequestXpress:       flags[2],
		ResponseSX:          flags[3],
		ResponseXpress:      flags[4],
	}
}

func (c transportCaps) String() string {
	flags := []string{"0", "0", "0", "0", "0"}
	if c.NegotiationComplete {
		flags[0] = "1"
	}
	if c.RequestSX {
		flags[1] = "1"
	}
	if c.RequestXpress {
		flags[2] = "1"
	}
	if c.ResponseSX {
		flags[3] = "1"
	}
	if c.ResponseXpress {
		flags[4] = "1"
	}
	return strings.Join(flags, ",")
}

func loadServerTransportFeatures() serverTransportFeatures {
	enableSX := envBool("PIV_XMLA_ENABLE_RESPONSE_SX", true)
	// Default XPRESS to match SX: Atoti always pairs binary with compression.
	enableXpress := envBool("PIV_XMLA_ENABLE_RESPONSE_XPRESS", enableSX)
	return serverTransportFeatures{
		EnableResponseSX:     enableSX,
		EnableResponseXpress: enableXpress,
	}
}

func negotiateTransportCapsWithFeatures(client transportCaps, features serverTransportFeatures) transportCaps {
	// Server response caps follow the Atoti pattern after negotiation:
	// NEGO,0,0,RESP_SX,RESP_XPRESS. REQ_SX and REQ_XPRESS indicate what the
	// server accepts for requests; we keep those false to match Atoti's
	// server-response behavior even though the Go server can decode BINXML.
	return transportCaps{
		NegotiationComplete: client.NegotiationComplete,
		RequestSX:           false,
		RequestXpress:       false,
		ResponseSX:          client.ResponseSX && features.EnableResponseSX,
		ResponseXpress:      client.ResponseXpress && features.EnableResponseXpress,
	}
}

func selectResponseTransportCaps(summary xmlaRequestLogSummary, client transportCaps, features serverTransportFeatures, mode responseTransportMode) transportCaps {
	negotiated := negotiateTransportCapsWithFeatures(client, features)
	if shouldClearTextResponseTransportCaps(summary, client, features, mode) {
		return negotiateTransportCapsWithFeatures(client, serverTransportFeatures{})
	}
	switch mode {
	case responseTransportTextXpress:
		negotiated.ResponseSX = false
	case responseTransportBinaryXML:
		negotiated.ResponseXpress = false
	}
	return negotiated
}

func shouldClearTextResponseTransportCaps(summary xmlaRequestLogSummary, client transportCaps, features serverTransportFeatures, mode responseTransportMode) bool {
	if mode != responseTransportTextXML && mode != responseTransportTextXpress {
		return false
	}
	if shouldAdvertisePreSessionCaps(client, features) {
		return false
	}
	return !client.NegotiationComplete || isEmptyNativeExecute(summary)
}

func shouldAdvertisePreSessionCaps(client transportCaps, features serverTransportFeatures) bool {
	return binaryAllEnabled() &&
		client.ResponseSX &&
		client.ResponseXpress &&
		features.EnableResponseSX &&
		features.EnableResponseXpress
}

func isEmptyNativeExecute(summary xmlaRequestLogSummary) bool {
	return summary.action == "execute" && summary.format == "native" && summary.emptyStatement
}

func selectResponseTransport(summary xmlaRequestLogSummary, client transportCaps, features serverTransportFeatures) responseTransportMode {
	if summary.action == "" || summary.action == "unknown" {
		return responseTransportTextXML
	}
	if !client.NegotiationComplete {
		return responseTransportTextXML
	}
	// Atoti-style: when binary is enabled, use it for ALL response types
	// once negotiation is complete (NEGO=1). This matches how Atoti and SSAS
	// behave: every response after NEGO=1 uses binary+xpress.
	if binaryAllEnabled() && features.EnableResponseSX {
		if mode, ok := forcedResponseTransportPolicy(summary, client, features, false); ok {
			return mode
		}
		if client.ResponseSX && client.ResponseXpress && features.EnableResponseXpress {
			return responseTransportBinaryXpress
		}
		if client.ResponseSX && !isEmptyNativeExecute(summary) {
			return responseTransportBinaryXML
		}
	}
	// Empty Native Execute round-trips are session-management probes. Plain SX
	// is unsafe here; only the explicit Atoti-style binary+xpress path above
	// may use binary for these probes.
	if isEmptyNativeExecute(summary) {
		return responseTransportTextXML
	}
	if summary.action == "discover" {
		if envBool("PIV_XMLA_ENABLE_BINARY_DISCOVER", false) {
			if client.ResponseSX && features.EnableResponseSX && client.ResponseXpress && features.EnableResponseXpress {
				return responseTransportBinaryXpress
			}
			if client.ResponseSX && features.EnableResponseSX {
				return responseTransportBinaryXML
			}
			if client.ResponseXpress && features.EnableResponseXpress {
				return responseTransportTextXpress
			}
		}
		return responseTransportTextXML
	}
	// Keep BINXML scoped to the real Native Execute path; non-Discover non-Native
	// requests stay on text SOAP until Excel compatibility is proven end to end.
	if summary.action != "execute" || summary.format != "native" {
		return responseTransportTextXML
	}
	if mode, ok := forcedResponseTransportPolicy(summary, client, features, false); ok {
		return mode
	}
	if client.ResponseSX && features.EnableResponseSX && client.ResponseXpress && features.EnableResponseXpress {
		return responseTransportBinaryXpress
	}
	if client.ResponseSX && features.EnableResponseSX {
		return responseTransportBinaryXML
	}
	if client.ResponseXpress && features.EnableResponseXpress {
		return responseTransportTextXpress
	}
	return responseTransportTextXML
}

func forcedResponseTransportPolicy(summary xmlaRequestLogSummary, client transportCaps, features serverTransportFeatures, allowEmptyNativeSX bool) (responseTransportMode, bool) {
	policy := strings.ToLower(strings.TrimSpace(os.Getenv("PIV_XMLA_RESPONSE_TRANSPORT_POLICY")))
	if policy == "" || policy == "auto" || policy == "default" {
		return "", false
	}
	if summary.action != "execute" {
		return "", false
	}
	if isEmptyNativeExecute(summary) && !allowEmptyNativeSX {
		switch policy {
		case "text", "text_xml", "xml":
			return responseTransportTextXML, true
		case "sx+xpress", "binary_xpress", "xpress", "compressed", "text_xpress", "xml_xpress":
		default:
			return "", false
		}
	}
	switch policy {
	case "text", "text_xml", "xml":
		return responseTransportTextXML, true
	case "sx", "binary", "binary_xml", "uncompressed", "no_xpress":
		if client.ResponseSX && features.EnableResponseSX {
			return responseTransportBinaryXML, true
		}
	case "text_xpress", "xml_xpress":
		if client.ResponseXpress && features.EnableResponseXpress {
			return responseTransportTextXpress, true
		}
	case "sx+xpress", "binary_xpress", "xpress", "compressed":
		if client.ResponseSX && features.EnableResponseSX && client.ResponseXpress && features.EnableResponseXpress {
			return responseTransportBinaryXpress, true
		}
		if client.ResponseSX && features.EnableResponseSX {
			return responseTransportBinaryXML, true
		}
	}
	return "", false
}

func contentTypeForResponseTransport(mode responseTransportMode) string {
	switch mode {
	case responseTransportBinaryXML:
		return "application/sx"
	case responseTransportTextXpress:
		return "application/xml+xpress"
	case responseTransportBinaryXpress:
		return "application/sx+xpress"
	default:
		return "text/xml"
	}
}

func responseTransportCapsForHeaders(mode responseTransportMode, negotiated transportCaps) transportCaps {
	switch mode {
	case responseTransportBinaryXML, responseTransportTextXpress, responseTransportBinaryXpress:
	default:
		return negotiated
	}
	override := strings.TrimSpace(os.Getenv("PIV_XMLA_RESPONSE_CAPS_OVERRIDE"))
	if override != "" {
		return parseTransportCaps(override)
	}
	return negotiated
}

func encodeResponseForTransport(mode responseTransportMode, payload []byte) (responseTransportMode, []byte, error) {
	return encodeResponseForTransportCached(mode, payload, encodeResponseForTransportUncached)
}

func encodeResponseForTransportUncached(mode responseTransportMode, payload []byte) (responseTransportMode, []byte, error) {
	if oracle, ok := loadTransportOracleResponse(mode); ok {
		return mode, oracle, nil
	}
	switch mode {
	case responseTransportTextXML:
		return mode, payload, nil
	case responseTransportBinaryXML:
		binaryPayload, err := soap.EncodeTextXMLResponseToBinary(payload)
		if err != nil {
			return mode, nil, err
		}
		return mode, soap.FinalizeBinaryXMLResponse(binaryPayload), nil
	case responseTransportTextXpress:
		compressed, err := compressXpress(payload)
		if err != nil {
			return mode, nil, err
		}
		if shouldDowngradeXpressResponse(payload, compressed) {
			return responseTransportTextXML, payload, nil
		}
		return mode, compressed, nil
	case responseTransportBinaryXpress:
		binaryPayload, err := soap.EncodeTextXMLResponseToBinary(payload)
		if err != nil {
			return mode, nil, err
		}
		finalized := soap.FinalizeBinaryXMLResponse(binaryPayload)
		compressed, err := compressXpress(finalized)
		if err != nil {
			return mode, nil, err
		}
		if shouldDowngradeXpressResponse(finalized, compressed) {
			return responseTransportTextXML, payload, nil
		}
		return mode, compressed, nil
	default:
		return mode, payload, nil
	}
}

func encodeBinaryResponseForTransport(mode responseTransportMode, payload []byte) (responseTransportMode, []byte, error) {
	return encodeResponseForTransportCached(mode, payload, encodeBinaryResponseForTransportUncached)
}

func encodeBinaryResponseForTransportUncached(mode responseTransportMode, payload []byte) (responseTransportMode, []byte, error) {
	if oracle, ok := loadTransportOracleResponse(mode); ok {
		return mode, oracle, nil
	}
	switch mode {
	case responseTransportBinaryXML:
		return mode, soap.FinalizeBinaryXMLResponse(payload), nil
	case responseTransportBinaryXpress:
		finalized := soap.FinalizeBinaryXMLResponse(payload)
		compressed, err := compressXpress(finalized)
		if err != nil {
			return mode, nil, err
		}
		if shouldDowngradeXpressResponse(finalized, compressed) {
			return responseTransportBinaryXML, finalized, nil
		}
		return mode, compressed, nil
	default:
		return mode, nil, fmt.Errorf("response transport %q is not binary", mode)
	}
}

func shouldDowngradeXpressResponse(uncompressed []byte, compressed []byte) bool {
	if binaryAllEnabled() {
		return false
	}
	minBytes := envInt("PIV_XMLA_XPRESS_MIN_BYTES", defaultXpressMinPayloadBytes)
	if len(uncompressed) < minBytes || len(compressed) < minBytes {
		return true
	}
	return xpressStreamContainsRawBlock(compressed)
}

func binaryAllEnabled() bool {
	return envBool("PIV_XMLA_BINARY_ALL", true)
}

func xpressStreamContainsRawBlock(payload []byte) bool {
	for offset := 0; offset < len(payload); {
		block, err := parseSSASXpressBlock(payload[offset:])
		if err != nil {
			return false
		}
		offset += block.consumed
		if block.originalSize > 0 && len(block.payload) == block.originalSize {
			return true
		}
	}
	return false
}

func loadTransportOracleResponse(mode responseTransportMode) ([]byte, bool) {
	switch mode {
	case responseTransportBinaryXML, responseTransportTextXpress, responseTransportBinaryXpress:
	default:
		return nil, false
	}
	path := strings.TrimSpace(os.Getenv("PIV_XMLA_TRANSPORT_ORACLE_RESPONSE_PATH"))
	if path == "" {
		return nil, false
	}
	payload, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	return payload, true
}

func decodeRequestPayloadForTransport(contentType string, payload []byte) ([]byte, error) {
	switch normalizedTransportContentType(contentType) {
	case "application/sx":
		return soap.DecodeBinaryXMLToText(payload)
	case "application/sx+xpress":
		decoded, err := decompressXpress(payload)
		if err != nil {
			return nil, err
		}
		return soap.DecodeBinaryXMLToText(decoded)
	case "application/xml+xpress":
		return decompressXpress(payload)
	default:
		return payload, nil
	}
}

func normalizedTransportContentType(raw string) string {
	contentType := strings.ToLower(strings.TrimSpace(raw))
	if idx := strings.Index(contentType, ";"); idx >= 0 {
		contentType = strings.TrimSpace(contentType[:idx])
	}
	return contentType
}
