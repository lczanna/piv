package xmla

import (
	"bytes"
	"container/list"
	"crypto/sha1"
	"encoding/xml"
	"io"
	"regexp"
	"strings"
	"sync"
)

var dmvRegex = regexp.MustCompile(`(?i)^\s*SELECT\s+\*\s+FROM\s+\$system\.([A-Za-z0-9_]+)(?:\s+WHERE\s+(.+))?\s*$`)

// ParsedRequest is a normalized SOAP request representation used by dispatcher.
// Instances returned by ParseSOAPRequest are shared across callers and must be
// treated as immutable.
type ParsedRequest struct {
	IsDiscover bool
	IsExecute  bool

	RequestType  string
	Restrictions map[string]string
	Properties   map[string]string

	Statement string
	Format    string

	HasBeginSession bool
	SessionID       string
}

// One HTTP request's payload is parsed by several layers in turn (the server
// log summary, filecube routing — once per dispatcher method — the XMLA
// dispatcher, and the response cache key), so a small memo keyed by payload
// digest collapses six to eight XML parses per request into one.
var parsedRequestMemo = struct {
	mu      sync.Mutex
	order   *list.List
	entries map[[sha1.Size]byte]*list.Element
}{
	order:   list.New(),
	entries: map[[sha1.Size]byte]*list.Element{},
}

const parsedRequestMemoLimit = 8

type parsedRequestMemoEntry struct {
	key [sha1.Size]byte
	req *ParsedRequest
}

// ParseSOAPRequest parses incoming SOAP payload and extracts relevant XMLA
// fields. Results are memoized by payload digest; callers receive a shared,
// immutable ParsedRequest.
func ParseSOAPRequest(payload []byte) (*ParsedRequest, error) {
	key := sha1.Sum(payload)
	parsedRequestMemo.mu.Lock()
	if elem, ok := parsedRequestMemo.entries[key]; ok {
		parsedRequestMemo.order.MoveToFront(elem)
		req := elem.Value.(*parsedRequestMemoEntry).req
		parsedRequestMemo.mu.Unlock()
		return req, nil
	}
	parsedRequestMemo.mu.Unlock()

	req, err := parseSOAPRequestUncached(payload)
	if err != nil {
		return nil, err
	}

	parsedRequestMemo.mu.Lock()
	if _, ok := parsedRequestMemo.entries[key]; !ok {
		elem := parsedRequestMemo.order.PushFront(&parsedRequestMemoEntry{key: key, req: req})
		parsedRequestMemo.entries[key] = elem
		for parsedRequestMemo.order.Len() > parsedRequestMemoLimit {
			tail := parsedRequestMemo.order.Back()
			parsedRequestMemo.order.Remove(tail)
			delete(parsedRequestMemo.entries, tail.Value.(*parsedRequestMemoEntry).key)
		}
	}
	parsedRequestMemo.mu.Unlock()
	return req, nil
}

func parseSOAPRequestUncached(payload []byte) (*ParsedRequest, error) {
	req := &ParsedRequest{
		Restrictions: map[string]string{},
		Properties:   map[string]string{},
	}

	dec := xml.NewDecoder(bytes.NewReader(payload))
	stack := []string{}
	for {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, err
		}

		switch t := tok.(type) {
		case xml.StartElement:
			local := t.Name.Local
			stack = append(stack, local)
			switch local {
			case "Discover":
				req.IsDiscover = true
			case "Execute":
				req.IsExecute = true
			case "BeginSession", "BeginGetSessionToken":
				req.HasBeginSession = true
			case "Session":
				for _, attr := range t.Attr {
					if attr.Name.Local == "SessionId" {
						req.SessionID = strings.TrimSpace(attr.Value)
						break
					}
				}
			case "RequestType":
				var text string
				if err := dec.DecodeElement(&text, &t); err != nil {
					return nil, err
				}
				// Keep request type text as-is for parity with Python discover routing,
				// which treats casing/whitespace variants as distinct request types.
				req.RequestType = text
				stack = stack[:len(stack)-1]
			case "Statement":
				var text string
				if err := dec.DecodeElement(&text, &t); err != nil {
					return nil, err
				}
				req.Statement = strings.TrimSpace(text)
				stack = stack[:len(stack)-1]
			default:
				// Capture direct children of RestrictionList as restrictions.
				if len(stack) >= 2 && stack[len(stack)-2] == "RestrictionList" {
					values, err := decodeRestrictionElement(dec, &t)
					if err != nil {
						return nil, err
					}
					if len(values) > 0 {
						req.Restrictions[local] = strings.Join(values, "\n")
					} else {
						req.Restrictions[local] = ""
					}
					stack = stack[:len(stack)-1]
					continue
				}
				// Capture direct children of PropertyList as properties.
				if len(stack) >= 2 && stack[len(stack)-2] == "PropertyList" {
					var text string
					if err := dec.DecodeElement(&text, &t); err != nil {
						return nil, err
					}
					req.Properties[local] = strings.TrimSpace(text)
					if strings.EqualFold(local, "Format") {
						req.Format = strings.TrimSpace(text)
					}
					stack = stack[:len(stack)-1]
				}
			}
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	return req, nil
}

func decodeRestrictionElement(dec *xml.Decoder, start *xml.StartElement) ([]string, error) {
	values := []string{}
	var directText strings.Builder
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth == 2 && t.Name.Local == "Value" {
				var text string
				if err := dec.DecodeElement(&text, &t); err != nil {
					return nil, err
				}
				if trimmed := strings.TrimSpace(text); trimmed != "" {
					values = append(values, trimmed)
				}
				depth--
			}
		case xml.CharData:
			if depth == 1 {
				directText.Write([]byte(t))
			}
		case xml.EndElement:
			depth--
		}
	}
	if len(values) == 0 {
		if trimmed := strings.TrimSpace(directText.String()); trimmed != "" {
			values = append(values, trimmed)
		}
	}
	return values, nil
}

// DetectDMV parses Execute statement for DMV routing.
func DetectDMV(statement string) (requestType string, whereClause string, ok bool) {
	m := dmvRegex.FindStringSubmatch(statement)
	if len(m) == 0 {
		return "", "", false
	}
	reqType := strings.ToUpper(strings.TrimSpace(m[1]))
	where := ""
	if len(m) > 2 {
		where = strings.TrimSpace(m[2])
	}
	return reqType, where, true
}

// renameDiscoverToExecute turns a Discover response body into the
// ExecuteResponse an Execute (DMV) caller expects. The Discover handler may
// write the element with the xmla: prefix or with a default namespace
// (<DiscoverResponse xmlns="...">), so both spellings are handled.
func renameDiscoverToExecute(body []byte) []byte {
	s := string(body)
	for _, prefix := range []string{"xmla:", ""} {
		open := "<" + prefix + "DiscoverResponse"
		if !strings.Contains(s, open) {
			continue
		}
		s = strings.Replace(s, open, "<"+prefix+"ExecuteResponse", 1)
		s = strings.Replace(s, "</"+prefix+"DiscoverResponse>", "</"+prefix+"ExecuteResponse>", 1)
		return []byte(s)
	}
	return body
}

// ParseSimpleWhereClause parses simple WHERE key='value' conditions used by DMV queries.
func ParseSimpleWhereClause(whereClause string) map[string]string {
	out := map[string]string{}
	whereClause = strings.TrimSpace(whereClause)
	if whereClause == "" {
		return out
	}

	// Supports: PropertyName = 'ProviderName' or [CATALOG_NAME] = 'auto'
	eq := strings.Index(whereClause, "=")
	if eq < 0 {
		return out
	}
	left := strings.TrimSpace(whereClause[:eq])
	right := strings.TrimSpace(whereClause[eq+1:])
	left = strings.Trim(left, "[] ")
	right = strings.Trim(right, " ")
	right = strings.Trim(right, "'")
	if left != "" {
		out[left] = right
	}
	return out
}
