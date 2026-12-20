package execute

import (
	"bytes"
	"log"
	"runtime"
	"sync"
	"time"

	"piv/internal/xmla/soap"
)

type directBinXMLTileResult struct {
	seq          int
	buffer       *bytes.Buffer
	encode       time.Duration
	byteWait     time.Duration
	readyAt      time.Time
	err          error
	itemFrom     int
	itemTo       int
	limitedBytes int
}

const directBinXMLTileBufferMaxCap = 32 * 1024 * 1024

var directBinXMLTileBufferPool = sync.Pool{
	New: func() any {
		return &bytes.Buffer{}
	},
}

func directEmitParallelBinXMLTiles(
	parent *soap.DirectBinXMLWriter,
	kind string,
	total int,
	renderOpts renderOptions,
	encodeRange func(*soap.DirectBinXMLWriter, int, int) error,
) (bool, error) {
	if parent == nil || total <= 0 || encodeRange == nil {
		return false, nil
	}
	if !envBool("PIV_XMLA_BINXML_PARALLEL_TILES", true) {
		return false, nil
	}
	minItems := envInt("PIV_XMLA_BINXML_TILE_MIN_ITEMS", 65536, 1)
	if total < minItems {
		return false, nil
	}
	tileItems := envInt("PIV_XMLA_BINXML_TILE_ITEMS", 4096, 1)
	tileCount := (total + tileItems - 1) / tileItems
	if tileCount < 2 {
		return false, nil
	}
	workers := directBinXMLTileWorkers(tileCount)
	if workers < 2 {
		return false, nil
	}
	if err := renderOpts.checkCancelled(); err != nil {
		return true, err
	}

	state := parent.FragmentState()
	if err := parent.FlushBuffered(); err != nil {
		return true, err
	}

	wallStart := time.Now()
	limiter := newDirectBinXMLTileByteLimiter(128 * 1024 * 1024)
	jobs := make(chan int)
	results := make(chan directBinXMLTileResult, workers*2)
	var wg sync.WaitGroup
	for workerID := 0; workerID < workers; workerID++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for seq := range jobs {
				from := seq * tileItems
				to := from + tileItems
				if to > total {
					to = total
				}
				start := time.Now()
				buf := directBinXMLTileBufferPool.Get().(*bytes.Buffer)
				buf.Reset()
				fw := soap.NewDirectBinXMLFragmentWriter(buf, state)
				err := renderOpts.checkCancelled()
				if err == nil {
					err = encodeRange(fw, from, to)
				}
				if flushErr := fw.Flush(); err == nil {
					err = flushErr
				}
				limitedBytes := 0
				byteWait := time.Duration(0)
				if err == nil {
					limitedBytes = buf.Len()
					byteWait = limiter.acquire(limitedBytes)
				}
				results <- directBinXMLTileResult{
					seq:          seq,
					buffer:       buf,
					encode:       time.Since(start),
					byteWait:     byteWait,
					readyAt:      time.Now(),
					err:          err,
					itemFrom:     from,
					itemTo:       to,
					limitedBytes: limitedBytes,
				}
			}
		}()
	}
	go func() {
		for seq := 0; seq < tileCount; seq++ {
			jobs <- seq
		}
		close(jobs)
		wg.Wait()
		close(results)
	}()

	pending := make(map[int]directBinXMLTileResult, workers*2)
	next := 0
	var firstErr error
	var encodeTotal time.Duration
	var maxTile time.Duration
	var byteWaitTotal time.Duration
	var waitTotal time.Duration
	var writeTotal time.Duration
	var payloadBytes int
	for result := range results {
		if result.encode > maxTile {
			maxTile = result.encode
		}
		encodeTotal += result.encode
		byteWaitTotal += result.byteWait
		if result.err != nil && firstErr == nil {
			firstErr = result.err
		}
		if firstErr != nil {
			directReleaseBinXMLTileResult(limiter, result)
			directReleasePendingBinXMLTileResults(limiter, pending)
			continue
		}
		pending[result.seq] = result
		for {
			ready, ok := pending[next]
			if !ok {
				break
			}
			delete(pending, next)
			waitTotal += time.Since(ready.readyAt)
			writeStart := time.Now()
			readyBytes := ready.buffer.Bytes()
			if err := parent.WriteRawFragment(readyBytes); err != nil {
				directReleaseBinXMLTileResult(limiter, ready)
				firstErr = err
				directReleasePendingBinXMLTileResults(limiter, pending)
				break
			}
			writeTotal += time.Since(writeStart)
			payloadBytes += len(readyBytes)
			directReleaseBinXMLTileResult(limiter, ready)
			next++
		}
	}
	directReleasePendingBinXMLTileResults(limiter, pending)
	if directBinXMLTileLogEnabled() {
		log.Printf(
			"XMLA binxml_tile_detail kind=%s items=%d tiles=%d workers=%d tile_items=%d bytes=%d max_inflight_bytes=%d max_observed_inflight_bytes=%d encode_sum_ms=%.1f max_tile_ms=%.1f byte_wait_ms=%.1f ordered_wait_ms=%.1f write_ms=%.1f wall_ms=%.1f",
			kind,
			total,
			tileCount,
			workers,
			tileItems,
			payloadBytes,
			limiter.limitBytes,
			limiter.maxObserved(),
			float64(encodeTotal.Microseconds())/1000.0,
			float64(maxTile.Microseconds())/1000.0,
			float64(byteWaitTotal.Microseconds())/1000.0,
			float64(waitTotal.Microseconds())/1000.0,
			float64(writeTotal.Microseconds())/1000.0,
			float64(time.Since(wallStart).Microseconds())/1000.0,
		)
	}
	if firstErr != nil {
		return true, firstErr
	}
	return true, nil
}

func directReleaseBinXMLTileResult(limiter *directBinXMLTileByteLimiter, result directBinXMLTileResult) {
	if limiter != nil && result.limitedBytes > 0 {
		limiter.release(result.limitedBytes)
	}
	directReleaseBinXMLTileBuffer(result.buffer)
}

func directReleasePendingBinXMLTileResults(limiter *directBinXMLTileByteLimiter, pending map[int]directBinXMLTileResult) {
	for seq, result := range pending {
		directReleaseBinXMLTileResult(limiter, result)
		delete(pending, seq)
	}
}

func directReleaseBinXMLTileBuffer(buf *bytes.Buffer) {
	if buf == nil {
		return
	}
	if buf.Cap() > directBinXMLTileBufferMaxCap {
		*buf = bytes.Buffer{}
	} else {
		buf.Reset()
	}
	directBinXMLTileBufferPool.Put(buf)
}

func directBinXMLTileWorkers(tileCount int) int {
	workers := envInt("PIV_XMLA_BINXML_TILE_WORKERS", 0, 0)
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0) / 4
		if workers < 2 {
			workers = 2
		}
		if workers > 4 {
			workers = 4
		}
	}
	if workers > tileCount {
		workers = tileCount
	}
	return workers
}

func directBinXMLTileLogEnabled() bool {
	return envBool("PIV_XMLA_BINXML_TILE_LOG", false) || envBool("PIV_XMLA_LOG_EXECUTE_STAGES", false)
}

type directBinXMLTileByteLimiter struct {
	limitBytes  int
	mu          sync.Mutex
	cond        *sync.Cond
	inFlight    int
	maxInFlight int
}

func newDirectBinXMLTileByteLimiter(limitBytes int) *directBinXMLTileByteLimiter {
	if limitBytes <= 0 {
		return nil
	}
	limiter := &directBinXMLTileByteLimiter{limitBytes: limitBytes}
	limiter.cond = sync.NewCond(&limiter.mu)
	return limiter
}

func (l *directBinXMLTileByteLimiter) acquire(bytes int) time.Duration {
	if l == nil || bytes <= 0 {
		return 0
	}
	start := time.Now()
	l.mu.Lock()
	for l.inFlight > 0 && l.inFlight+bytes > l.limitBytes {
		l.cond.Wait()
	}
	l.inFlight += bytes
	if l.inFlight > l.maxInFlight {
		l.maxInFlight = l.inFlight
	}
	l.mu.Unlock()
	return time.Since(start)
}

func (l *directBinXMLTileByteLimiter) release(bytes int) {
	if l == nil || bytes <= 0 {
		return
	}
	l.mu.Lock()
	l.inFlight -= bytes
	if l.inFlight < 0 {
		l.inFlight = 0
	}
	l.mu.Unlock()
	l.cond.Broadcast()
}

func (l *directBinXMLTileByteLimiter) maxObserved() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.maxInFlight
}
