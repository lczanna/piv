package filecube

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"piv/internal/sql"
)

func boundedCSVReader(path string) string {
	return fmt.Sprintf("read_csv_auto('%s', sample_size=204800)", escapeLiteral(path))
}

// The footer already has row counts and per-column chunk statistics. Tag
// the snapshot so those hints can be restricted to our own flat CSV cache.
func csvParquetOptions(gen SourceGeneration) string {
	return "(FORMAT PARQUET, COMPRESSION ZSTD, KV_METADATA {piv_generation: '" + escapeLiteral(gen.ID()) + "'})"
}

// Only one file in the process may keep a temporary DuckDB table. All
// other imports use the streaming converter, including explicit memory
// budgets and verified append mode.
var csvStageSlot = make(chan struct{}, 1)
var activeCSV atomic.Pointer[csvStage]

const csvStageTable = "__piv_csv_snapshot"

type csvStage struct {
	flush         chan struct{}
	cached        chan struct{}
	evict         chan struct{}
	lastUsed      atomic.Int64
	residentBytes atomic.Int64
	idleFor       time.Duration
	done          chan struct{}
	releaseOnce   sync.Once
}

func (s *csvStage) release() {
	s.releaseOnce.Do(func() { <-csvStageSlot })
}

func (s *csvStage) releaseIfUnstarted() {
	if s.done == nil {
		s.release()
	}
}

func tryStageCSV(backend sql.Backend, gen SourceGeneration, table, dir string, events Events) (*csvStage, string) {
	if !strings.EqualFold(filepath.Ext(gen.Path), ".csv") || gen.Size < 1<<20 || gen.Size > 96<<20 ||
		!envBoolDefault("PIV_CSV_STAGE", true) || envBoolDefault("PIV_CSV_APPEND_CACHE", false) ||
		strings.TrimSpace(os.Getenv("PIV_DUCKDB_MEMORY_LIMIT")) != "" {
		return nil, ""
	}
	target := generationParquetPath(dir, gen)
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		return nil, ""
	}
	budget, ok := backend.(interface{ MemoryLimitMB() int })
	if !ok || budget.MemoryLimitMB() < 6144 || os.MkdirAll(dir, 0755) != nil {
		return nil, ""
	}
	select {
	case csvStageSlot <- struct{}{}:
	default:
		// Never block another file on a cache write or a view switch.
		if previous := activeCSV.Load(); previous != nil {
			previous.requestDrop()
		}
		return nil, ""
	}
	stage := &csvStage{idleFor: 90 * time.Second}
	// Keep the normal sniffing policy. A late type mismatch or a failed
	// allocation falls through to the existing streaming retry ladder.
	if _, err := backend.Execute("SET GLOBAL preserve_insertion_order = false"); err == nil {
		defer func() { _, _ = backend.Execute("RESET GLOBAL preserve_insertion_order") }()
	}
	raw := quoteIdentifier(csvStageTable)
	if _, err := backend.Execute("CREATE TABLE " + raw + " AS SELECT * FROM " + boundedCSVReader(gen.Path)); err != nil {
		stage.release()
		return nil, ""
	}
	if err := createFileView(backend, table, raw); err != nil {
		_, _ = backend.Execute("DROP TABLE " + raw)
		stage.release()
		return nil, ""
	}
	notify(events.CSVOptimizationStarted, Event{Path: gen.Path, CachePath: target, Message: "Optimizing CSV for analysis", SourceBytes: gen.Size})
	return stage, target
}

// Give discovery and the first aggregate a head start. Starting the writer
// immediately can make the first query compete for all of DuckDB's threads.
func (s *csvStage) start(backend sql.Backend, gen SourceGeneration, table, target string, events Events, activity *profileActivity) {
	s.flush = make(chan struct{}, 1)
	s.done = make(chan struct{})
	s.cached = make(chan struct{})
	s.evict = make(chan struct{}, 1)
	s.touch(time.Now())
	budget := int64(min(1024, max(0, envIntDefault("PIV_CSV_ACTIVE_MB", 256)))) << 20
	trace := envBoolDefault("PIV_CSV_ACTIVE_LOG", false)
	go func() {
		defer close(s.done)
		s.waitForIdle(activity)
		err := func() error {
			if activity != nil {
				// Only the write competes with profiling. The profiler can
				// use the resident table once the cache is durable.
				defer activity.begin()()
			}
			return writeStagedCSV(backend, gen, target)
		}()
		if err != nil {
			// The original snapshot remains queryable. Hold the slot until
			// this entry closes to keep a failed cache from growing memory.
			if !errors.Is(err, ErrSourceChanged) {
				log.Printf("Piv CSV cache unavailable, keeping snapshot: %v", err)
				notify(events.CSVOptimizationFailed, Event{Path: gen.Path, CachePath: target, Err: err})
			}
			return
		}
		notify(events.CSVOptimizationFinished, Event{Path: gen.Path, CachePath: target, Message: "CSV optimization complete"})
		if bytes := residentTableBytes(backend, budget); bytes > 0 {
			s.residentBytes.Store(bytes)
			activeCSV.Store(s)
			if trace {
				log.Printf("Piv CSV resident bytes=%d budget=%d", bytes, budget)
			}
			close(s.cached)
			s.waitForDrop()
			activeCSV.CompareAndSwap(s, nil)
		} else {
			close(s.cached)
		}
		if err := switchToParquet(backend, table, target); err != nil {
			log.Printf("Piv could not release CSV snapshot: %v", err)
			return
		}
		s.residentBytes.Store(0)
		if trace {
			log.Print("Piv CSV using Parquet")
		}
		s.release()
	}()
}

// Measure this file's DuckDB allocations, not the size of the CSV or
// compressed Parquet. Unknown accounting or any spill disables retention.
func residentTableBytes(backend sql.Backend, budget int64) int64 {
	if budget <= 0 {
		return 0
	}
	rows, err := backend.Execute("SELECT sum(memory_usage_bytes)::BIGINT AS used, sum(temporary_storage_bytes)::BIGINT AS spilled FROM duckdb_memory()")
	if err != nil || len(rows) != 1 {
		return 0
	}
	used, ok := rows[0]["used"].(int64)
	spilled, known := rows[0]["spilled"].(int64)
	if !ok || !known || spilled != 0 || used <= 0 || used > budget {
		return 0
	}
	return used
}

// Only requests routed by the dispatcher renew the lease. Background
// profiling and cache writes must never keep a closed workbook hot.
func (s *csvStage) touch(now time.Time) {
	s.lastUsed.Store(now.UnixNano())
}

func (s *csvStage) requestDrop() {
	select {
	case s.evict <- struct{}{}:
	default:
	}
}

func (s *csvStage) waitForDrop() {
	for {
		remaining := time.Until(time.Unix(0, s.lastUsed.Load()).Add(s.idleFor))
		if remaining <= 0 {
			return
		}
		select {
		case <-s.evict:
			return
		case <-time.After(remaining):
		}
	}
}

// Avoid starting a write in the middle of a series of pivots. A busy
// workbook still gets a durable cache and releases the staging slot.
func (s *csvStage) waitForIdle(a *profileActivity) {
	deadline := time.Now().Add(2 * time.Second)
	delay := 500 * time.Millisecond
	for {
		select {
		case <-s.flush:
			return
		case <-time.After(delay):
		}
		if a == nil || !time.Now().Before(deadline) {
			return
		}
		a.mu.Lock()
		delay = time.Until(a.last.Add(250 * time.Millisecond))
		if a.active > 0 {
			delay = 100 * time.Millisecond
		}
		a.mu.Unlock()
		if delay <= 0 {
			return
		}
		delay = min(delay, time.Until(deadline))
	}
}

// Closing a dispatcher must not race the writer or leave a partial cache.
func (s *csvStage) finish() {
	s.requestDrop()
	select {
	case s.flush <- struct{}{}:
	default:
	}
	<-s.done
	s.release()
}

func writeStagedCSV(backend sql.Backend, gen SourceGeneration, target string) error {
	if !gen.Matches() {
		return ErrSourceChanged
	}
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, sourceHash(gen.Path)+".stage-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Close(); err != nil {
		return err
	}
	raw := quoteIdentifier(csvStageTable)
	if _, err := backend.Execute("COPY " + raw + " TO '" + escapeLiteral(tmp.Name()) + "' " + csvParquetOptions(gen)); err != nil {
		return err
	}
	if !gen.Matches() {
		return ErrSourceChanged
	}
	if err := os.Rename(tmp.Name(), target); err != nil {
		return err
	}
	removeObsoleteGenerations(dir, gen)
	return nil
}

func switchToParquet(backend sql.Backend, table, target string) error {
	raw := quoteIdentifier(csvStageTable)
	if err := createParquetViewWithDerivedTimeColumns(backend, table, target); err != nil {
		return err
	}
	_, err := backend.Execute("DROP TABLE " + raw)
	return err
}
