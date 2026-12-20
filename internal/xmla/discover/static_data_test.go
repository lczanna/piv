package discover

import (
	"strings"
	"testing"
)

func TestLoadStaticDiscoverData(t *testing.T) {
	data, err := loadStaticDiscoverData()
	if err != nil {
		t.Fatalf("loadStaticDiscoverData error: %v", err)
	}
	if len(data.SchemaRowsets) == 0 {
		t.Fatalf("expected embedded schema rowsets")
	}
	if len(data.RestrictionsByRS) == 0 {
		t.Fatalf("expected embedded restrictions map")
	}
}

func TestDiscoverSchemaRowsetsFilter(t *testing.T) {
	h := NewHandler(nil, nil)
	rows := h.discoverSchemaRowsets(Request{
		Restrictions: map[string]string{"SCHEMA_NAME": "MDSCHEMA_CUBES"},
	})
	if len(rows) == 0 {
		t.Fatalf("expected filtered schema rowset rows")
	}
	for _, row := range rows {
		if row["SchemaName"] != "MDSCHEMA_CUBES" {
			t.Fatalf("unexpected row: %#v", row)
		}
	}
}

func TestDiscoverSchemaRowsetsDefaultUsesClassicExcelSubset(t *testing.T) {
	h := NewHandler(nil, nil)
	rows := h.discoverSchemaRowsets(Request{Restrictions: map[string]string{}})
	if len(rows) != len(classicSchemaRowsetOrder) {
		t.Fatalf("expected %d classic rowsets, got %d", len(classicSchemaRowsetOrder), len(rows))
	}
	for idx, name := range classicSchemaRowsetOrder {
		if rows[idx]["SchemaName"] != name {
			t.Fatalf("row %d: expected %s, got %#v", idx, name, rows[idx])
		}
	}
}

func TestEmbeddedSchemaRowsetsHaveRestrictionDefinitions(t *testing.T) {
	data, err := loadStaticDiscoverData()
	if err != nil {
		t.Fatalf("loadStaticDiscoverData error: %v", err)
	}
	for _, row := range data.SchemaRowsets {
		name := strings.TrimSpace(row["SchemaName"])
		if name == "" {
			t.Fatalf("schema rowset missing SchemaName: %#v", row)
		}
		if _, ok := data.RestrictionsByRS[name]; !ok {
			t.Fatalf("missing restriction definition for schema rowset: %s", name)
		}
	}
}

func TestHandleSupportsAllEmbeddedSchemaRowsets(t *testing.T) {
	data, err := loadStaticDiscoverData()
	if err != nil {
		t.Fatalf("loadStaticDiscoverData error: %v", err)
	}
	h := NewHandler(nil, nil)
	for _, row := range data.SchemaRowsets {
		requestType := strings.TrimSpace(row["SchemaName"])
		if requestType == "" {
			continue
		}
		out, err := h.Handle(Request{
			RequestType:  requestType,
			Restrictions: map[string]string{},
			Properties:   map[string]string{},
		})
		if err != nil {
			t.Fatalf("handle requestType=%s: %v", requestType, err)
		}
		if !strings.Contains(string(out), "<DiscoverResponse ") {
			t.Fatalf("handle requestType=%s: expected DiscoverResponse payload", requestType)
		}
	}
}
