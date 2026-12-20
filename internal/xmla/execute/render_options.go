package execute

import (
	"container/list"
	"context"
	"strings"
	"sync"
	"time"

	"piv/internal/datalimit"
	"piv/internal/envutil"
)

const (
	defaultAxis1FragmentCacheSize     = 2
	defaultAxis1FragmentCacheMaxBytes = 128 * 1024 * 1024
)

type renderOptions struct {
	normalizeAxis       bool
	drill               *drillOptimizer
	Context             context.Context
	NativeBytesResponse bool
	RawAxisXML          bool
	OrderAlignedLookup  bool
	VisibleRowLimit     int
	// VisibleColumnLimit, when > 0, is a smaller default window for the
	// column axis (opt-in PIV_DATA_LIMIT_VISIBLE_COLUMNS). Excel's cost on
	// wide layouts is driven by visible columns; rows keep VisibleRowLimit.
	// Explicit Data Limit selections (Top N, Full data) always take
	// precedence over it.
	VisibleColumnLimit int
	Timing             *renderStageTimings

	Axis1FragmentCacheSize     int
	Axis1FragmentCacheMaxBytes int
	Axis1FragmentCache         *axis1FragmentCache
}

type renderStageTimings struct {
	LayoutTotal     time.Duration
	AxisTupleBuild  time.Duration
	RowDisplayInfo  time.Duration
	DataLimitApply  time.Duration
	CellEval        time.Duration
	FullCellEval    time.Duration
	VisibleCellEval time.Duration
	OthersAggregate time.Duration

	Axis0Full    int
	Axis1Full    int
	Axis0Visible int
	Axis1Visible int
	HiddenTuples int

	DataLimitAxis string
	DataLimitFast bool
}

func (opts renderOptions) checkCancelled() error {
	if opts.Context == nil {
		return nil
	}
	return opts.Context.Err()
}

func loadRenderOptionsFromEnv(withCache bool) renderOptions {
	opts := renderOptions{
		NativeBytesResponse:    envBool("PIV_NATIVE_BYTES_RESPONSE", true),
		RawAxisXML:             envBool("PIV_RAW_AXIS_XML", true),
		OrderAlignedLookup:     envBool("PIV_ORDER_ALIGNED_LOOKUP", true),
		VisibleRowLimit:        datalimit.VisibleRowsFromEnv(),
		VisibleColumnLimit:     envInt("PIV_DATA_LIMIT_VISIBLE_COLUMNS", 0, 0),
		Axis1FragmentCacheSize: envInt("PIV_AXIS1_FRAGMENT_CACHE_SIZE", defaultAxis1FragmentCacheSize, 0),
		Axis1FragmentCacheMaxBytes: envInt(
			"PIV_AXIS1_FRAGMENT_CACHE_MAX_BYTES",
			defaultAxis1FragmentCacheMaxBytes,
			0,
		),
	}
	if withCache && opts.Axis1FragmentCacheSize > 0 && opts.Axis1FragmentCacheMaxBytes > 0 {
		opts.Axis1FragmentCache = newAxis1FragmentCache(opts.Axis1FragmentCacheSize, opts.Axis1FragmentCacheMaxBytes)
	}
	return opts
}

func resolveRenderOptions(overrides []*renderOptions) renderOptions {
	if len(overrides) > 0 && overrides[0] != nil {
		return *overrides[0]
	}
	return loadRenderOptionsFromEnv(false)
}

func envBool(name string, defaultValue bool) bool {
	return envutil.Bool(name, defaultValue)
}

func envInt(name string, defaultValue int, minValue int) int {
	return envutil.IntAtLeast(name, defaultValue, minValue)
}

type axis1FragmentCache struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int
	totalBytes int
	order      *list.List
	entries    map[string]*list.Element
}

type axis1FragmentCacheEntry struct {
	key   string
	value string
	size  int
}

func newAxis1FragmentCache(maxEntries int, maxBytes int) *axis1FragmentCache {
	if maxEntries <= 0 || maxBytes <= 0 {
		return nil
	}
	return &axis1FragmentCache{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		order:      list.New(),
		entries:    map[string]*list.Element{},
	}
}

func (c *axis1FragmentCache) Get(key string) (string, bool) {
	if c == nil || strings.TrimSpace(key) == "" {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.entries[key]
	if !ok {
		return "", false
	}
	c.order.MoveToFront(elem)
	entry := elem.Value.(*axis1FragmentCacheEntry)
	return entry.value, true
}

func (c *axis1FragmentCache) Put(key string, value string) {
	if c == nil || strings.TrimSpace(key) == "" || value == "" {
		return
	}
	entrySize := len(value)
	if entrySize > c.maxBytes {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if elem, ok := c.entries[key]; ok {
		entry := elem.Value.(*axis1FragmentCacheEntry)
		c.totalBytes += entrySize - entry.size
		entry.value = value
		entry.size = entrySize
		c.order.MoveToFront(elem)
		c.evictLocked()
		return
	}

	elem := c.order.PushFront(&axis1FragmentCacheEntry{
		key:   key,
		value: value,
		size:  entrySize,
	})
	c.entries[key] = elem
	c.totalBytes += entrySize
	c.evictLocked()
}

func (c *axis1FragmentCache) evictLocked() {
	for len(c.entries) > c.maxEntries || c.totalBytes > c.maxBytes {
		tail := c.order.Back()
		if tail == nil {
			return
		}
		entry := tail.Value.(*axis1FragmentCacheEntry)
		delete(c.entries, entry.key)
		c.totalBytes -= entry.size
		c.order.Remove(tail)
	}
}

func (c *axis1FragmentCache) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

func (c *axis1FragmentCache) ByteSize() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.totalBytes
}
