//go:build duckdb
// +build duckdb

package main

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"piv/internal/filecube"
	"piv/internal/infer"
	"piv/internal/model"
	"piv/internal/server"
	"piv/internal/xmla"
)

func runServeImpl(opts serveOptions) error {
	var cfg *model.CatalogConfig

	backend, tableName, sourcePath, err := openBackendForInput(opts.FilePath, opts.Table)
	if err != nil {
		return err
	}
	if closer, ok := backend.(interface{ Close() error }); ok {
		defer func() { _ = closer.Close() }()
	}
	servedBackend := backend
	cleanInputPath := cleanServeSourcePath(opts.FilePath)
	metadataPath := ""
	if gen, genErr := filecube.CurrentSourceGeneration(cleanInputPath); genErr == nil {
		cacheDir := filecube.DefaultCacheDir()
		metadata, upgraded := filecube.EnsureFileMetadataAsync(backend, tableName, gen, sourcePath, cacheDir)
		servedBackend = filecube.WrapMetadataBackend(backend, tableName, metadata)
		filecube.UpgradeMetadataBackend(servedBackend, upgraded)
		if metadata != nil {
			metadataPath = metadata.Path()
		}
	}

	if strings.TrimSpace(opts.Model) != "" {
		cfg, err = model.LoadCubeConfig(opts.Model)
		if err != nil {
			return err
		}
	} else {
		builder := infer.NewModelBuilder(servedBackend, "duckdb", sourcePath)
		cfg, err = builder.Build(tableName, "auto")
		if err != nil {
			return err
		}
	}
	attachServeMetadataPath(cfg, metadataPath)
	attachServeSourceCacheMetadata(cfg, opts.FilePath)

	odcPath, err := generateODC(cfg, endpointHost(opts.Host), opts.Port)
	if err != nil {
		return err
	}
	dispatcher := xmla.NewDispatcher(cfg, servedBackend)
	bindAddr := net.JoinHostPort(opts.Host, fmt.Sprintf("%d", opts.Port))
	srv := server.New(bindAddr, dispatcher)
	fmt.Printf("XMLA endpoint: http://%s:%d/xmla\n", endpointHost(opts.Host), opts.Port)
	fmt.Printf("ODC file: %s\n", odcPath)
	if !opts.NoOpen {
		_ = openODC(odcPath, 1500*time.Millisecond)
	}
	return srv.Start()
}

func cleanServeSourcePath(sourcePath string) string {
	cleanPath := filepath.Clean(sourcePath)
	if absolute, err := filepath.Abs(cleanPath); err == nil {
		cleanPath = absolute
	}
	return cleanPath
}

func attachServeMetadataPath(cfg *model.CatalogConfig, metadataPath string) {
	if cfg == nil || strings.TrimSpace(metadataPath) == "" {
		return
	}
	for idx := range cfg.Cubes {
		cube := &cfg.Cubes[idx]
		if cube.Source.DuckDB == nil {
			cube.Source.DuckDB = map[string]any{}
		}
		cube.Source.DuckDB["metadata_path"] = metadataPath
	}
}

func attachServeSourceCacheMetadata(cfg *model.CatalogConfig, sourcePath string) {
	if cfg == nil || strings.TrimSpace(sourcePath) == "" {
		return
	}
	cleanPath := filepath.Clean(sourcePath)
	if absolute, err := filepath.Abs(cleanPath); err == nil {
		cleanPath = absolute
	}
	info, err := os.Stat(cleanPath)
	cachePath := serveLevelCountCachePath(cleanPath)
	for idx := range cfg.Cubes {
		cube := &cfg.Cubes[idx]
		if cube.Source.DuckDB == nil {
			cube.Source.DuckDB = map[string]any{}
		}
		cube.Source.DuckDB["source_path"] = cleanPath
		if gen, genErr := filecube.CurrentSourceGeneration(cleanPath); genErr == nil {
			cube.Source.DuckDB["source_generation"] = gen.ID()
		}
		cube.Source.DuckDB["level_count_cache_path"] = cachePath
		if err == nil && info != nil {
			cube.Source.DuckDB["source_size"] = info.Size()
			cube.Source.DuckDB["source_mod_time"] = info.ModTime().UTC().Format(time.RFC3339Nano)
		}
	}
}

func serveLevelCountCachePath(sourcePath string) string {
	sum := sha1.Sum([]byte(strings.ToLower(filepath.Clean(sourcePath))))
	return filepath.Join(filecube.DefaultCacheDir(), hex.EncodeToString(sum[:])+".levelcounts.json")
}
