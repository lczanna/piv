package xmla

import (
	"context"
	"fmt"
	"hash/fnv"

	"piv/internal/xmla/execute"
)

func (d *Dispatcher) scheduleExecutePrewarm(req *ParsedRequest, sessionID string) {
	if !d.prewarmEnabled {
		return
	}
	candidates := d.Execute.PredictivePrewarmStatements(req.Statement, d.prewarmMembersPerAxis)
	if len(candidates) == 0 {
		return
	}
	maxCandidates := d.prewarmMaxCandidates
	if maxCandidates <= 0 {
		return
	}
	if maxCandidates > len(candidates) {
		maxCandidates = len(candidates)
	}
	for _, candidate := range candidates[:maxCandidates] {
		format := req.Format
		properties := cloneStringMap(req.Properties)
		cacheKey := d.executeCacheKeyFromParts(sessionID, format, candidate)
		if cacheKey == "" {
			continue
		}
		if _, ok := d.getCachedExecute(cacheKey); ok {
			continue
		}

		digest := prewarmDigest(candidate + "|" + format + "|" + sessionID)
		d.prewarmMu.Lock()
		if _, exists := d.prewarmInFlight[digest]; exists {
			d.prewarmMu.Unlock()
			continue
		}
		d.prewarmInFlight[digest] = struct{}{}
		d.prewarmMu.Unlock()

		go func(statement string, fmtValue string, props map[string]string, key string, token uint64) {
			d.acquirePrewarmSlot()
			defer func() {
				d.releasePrewarmSlot()
				d.prewarmMu.Lock()
				delete(d.prewarmInFlight, token)
				d.prewarmMu.Unlock()
			}()
			out, err := d.Execute.HandleBody(execute.Request{
				Context:    context.Background(),
				Statement:  statement,
				Format:     fmtValue,
				Properties: props,
			})
			if err != nil || len(out) == 0 || !d.shouldCachePrewarmPayload(len(out)) {
				return
			}
			d.setCachedExecute(key, statement, out)
		}(candidate, format, properties, cacheKey, digest)
	}
}

// InitialPrewarm seeds cache with baseline collapsed statements.
func (d *Dispatcher) InitialPrewarm() {
	if !envBool("PIV_EXECUTE_INITIAL_PREWARM_ENABLED", true) {
		return
	}
	limit := envInt("PIV_EXECUTE_INITIAL_PREWARM_MAX_STATEMENTS", 4)
	if limit <= 0 {
		return
	}
	statements := d.initialCollapsedStatements()
	if len(statements) == 0 {
		return
	}
	if len(statements) > limit {
		statements = statements[:limit]
	}

	for _, statement := range statements {
		cacheKey := d.executeCacheKeyFromParts("", "Native", statement)
		if cacheKey == "" {
			continue
		}
		if _, ok := d.getCachedExecute(cacheKey); ok {
			continue
		}

		digest := prewarmDigest(statement + "|native|global")
		d.prewarmMu.Lock()
		if _, exists := d.prewarmInFlight[digest]; exists {
			d.prewarmMu.Unlock()
			continue
		}
		d.prewarmInFlight[digest] = struct{}{}
		d.prewarmMu.Unlock()

		go func(mdxStatement string, key string, token uint64) {
			d.acquirePrewarmSlot()
			defer func() {
				d.releasePrewarmSlot()
				d.prewarmMu.Lock()
				delete(d.prewarmInFlight, token)
				d.prewarmMu.Unlock()
			}()
			out, err := d.Execute.HandleBody(execute.Request{
				Context:    context.Background(),
				Statement:  mdxStatement,
				Format:     "Native",
				Properties: map[string]string{},
			})
			if err != nil || len(out) == 0 || !d.shouldCachePrewarmPayload(len(out)) {
				return
			}
			d.setCachedExecute(key, mdxStatement, out)
		}(statement, cacheKey, digest)
	}
}

func (d *Dispatcher) initialCollapsedStatements() []string {
	if d.Config == nil {
		return nil
	}
	out := []string{}
	seen := map[string]struct{}{}
	for _, cube := range d.Config.Cubes {
		if len(cube.Measures) == 0 {
			continue
		}
		measureName := cube.Measures[0].Name
		cubeName := cube.Name
		base := CollapseMDXWhitespace(
			fmt.Sprintf(
				"SELECT {[Measures].[%s]} ON COLUMNS FROM [%s] CELL PROPERTIES VALUE, FORMATTED_VALUE, FORMAT_STRING",
				measureName,
				cubeName,
			),
		)
		if base != "" {
			if _, ok := seen[base]; !ok {
				seen[base] = struct{}{}
				out = append(out, base)
			}
		}
		if len(cube.Dimensions) > 0 && len(cube.Dimensions[0].Hierarchy) > 0 {
			dim := cube.Dimensions[0]
			level := dim.Hierarchy[0]
			stmt := CollapseMDXWhitespace(
				fmt.Sprintf(
					"SELECT NON EMPTY Hierarchize(AddCalculatedMembers({[Measures].[%s]})) ON COLUMNS, NON EMPTY Hierarchize(AddCalculatedMembers({[%s].[%s].[All]})) ON ROWS FROM [%s] CELL PROPERTIES VALUE, FORMATTED_VALUE, FORMAT_STRING",
					measureName,
					dim.Name,
					level.Name,
					cubeName,
				),
			)
			if stmt != "" {
				if _, ok := seen[stmt]; !ok {
					seen[stmt] = struct{}{}
					out = append(out, stmt)
				}
			}
		}
	}
	return out
}

func prewarmDigest(value string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(value))
	return h.Sum64()
}

func (d *Dispatcher) acquirePrewarmSlot() {
	if d.prewarmSem == nil {
		return
	}
	d.prewarmSem <- struct{}{}
}

func (d *Dispatcher) releasePrewarmSlot() {
	if d.prewarmSem == nil {
		return
	}
	<-d.prewarmSem
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return map[string]string{}
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (d *Dispatcher) shouldCachePrewarmPayload(payloadSize int) bool {
	if d.prewarmMaxPayloadBytes > 0 && payloadSize > d.prewarmMaxPayloadBytes {
		return false
	}
	return d.shouldCacheExecutePayload(payloadSize)
}
