package xmla

import (
	"os"
	"strings"

	"github.com/google/uuid"
)

func (d *Dispatcher) resolveSession(req *ParsedRequest) string {
	forced := strings.ToUpper(strings.TrimSpace(os.Getenv("PIV_XMLA_FIXED_SESSION_ID")))
	if req.HasBeginSession {
		if forced != "" {
			d.sessionMu.Lock()
			d.sessions[forced] = true
			d.sessionMu.Unlock()
			return forced
		}
		sid := strings.ToUpper(uuid.NewString())
		d.sessionMu.Lock()
		d.sessions[sid] = true
		d.sessionMu.Unlock()
		return sid
	}
	if sid := strings.TrimSpace(req.SessionID); sid != "" {
		if forced != "" {
			sid = forced
		}
		d.sessionMu.RLock()
		_, ok := d.sessions[sid]
		d.sessionMu.RUnlock()
		if !ok {
			d.sessionMu.Lock()
			d.sessions[sid] = true
			d.sessionMu.Unlock()
		}
		return sid
	}
	return ""
}
