//go:build duckdb

package filecube

import (
	"bytes"
	"context"
	"os"
	"strconv"
	"testing"

	"piv/internal/xmla/soap"
)

// Compare whole responses, including grand totals, ties, nulls and Others.
// Exercise a single cold file with both algorithms, without a ranking index.
func TestSharedGroupsResponseParity(t *testing.T) {
	for _, limit := range []int{1, 3, 5, 6, 7, 1000} {
		t.Run(strconv.Itoa(limit), func(t *testing.T) {
			source, cache := replacementSetup(t, true)
			t.Setenv("PIV_DATA_LIMIT_VISIBLE_ROWS", strconv.Itoa(limit))
			t.Setenv("PIV_DATA_LIMIT_LEVEL_COUNT_CACHE", "0")
			t.Setenv("PIV_DATA_LIMIT_QUERY_RESULT_CACHE", "0")
			t.Setenv("PIV_XMLA_EXECUTE_RESPONSE_BYTE_CACHE", "0")
			input := "Bucket,Region,Amount,Order ID,N\n,North,99,101,1\nA,North,11,102,2\nB,North,11,103,3\nO'Brien,North,3,102,4\nD,North,12,104,5\nE,North,1,101,6\nE,South,4,101,7\nA,North,,105,8\nB,North,-1,104,9\n"
			if err := os.WriteFile(source, []byte(input), 0600); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			d := NewDispatcher(Options{CacheDir: cache})
			if _, err := d.dispatcherForPath(ctx, source); err != nil {
				t.Fatal(err)
			}
			d.mu.Lock()
			for _, e := range d.entries {
				defer closeEntry(e)
				if b, ok := e.backend.(*metadataBackend); ok && b.activity != nil {
					b.activity.close()
				}
			}
			d.mu.Unlock()
			for _, measure := range []string{"Row Count", "Amount", "N", "Average of Amount", "Min of Amount", "Max of Amount", "Distinct Order ID"} {
				for _, filter := range []string{"", "North", "South", "Missing"} {
					req := salesRequest(t, source, measure)
					if filter != "" {
						req = bytes.Replace(req, []byte("WHERE ("), []byte("WHERE ([Sales].[Region].&amp;["+filter+"],"), 1)
					}
					render := func(enabled string) []byte {
						t.Helper()
						t.Setenv("PIV_DATA_LIMIT_SHARED_GROUPS", enabled)
						stream, ok, err := d.PrepareNativeExecuteStreamContext(ctx, req, true)
						if !ok || err != nil || stream == nil {
							t.Fatalf("%s/%s mode %s: %v", measure, filter, enabled, err)
						}
						var out bytes.Buffer
						if err := stream.WriteBinaryEnvelopeTo(&out); err != nil {
							t.Fatal(err)
						}
						return out.Bytes()
					}
					before, after := render("0"), render("1")
					if !bytes.Equal(before, after) {
						a, _ := soap.DecodeBinaryXMLToText(before)
						b, _ := soap.DecodeBinaryXMLToText(after)
						at := 0
						for at < len(a) && at < len(b) && a[at] == b[at] {
							at++
						}
						t.Fatalf("%s/%s mismatch at %d: %.100s => %.100s", measure, filter, at, a[at:], b[at:])
					}
				}
			}
		})
	}
}
