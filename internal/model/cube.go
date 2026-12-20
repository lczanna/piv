package model

import (
	"fmt"
	"os"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// LevelConfig defines one hierarchy level mapped to a source column.
type LevelConfig struct {
	Name       string `yaml:"name"`
	Column     string `yaml:"column"`
	NameColumn string `yaml:"name_column,omitempty"`
	Visible    bool   `yaml:"visible,omitempty"`
}

// DimensionConfig defines one dimension and its hierarchy levels.
type DimensionConfig struct {
	Name      string        `yaml:"name"`
	Type      string        `yaml:"type,omitempty"` // regular or time
	Hierarchy []LevelConfig `yaml:"hierarchy"`
}

// MeasureConfig defines one measure.
type MeasureConfig struct {
	Name         string `yaml:"name"`
	Column       string `yaml:"column"`
	Aggregation  string `yaml:"aggregation"`
	FormatString string `yaml:"format_string,omitempty"`
	Visible      bool   `yaml:"visible,omitempty"`
	// FieldCaption is the label in Excel's field list. Name remains the
	// MDX identifier used by saved workbooks and query results.
	FieldCaption string `yaml:"-"`
	// DisplayFolder groups the measure under a folder in Excel's field list
	// (MDSCHEMA_MEASURES.MEASURE_DISPLAY_FOLDER).
	DisplayFolder string `yaml:"display_folder,omitempty"`
}

func (m MeasureConfig) DisplayCaption() string {
	if m.FieldCaption != "" {
		return m.FieldCaption
	}
	return m.Name
}

// SourceConfig defines source settings for supported backends.
type SourceConfig struct {
	DuckDB map[string]any `yaml:"duckdb,omitempty"`
}

// CubeConfig defines one cube plus derived lookup indexes.
type CubeConfig struct {
	Name       string            `yaml:"name"`
	Source     SourceConfig      `yaml:"source"`
	Measures   []MeasureConfig   `yaml:"measures"`
	Dimensions []DimensionConfig `yaml:"dimensions"`

	measureByName         map[string]*MeasureConfig
	dimensionByName       map[string]*DimensionConfig
	levelByDimensionNames map[string]map[string]*LevelConfig
}

// CatalogConfig defines the top-level catalog config.
type CatalogConfig struct {
	Catalog string       `yaml:"catalog"`
	Cubes   []CubeConfig `yaml:"cubes"`
}

// cubeIndexMu guards the lazily built lookup maps. Concurrent first requests
// against a freshly loaded cube (Excel issues Discover and Execute in
// parallel) otherwise race on building them. CubeConfig is copied by value,
// so the lock cannot live in the struct.
var cubeIndexMu sync.Mutex

func (c *CubeConfig) initIndexes() {
	cubeIndexMu.Lock()
	defer cubeIndexMu.Unlock()
	if c.measureByName != nil && c.dimensionByName != nil && c.levelByDimensionNames != nil {
		return
	}

	measureByName := make(map[string]*MeasureConfig, len(c.Measures))
	for i := range c.Measures {
		measure := &c.Measures[i]
		measureByName[measure.Name] = measure

		// Preserve Python setdefault behavior: keep first key winner.
		alias := strings.ReplaceAll(measure.Name, " ", "_")
		if _, ok := measureByName[alias]; !ok {
			measureByName[alias] = measure
		}
	}

	dimensionByName := make(map[string]*DimensionConfig, len(c.Dimensions))
	levelByDimensionNames := make(map[string]map[string]*LevelConfig, len(c.Dimensions))
	for i := range c.Dimensions {
		dim := &c.Dimensions[i]
		dimensionByName[dim.Name] = dim

		levelLookup := make(map[string]*LevelConfig, len(dim.Hierarchy))
		for j := range dim.Hierarchy {
			level := &dim.Hierarchy[j]
			levelLookup[level.Name] = level

			// Preserve first-level match behavior used by flat metadata paths.
			if _, ok := dimensionByName[level.Name]; !ok {
				dimensionByName[level.Name] = dim
			}
		}
		levelByDimensionNames[dim.Name] = levelLookup
	}

	c.measureByName = measureByName
	c.dimensionByName = dimensionByName
	c.levelByDimensionNames = levelByDimensionNames
}

// GetTable returns the configured table for a backend.
func (c *CubeConfig) GetTable(backend string) (string, error) {
	if c.Source.DuckDB != nil {
		if raw, ok := c.Source.DuckDB["table"]; ok {
			if table, ok := raw.(string); ok && table != "" {
				return table, nil
			}
		}
	}
	return "", fmt.Errorf("no source configured for backend=%s", backend)
}

// FindDimension returns a dimension by name.
func (c *CubeConfig) FindDimension(name string) *DimensionConfig {
	c.initIndexes()
	return c.dimensionByName[name]
}

// FindMeasure returns a measure by name with underscore/space fallback.
func (c *CubeConfig) FindMeasure(name string) *MeasureConfig {
	c.initIndexes()
	if m := c.measureByName[name]; m != nil {
		return m
	}

	alt := strings.ReplaceAll(name, "_", " ")
	if alt != name {
		return c.measureByName[alt]
	}
	return nil
}

// FindLevel returns a dimension/level pair by names.
func (c *CubeConfig) FindLevel(dimName string, levelName string) (*DimensionConfig, *LevelConfig) {
	c.initIndexes()
	dim := c.FindDimension(dimName)
	if dim == nil {
		return nil, nil
	}

	levels := c.levelByDimensionNames[dim.Name]
	if levels == nil {
		return nil, nil
	}
	level := levels[levelName]
	if level == nil {
		return nil, nil
	}
	return dim, level
}

// FindCube returns a cube by name.
func (c *CatalogConfig) FindCube(name string) *CubeConfig {
	for i := range c.Cubes {
		if c.Cubes[i].Name == name {
			return &c.Cubes[i]
		}
	}
	return nil
}

// LoadCubeConfig loads YAML config from disk.
func LoadCubeConfig(path string) (*CatalogConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var cfg CatalogConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	for i := range cfg.Cubes {
		cfg.Cubes[i].initIndexes()
	}
	return &cfg, nil
}
