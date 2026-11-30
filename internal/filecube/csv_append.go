package filecube

import (
	"bufio"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"piv/internal/sql"
)

// A base is eligible only after the ordinary bounded CSV reader succeeded.
// A full conversion periodically compacts the snapshot as the tail grows.
type appendBase struct {
	Generation, SHA256, Parser string
	Bytes                      int64
}

func appendBasePath(dir, source string) string {
	return filepath.Join(dir, sourceHash(source)+".append.json")
}

func prefixDigest(r io.Reader, n int64) (string, error) {
	h := sha256.New()
	_, err := io.CopyN(h, r, n)
	return hex.EncodeToString(h.Sum(nil)), err
}

func sniffAppendCSV(b sql.Backend, path string) (sql.Row, bool) {
	rows, err := b.Execute("SELECT * FROM sniff_csv('" + escapeLiteral(path) + "',sample_size=204800)")
	if err != nil || len(rows) != 1 {
		return nil, false
	}
	row := rows[0]
	if row["HasHeader"] != true || fmt.Sprint(row["SkipRows"]) != "0" || row["Delimiter"] != "," || row["Prompt"] == nil {
		return nil, false
	}
	return row, true
}

func recordAppendBase(b sql.Backend, gen SourceGeneration, dir string) {
	f, err := os.Open(gen.Path)
	if err != nil {
		return
	}
	defer f.Close()
	parser, ok := sniffAppendCSV(b, gen.Path)
	if !ok {
		return
	}
	digest, err := prefixDigest(f, gen.Size)
	if err == nil && gen.Matches() {
		_ = writeJSONAtomic(appendBasePath(dir, gen.Path), appendBase{gen.ID(), digest, fmt.Sprint(parser["Prompt"]), gen.Size})
	}
}

func appendedCSVCache(b sql.Backend, gen SourceGeneration, dir string) (string, bool) {
	stem := strings.TrimSuffix(generationParquetPath(dir, gen), ".parquet")
	first, second := stem+".part0.parquet", stem+".part1.parquet"
	parts := stem + ".part[01].parquet"
	if a, e := os.Stat(first); e == nil && a.Size() > 0 {
		if d, e := os.Stat(second); e == nil && d.Size() > 0 {
			touchCacheFile(second)
			return parts, true
		}
	}
	data, err := os.ReadFile(appendBasePath(dir, gen.Path))
	var base appendBase
	if err != nil || json.Unmarshal(data, &base) != nil || len(base.Generation) != 16 || base.Bytes <= 0 {
		return "", false
	}
	if _, err := hex.DecodeString(base.Generation); err != nil {
		return "", false
	}
	tailSize := gen.Size - base.Bytes
	if tailSize <= 0 || tailSize > min(base.Bytes/4, 64<<20) {
		return "", false
	}
	baseFile := filepath.Join(dir, sourceHash(gen.Path)+"."+base.Generation+".parquet")
	if _, err := os.Stat(baseFile); err != nil {
		return "", false
	}
	parser, ok := sniffAppendCSV(b, gen.Path)
	if !ok || fmt.Sprint(parser["Prompt"]) != base.Parser {
		return "", false
	}
	f, err := os.Open(gen.Path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	var end [1]byte
	if _, err = f.ReadAt(end[:], base.Bytes-1); err != nil || end[0] != '\n' {
		return "", false
	}
	header, err := bufio.NewReaderSize(f, 65536).ReadSlice('\n')
	if err != nil {
		return "", false
	}
	if _, err = csv.NewReader(strings.NewReader(string(header))).Read(); err != nil {
		return "", false
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return "", false
	}
	digest, err := prefixDigest(f, base.Bytes)
	if err != nil || digest != base.SHA256 {
		return "", false
	}
	tail, err := os.CreateTemp(dir, sourceHash(gen.Path)+".tail-*.tmp")
	if err != nil {
		return "", false
	}
	defer os.Remove(tail.Name())
	_, err = tail.Write(header)
	if err == nil {
		_, err = io.CopyN(tail, f, tailSize)
	}
	closeErr := tail.Close()
	if err != nil || closeErr != nil {
		return "", false
	}
	schema, err := b.Execute("DESCRIBE SELECT * FROM read_parquet('" + escapeLiteral(baseFile) + "')")
	if err != nil || len(schema) == 0 {
		return "", false
	}
	quote := func(v string) string { return "'" + escapeLiteral(v) + "'" }
	columns := make([]string, 0, len(schema))
	for _, c := range schema {
		columns = append(columns, quote(fmt.Sprint(c["column_name"]))+":"+quote(fmt.Sprint(c["column_type"])))
	}
	opts := []string{"auto_detect=false", "header=true", "delim=','", "columns={" + strings.Join(columns, ",") + "}"}
	for _, pair := range [][2]string{{"Quote", "quote"}, {"Escape", "escape"}, {"NewLineDelimiter", "new_line"}, {"DateFormat", "dateformat"}, {"TimestampFormat", "timestampformat"}, {"Comment", "comment"}} {
		if val, ok := parser[pair[0]].(string); ok && val != "" {
			if val == "(empty)" || val == "\\0" || val == "\x00" {
				val = ""
			}
			opts = append(opts, pair[1]+"="+quote(val))
		}
	}
	tmp, err := os.CreateTemp(dir, sourceHash(gen.Path)+".delta-*.tmp")
	if err != nil {
		return "", false
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	_, err = b.Execute("COPY (SELECT * FROM read_csv(" + quote(tail.Name()) + "," + strings.Join(opts, ",") + ")) TO " + quote(tmp.Name()) + " (FORMAT PARQUET, COMPRESSION ZSTD)")
	if err != nil || !gen.Matches() {
		return "", false
	}
	if !publishAppendBase(baseFile, first) {
		return "", false
	}
	if err = os.Rename(tmp.Name(), second); err != nil {
		return "", false
	}
	// Keep the verified base for subsequent small appends. Readers using
	// older immutable pairs have the same grace period as retired dispatchers.
	retireParquetGenerations(dir, gen, first, second, baseFile)
	return parts, true
}

// Some file systems disallow hard links. A byte copy of the immutable
// Parquet base still avoids parsing and compressing the original CSV again.
func publishAppendBase(base, target string) bool {
	if err := os.Link(base, target); err == nil {
		return true
	}
	in, err := os.Open(base)
	if err != nil {
		return false
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(target), "append-base-*.tmp")
	if err != nil {
		return false
	}
	defer os.Remove(tmp.Name())
	_, copyErr := io.Copy(tmp, in)
	closeErr := tmp.Close()
	return copyErr == nil && closeErr == nil && os.Rename(tmp.Name(), target) == nil
}
