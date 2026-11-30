package filecube

import (
	"os"
	"strconv"
	"strings"

	"piv/internal/datalimit"
)

// Default deferral policy. Enrichment (count- and SUM-ranked top values,
// exact cardinalities, rollups) is only useful for fields Data Limit will
// cap, and on such files it dominates first open: on the 50k-row /
// 25k-bucket fixture synchronous enrichment cost ~255 ms of a ~430 ms first
// pivot, while a 50k-row / 16-bucket file showed no difference.
const (
	metadataDeferDefaultMinRows       = 250000 // always defer at or above this
	metadataDeferMediumMinRows        = 10000  // medium files defer when they have a cappable field
	metadataDeferMinSumEligibleColumn = 2
)

// MetadataDeferDecision records why enrichment did or did not move off the
// first-open critical path. Reason is logged with PIV_FILE_METADATA_LOG=1.
type MetadataDeferDecision struct {
	Defer  bool
	Reason string
}

// metadataDeferDecision decides from stats already collected by the basic
// scan; it never runs another query to decide whether to save one.
//
//   - PIV_FILE_METADATA_DEFER=0 disables deferral entirely (always synchronous).
//   - PIV_FILE_METADATA_DEFER_MIN_ROWS=N, when set, is an explicit override
//     for reproducible comparisons: defer iff rows >= N; N <= 0 never defers.
//     The cardinality rule below is not applied.
//   - Otherwise (default policy): defer at >= 250,000 rows, or at >= 10,000
//     rows when some field's approximate cardinality exceeds the Data Limit
//     visible cap and at least two numeric columns are eligible for ranked
//     sums.
func metadataDeferDecision(basic *FileMetadata, columns []metadataColumnInfo) MetadataDeferDecision {
	if basic == nil {
		return MetadataDeferDecision{Reason: "no basic metadata"}
	}
	if !envBoolDefault("PIV_FILE_METADATA_DEFER", true) {
		return MetadataDeferDecision{Reason: "deferral disabled"}
	}
	if raw := strings.TrimSpace(os.Getenv("PIV_FILE_METADATA_DEFER_MIN_ROWS")); raw != "" {
		minRows, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || minRows <= 0 {
			return MetadataDeferDecision{Reason: "explicit min rows <= 0"}
		}
		if basic.RowCount >= minRows {
			return MetadataDeferDecision{Defer: true, Reason: "explicit min rows " + raw}
		}
		return MetadataDeferDecision{Reason: "below explicit min rows " + raw}
	}
	if basic.RowCount >= metadataDeferDefaultMinRows {
		return MetadataDeferDecision{Defer: true, Reason: "large file"}
	}
	if basic.RowCount < metadataDeferMediumMinRows {
		return MetadataDeferDecision{Reason: "small file"}
	}
	cap := datalimit.VisibleRowsFromEnv()
	if cap <= 0 {
		return MetadataDeferDecision{Reason: "data limit disabled"}
	}
	cappable := ""
	for _, col := range basic.Columns {
		if col.ApproxCardinality > int64(cap) {
			cappable = col.Name
			break
		}
	}
	if cappable == "" {
		return MetadataDeferDecision{Reason: "no field above the visible cap"}
	}
	if len(metadataSumColumns(columns, "")) < metadataDeferMinSumEligibleColumn {
		return MetadataDeferDecision{Reason: "fewer than two sum-eligible columns"}
	}
	return MetadataDeferDecision{Defer: true, Reason: "cappable field " + cappable}
}
