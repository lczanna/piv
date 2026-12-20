package filecube

import "testing"

func TestDefaultProfileScheduling(t *testing.T) {
	t.Setenv("PIV_FILE_METADATA_DEFER", "1")
	t.Setenv("PIV_FILE_METADATA_DEFER_MIN_ROWS", "")
	t.Setenv("PIV_DATA_LIMIT_VISIBLE_ROWS", "1000")
	m := &FileMetadata{RowCount: 512, Columns: []ColumnMetadata{{Name: "Bucket", ApproxCardinality: 8}}}
	if !metadataDeferDecision(m, make([]metadataColumnInfo, 65)).Defer {
		t.Fatal("wide schema should defer")
	}
	cols := []metadataColumnInfo{{Name: "Bucket", DataType: "VARCHAR"}, {Name: "Amount", DataType: "DOUBLE"}}
	if metadataDeferDecision(m, cols).Defer {
		t.Fatal("small narrow file should stay synchronous")
	}
	m.RowCount = 120000
	m.Columns[0].ApproxCardinality = 43000
	if !metadataDeferDecision(m, cols).Defer {
		t.Fatal("one-measure, high-cardinality field should defer")
	}
	t.Setenv("PIV_FILE_METADATA_DEFER_MIN_ROWS", "0")
	if metadataDeferDecision(m, cols).Defer {
		t.Fatal("explicit override lost")
	}
}

func TestProfilePriorityLeavesSchemaStable(t *testing.T) {
	b := &metadataBackend{activity: newProfileActivity()}
	cols := []ColumnMetadata{{Name: "Other"}, {Name: "Requested"}}
	b.PrioritizeColumns([]string{"Requested"})
	pending := []int{0, 1}
	if idx, ok := b.activity.nextColumn(pending, cols); idx != 1 || !ok || pending[1] != 0 || cols[0].Name != "Other" {
		t.Fatal("expected requested field first in queue only")
	}
	gen := metadataTestGeneration(t)
	m := &FileMetadata{Version: fileMetadataVersion, SourcePath: gen.Path, Generation: gen.ID(), Partial: true}
	if metadataFresh(m, gen) {
		t.Fatal("interrupted index counted as complete")
	}
}
