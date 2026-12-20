package filecube

import (
	"os"
	"strconv"
	"strings"
)

// Decide before computing cardinalities. A wide stats scan can cost more
// than the first pivot even if the requested dimension has few groups.
const (
	metadataDeferDefaultMinRows = 10000
	metadataDeferWideColumns    = 16
)

// MetadataDeferDecision records why enrichment did or did not move off the
// first-open critical path. Reason is logged with PIV_FILE_METADATA_LOG=1.
type MetadataDeferDecision struct {
	Defer  bool
	Reason string
}

// An explicit minimum row count overrides the width rule. Nonpositive
// overrides keep the synchronous path for reproducible comparisons.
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
	// Building rankings requires at least one grouped scan per field.
	// Even a few hundred rows can be costly on wide finance exports.
	if len(columns) >= metadataDeferWideColumns {
		return MetadataDeferDecision{Defer: true, Reason: "wide file"}
	}
	return MetadataDeferDecision{Reason: "small file"}
}
