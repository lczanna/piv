package main

import (
	"encoding/xml"
	"fmt"
	"strings"
)

func main() {
	input := `<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xmla="urn:schemas-microsoft-com:xml-analysis" soap:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><soap:Body/></soap:Envelope>`
	dec := xml.NewDecoder(strings.NewReader(input))
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			fmt.Printf("START %s:%s\n", t.Name.Space, t.Name.Local)
			for _, a := range t.Attr {
				v := a.Value
				if len(v) > 40 {
					v = v[:40]
				}
				fmt.Printf("  ATTR space=%q local=%q value=%q\n", a.Name.Space, a.Name.Local, v)
			}
		case xml.EndElement:
			fmt.Printf("END %s:%s\n", t.Name.Space, t.Name.Local)
		}
	}
}
