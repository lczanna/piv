package xmla

import (
	"context"
	"strings"

	"piv/internal/xmla/execute"
)

func (d *Dispatcher) PrepareNativeExecuteStreamContext(ctx context.Context, payload []byte, preferBinary bool) (*execute.NativeExecuteStream, bool, error) {
	req, err := ParseSOAPRequest(payload)
	if err != nil {
		return nil, false, err
	}
	if !req.IsExecute || !strings.EqualFold(strings.TrimSpace(req.Format), "native") {
		return nil, false, nil
	}
	if strings.TrimSpace(req.Statement) != "" {
		if _, _, ok := DetectDMV(req.Statement); ok {
			return nil, false, nil
		}
	}
	sessionID := d.resolveSession(req)
	cacheKey := d.executeCacheKey(req, sessionID)
	if cacheKey != "" {
		if _, ok := d.getCachedExecute(cacheKey); ok {
			return nil, false, nil
		}
	}
	stream, err := d.Execute.PrepareNativeExecuteStream(execute.Request{
		Context:    ctx,
		SessionID:  sessionID,
		Statement:  req.Statement,
		Format:     req.Format,
		Properties: req.Properties,
	}, sessionID, preferBinary)
	if err != nil {
		return nil, true, err
	}
	d.scheduleExecutePrewarm(req, sessionID)
	return stream, true, nil
}
