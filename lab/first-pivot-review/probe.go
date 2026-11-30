//go:build ignore

// Run go build -tags duckdb -o probe.exe path/to/probe.go from the Piv module.
// Each probe invocation is a fresh process. Only use disposable benchmark caches.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"piv/internal/filecube"
	"piv/internal/xmla/soap"
)

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

type member struct {
	Caption string
	UName   string
}
type tuple struct {
	Members []member `xml:"Member"`
}
type cell struct {
	Ord   int     `xml:"CellOrdinal,attr"`
	Value *string `xml:"Value"`
}
type summary struct {
	Tuples           int
	Grand            string
	Others           string
	OthersValue      string
	FirstLeaf        string
	MismatchedPrefix int
	PayloadHash      string
	MembershipHash   string
}
type reading struct {
	Stage     string
	Run       string
	Measure   string
	FieldsMS  int64
	ExecuteMS int64
	TotalMS   int64
	Bytes     int
	Result    summary
}

func emit(value any) { check(json.NewEncoder(os.Stdout).Encode(value)) }

func readResult(data []byte, prefix string) summary {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var tuples []tuple
	values := map[int]string{}
	for {
		token, err := dec.Token()
		if err == io.EOF {
			break
		}
		check(err)
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "Axis":
			var axis struct {
				Name   string  `xml:"name,attr"`
				Tuples []tuple `xml:"Tuples>Tuple"`
			}
			check(dec.DecodeElement(&axis, &start))
			if axis.Name == "Axis0" {
				tuples = axis.Tuples
			}
		case "Cell":
			var c cell
			check(dec.DecodeElement(&c, &start))
			if c.Value != nil {
				values[c.Ord] = *c.Value
			}
		}
	}
	if len(tuples) == 0 {
		log.Fatal("no Axis0 tuples")
	}
	out := summary{Tuples: len(tuples)}
	entries := make([]string, 0, len(tuples))
	for i, t := range tuples {
		if len(t.Members) != 1 {
			log.Fatal("expected one field on Axis0")
		}
		m := t.Members[0]
		v, ok := values[i]
		if !ok {
			v = "<missing>"
		}
		switch {
		case strings.HasSuffix(m.UName, ".[All]"):
			out.Grand = v
		case strings.HasPrefix(m.Caption, "Others ("):
			out.Others = m.Caption
			out.OthersValue = v
		default:
			if out.FirstLeaf == "" {
				out.FirstLeaf = m.Caption
			}
			if prefix != "" && !strings.HasPrefix(m.Caption, prefix) {
				out.MismatchedPrefix++
			}
		}
		entries = append(entries, m.UName+"\t"+m.Caption+"\t"+v)
	}
	out.PayloadHash = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(entries, "\n"))))
	sort.Strings(entries)
	out.MembershipHash = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(entries, "\n"))))
	return out
}

func generate(path string, rows, groups int, prefix string) {
	if groups < 1 || rows < 1 {
		log.Fatal("rows and groups must be positive")
	}
	check(os.MkdirAll(filepath.Dir(path), 0755))
	f, err := os.Create(path)
	check(err)
	w := csv.NewWriter(f)
	check(w.Write([]string{"Bucket", "Region", "Amount", "Units", "Margin", "Cost", "Fee", "Volume"}))
	for i := 0; i < rows; i++ {
		group := i % groups
		// Keep ties and all-NULL groups. Integer-valued sums allow exact comparison.
		amount := strconv.Itoa((group*17+i/groups*3)%211 - 105)
		if group%47 == 0 {
			amount = ""
		}
		check(w.Write([]string{fmt.Sprintf("%s%07d", prefix, group), fmt.Sprintf("R%02d", i%8), amount, strconv.Itoa(i % 17), strconv.Itoa(i%29 - 14), strconv.Itoa(i % 131), strconv.Itoa(i % 13), strconv.Itoa(i % 101)}))
	}
	w.Flush()
	check(w.Error())
	check(f.Close())
}

func subset(src, dst string, rows int) {
	check(os.MkdirAll(filepath.Dir(dst), 0755))
	in, err := os.Open(src)
	check(err)
	defer in.Close()
	out, err := os.Create(dst)
	check(err)
	r := csv.NewReader(in)
	w := csv.NewWriter(out)
	for i := 0; i <= rows; i++ {
		record, err := r.Read()
		check(err)
		check(w.Write(record))
	}
	w.Flush()
	check(w.Error())
	check(out.Close())
}
func metadata(cache string) string {
	paths, err := filepath.Glob(filepath.Join(cache, "*.metadata.json"))
	check(err)
	if len(paths) == 1 {
		return paths[0]
	}
	return ""
}
func variant(cache, mode, field string) {
	path := metadata(cache)
	data, err := os.ReadFile(path)
	check(err)
	if mode == "compact" {
		var b bytes.Buffer
		check(json.Compact(&b, data))
		check(os.WriteFile(path, b.Bytes(), 0600))
		return
	}
	var meta map[string]json.RawMessage
	check(json.Unmarshal(data, &meta))
	var cols []map[string]json.RawMessage
	check(json.Unmarshal(meta["columns"], &cols))
	for _, c := range cols {
		var name string
		check(json.Unmarshal(c["name"], &name))
		if mode == "header" || (mode == "one-field" && name != field) {
			delete(c, "top_values")
			delete(c, "top_values_by_sum")
		}
	}
	if mode != "header" && mode != "one-field" {
		log.Fatal("unknown variant")
	}
	delete(meta, "rollups")
	meta["columns"], err = json.Marshal(cols)
	check(err)
	data, err = json.Marshal(meta)
	check(err)
	check(os.WriteFile(path, data, 0600))
}
func probe(run, path, cache, field, measures, prefix string, wait bool) {
	info, err := os.Stat(path)
	check(err)
	template, err := os.ReadFile("testdata/replay_fixtures/req_009_execute_native.xml")
	check(err)
	path, err = filepath.Abs(path)
	check(err)
	// Bench fixtures use a simple ASCII basename. Query the named dimension, then route FROM the file path.
	dim := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	dim = strings.ToUpper(dim[:1]) + dim[1:]
	var escapedPath bytes.Buffer
	check(xml.EscapeText(&escapedPath, []byte(path)))
	discover := []byte("<Envelope><Body><Discover><RequestType>MDSCHEMA_MEASURES</RequestType><Restrictions><RestrictionList><CUBE_NAME>" + escapedPath.String() + "</CUBE_NAME></RestrictionList></Restrictions><Properties><PropertyList><Catalog>piv</Catalog></PropertyList></Properties></Discover></Body></Envelope>")
	start := time.Now()
	d := filecube.NewDispatcher(filecube.Options{CacheDir: cache})
	envelope, err := d.HandleEnvelopeContext(context.Background(), discover)
	check(err)
	if !bytes.Contains(envelope.Body, []byte("Row Count")) {
		log.Fatal("missing measures")
	}
	fieldsElapsed := time.Since(start)
	for idx, measure := range strings.Split(measures, ",") {
		hier := "[" + dim + "].[" + field + "]"
		mdx := "SELECT NON EMPTY Hierarchize({DrilldownLevel({" + hier + ".[All]},,,INCLUDE_CALC_MEMBERS)}) DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME," + hier + "KEY0," + hier + "NAME," + hier + "MEMBER_VALUE ON COLUMNS FROM [" + path + "] WHERE ([Measures].[" + measure + "]) CELL PROPERTIES VALUE"
		var escaped bytes.Buffer
		check(xml.EscapeText(&escaped, []byte(mdx)))
		req := strings.Replace(string(template), "SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Sample Sales]", escaped.String(), 1)
		req = strings.Replace(req, "<xmla:PropertyList/>", "<xmla:PropertyList><Format>Native</Format></xmla:PropertyList>", 1)
		queryStart := time.Now()
		stream, ok, err := d.PrepareNativeExecuteStreamContext(context.Background(), []byte(req), true)
		check(err)
		if !ok || stream == nil {
			log.Fatal("no Native response")
		}
		var wire bytes.Buffer
		check(stream.WriteBinaryEnvelopeTo(&wire))
		queryElapsed := time.Since(queryStart)
		total := time.Since(start).Milliseconds()
		if idx > 0 {
			total = -1
		} // Prior result validation sits between measures.
		decoded, err := soap.DecodeBinaryXMLToText(wire.Bytes())
		check(err)
		result := readResult(decoded, prefix)
		emit(reading{"response", run, measure, fieldsElapsed.Milliseconds(), queryElapsed.Milliseconds(), total, wire.Len(), result})
	}
	if !wait {
		return
	}
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		if name := metadata(cache); name != "" {
			// Read the small header prefix only. An older complete generation can still exist.
			f, err := os.Open(name)
			check(err)
			head := make([]byte, 2048)
			n, err := f.Read(head)
			check(err)
			check(f.Close())
			if bytes.Contains(head[:n], []byte(info.ModTime().UTC().Format(time.RFC3339Nano))) {
				stat, err := os.Stat(name)
				check(err)
				emit(map[string]any{"Stage": "persisted", "Run": run, "MetadataBytes": stat.Size()})
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	log.Fatal("fresh metadata did not appear")
}
func main() {
	op := flag.String("op", "probe", "generate, subset, variant or probe")
	input := flag.String("input", "", "source CSV path")
	source := flag.String("source", "", "input for extracting a Chicago prefix")
	cache := flag.String("cache", "", "disposable isolated cache directory")
	name := flag.String("run", "", "result label or metadata variant")
	field := flag.String("field", "Bucket", "pivot field")
	measures := flag.String("measures", "Row Count,Amount", "ordered measures")
	prefix := flag.String("prefix", "", "fixture member prefix")
	rows := flag.Int("rows", 10000, "fixture rows")
	groups := flag.Int("groups", 2000, "fixture groups")
	wait := flag.Bool("wait", true, "wait for a fresh durable metadata file")
	flag.Parse()
	switch *op {
	case "generate":
		generate(*input, *rows, *groups, *prefix)
	case "subset":
		subset(*source, *input, *rows)
	case "variant":
		variant(*cache, *name, *field)
	case "probe":
		probe(*name, *input, *cache, *field, *measures, *prefix, *wait)
	default:
		log.Fatal("unknown operation")
	}
}
