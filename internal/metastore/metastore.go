// Package metastore is the small shared contract for Piv's persisted
// ranking payloads. filecube writes them; filecube and execute read them.
// It exists so execute can read rankings without importing filecube.
package metastore

import (
	"encoding/json"
	"os"
	"strings"
	"sync"
)

// TopValue is one ranked member of a column.
type TopValue struct {
	Value string `json:"value"`
	Count int64  `json:"count"`
	// Sums carries SUM(<numeric column>) for rows in this group, keyed by
	// column name, for the leading entries of a ranking.
	Sums map[string]float64 `json:"sums,omitempty"`
}

// RankingPayload is one persisted ranking file.
type RankingPayload struct {
	Generation string     `json:"generation"`
	Column     string     `json:"column"`
	Values     []TopValue `json:"values"`
}

// rankingCache shares decoded payloads across opens in this process. Payload
// files are immutable (generation-named), so path+generation is the key.
var rankingCache = struct {
	sync.Mutex
	entries map[string][]TopValue
	order   []string
}{entries: map[string][]TopValue{}}

const rankingCacheMaxEntries = 32

// LoadRankingFile reads one ranking payload and checks that it belongs to
// the expected generation. ok=false means missing, unreadable, or another
// generation; callers then use live SQL on the current relation.
func LoadRankingFile(path string, generation string) ([]TopValue, bool) {
	if strings.TrimSpace(path) == "" {
		return nil, false
	}
	key := path + "|" + generation
	rankingCache.Lock()
	if values, ok := rankingCache.entries[key]; ok {
		rankingCache.Unlock()
		return values, true
	}
	rankingCache.Unlock()
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var payload RankingPayload
	if err := json.Unmarshal(data, &payload); err != nil || payload.Generation != generation {
		return nil, false
	}
	rankingCache.Lock()
	if _, exists := rankingCache.entries[key]; !exists {
		if len(rankingCache.order) >= rankingCacheMaxEntries {
			delete(rankingCache.entries, rankingCache.order[0])
			rankingCache.order = rankingCache.order[1:]
		}
		rankingCache.order = append(rankingCache.order, key)
	}
	rankingCache.entries[key] = payload.Values
	rankingCache.Unlock()
	return payload.Values, true
}
