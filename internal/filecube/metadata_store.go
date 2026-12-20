package filecube

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"piv/internal/metastore"
)

// On-disk layout (metadata v4):
//
//	<hash>.metadata.json                   compact index: schema, stats, cardinalities,
//	                                       rollups, generation, ranking file names
//	<hash>.<gen>.c<i>.count.rank.json      count-ranked members of column i
//	<hash>.<gen>.c<i>.sum<j>.rank.json     members of column i ranked by SUM(column j)
//
// Opening a file reads only the index (a few KB even for wide sources), so
// warm opens never decode ranking bytes. A query loads exactly the one
// ranking it needs. Ranking files are immutable and generation-named, are
// written before the index that references them, and other generations'
// files are deleted after the index is published.

// RankingFiles names the persisted ranking payloads of one column. An empty
// Count or a missing Sum entry means "not built": callers use live SQL.
type RankingFiles struct {
	Count string            `json:"count,omitempty"`
	Sum   map[string]string `json:"sum,omitempty"`
}

func metadataFileBase(indexPath string) string {
	return strings.TrimSuffix(filepath.Base(indexPath), ".metadata.json")
}

// writeFileMetadata publishes ranking payloads, then the compact index.
func writeFileMetadata(path string, meta *FileMetadata) error {
	if meta == nil {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	base := metadataFileBase(path)
	gen := meta.Generation
	if gen == "" {
		gen = "nogen"
	}
	index := *meta
	index.Columns = make([]ColumnMetadata, len(meta.Columns))
	for i, col := range meta.Columns {
		out := col
		out.TopValues = nil
		out.TopValuesBySum = nil
		out.Rankings = nil
		files := RankingFiles{}
		if len(col.TopValues) > 0 {
			name := fmt.Sprintf("%s.%s.c%d.count.rank.json", base, gen, i)
			if err := writeJSONAtomic(filepath.Join(dir, name), metastore.RankingPayload{Generation: meta.Generation, Column: col.Name, Values: col.TopValues}); err != nil {
				return err
			}
			files.Count = name
		}
		j := 0
		for _, sumColumn := range slices.Sorted(maps.Keys(col.TopValuesBySum)) {
			values := col.TopValuesBySum[sumColumn]
			if len(values) == 0 {
				continue
			}
			name := fmt.Sprintf("%s.%s.c%d.sum%d.rank.json", base, gen, i, j)
			j++
			if err := writeJSONAtomic(filepath.Join(dir, name), metastore.RankingPayload{Generation: meta.Generation, Column: col.Name, Values: values}); err != nil {
				return err
			}
			if files.Sum == nil {
				files.Sum = map[string]string{}
			}
			files.Sum[sumColumn] = name
		}
		if files.Count != "" || len(files.Sum) > 0 {
			out.Rankings = &files
		}
		index.Columns[i] = out
	}
	if err := writeJSONAtomic(path, &index); err != nil {
		return err
	}
	removeObsoleteRankingFiles(dir, base, gen)
	return nil
}

func writeJSONAtomic(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	err = os.Rename(tmp, path)
	// Windows can deny replacement while a reader briefly holds the
	// previous index open. Never unlink the published index to retry.
	if err != nil && runtime.GOOS == "windows" {
		for _, delay := range []time.Duration{2, 5, 15, 30} {
			time.Sleep(delay * time.Millisecond)
			err = os.Rename(tmp, path)
			if err == nil {
				break
			}
		}
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

func removeObsoleteRankingFiles(dir string, base string, gen string) {
	for _, match := range sourceArtifacts(dir, base, ".rank.json") {
		if !strings.HasPrefix(filepath.Base(match), base+"."+gen+".") {
			_ = os.Remove(match)
		}
	}
}

// topValues returns a column's count-ranked members, loading the payload on
// first use when the metadata came from the compact index.
func (m *FileMetadata) topValues(column string) []TopValue {
	col := m.column(column)
	if col == nil {
		return nil
	}
	if len(col.TopValues) > 0 || col.Rankings == nil || col.Rankings.Count == "" || m.path == "" {
		return col.TopValues
	}
	values, ok := metastore.LoadRankingFile(filepath.Join(filepath.Dir(m.path), col.Rankings.Count), m.Generation)
	if !ok {
		return nil
	}
	return values
}
