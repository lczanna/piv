package discover

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"
)

//go:embed data/pbi_DISCOVER_SCHEMA_ROWSETS.json
var embeddedSchemaRowsetsJSON []byte

//go:embed data/pbi_schema_restrictions_map.json
var embeddedRestrictionsMapJSON []byte

type schemaRowsetPayload struct {
	Rows []map[string]any `json:"rows"`
}

type restrictionField struct {
	Name string `json:"Name"`
	Type string `json:"Type"`
}

var (
	staticOnce sync.Once
	staticData staticDiscoverData
	staticErr  error
)

type staticDiscoverData struct {
	SchemaRowsets    []map[string]string
	RestrictionsByRS map[string][]restrictionField
}

func loadStaticDiscoverData() (staticDiscoverData, error) {
	staticOnce.Do(func() {
		rowsets := schemaRowsetPayload{}
		if err := json.Unmarshal(embeddedSchemaRowsetsJSON, &rowsets); err != nil {
			staticErr = fmt.Errorf("failed to parse embedded schema rowsets: %w", err)
			return
		}

		restrictions := map[string][]restrictionField{}
		if err := json.Unmarshal(embeddedRestrictionsMapJSON, &restrictions); err != nil {
			staticErr = fmt.Errorf("failed to parse embedded restrictions map: %w", err)
			return
		}

		rows := make([]map[string]string, 0, len(rowsets.Rows))
		for _, row := range rowsets.Rows {
			mapped := make(map[string]string, len(row))
			for key, value := range row {
				if value == nil {
					mapped[key] = ""
					continue
				}
				mapped[key] = fmt.Sprintf("%v", value)
			}
			rows = append(rows, mapped)
		}
		staticData = staticDiscoverData{
			SchemaRowsets:    rows,
			RestrictionsByRS: restrictions,
		}
	})
	return staticData, staticErr
}
