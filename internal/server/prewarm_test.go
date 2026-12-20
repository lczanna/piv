package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"piv/internal/xmla"
)

type prewarmDispatcher struct {
	*xmla.Dispatcher
	paths []string
}

func (d *prewarmDispatcher) Prewarm(path string) error {
	d.paths = append(d.paths, path)
	return nil
}

func TestHandlePrewarm(t *testing.T) {
	fake := &prewarmDispatcher{Dispatcher: xmla.NewDispatcher(nil, nil)}
	s := New("127.0.0.1:0", fake)

	post := func(contentType string, body string) int {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:19840/prewarm", strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:5000"
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		rec := httptest.NewRecorder()
		localOnlyHandler(http.HandlerFunc(s.handlePrewarm)).ServeHTTP(rec, req)
		return rec.Code
	}

	if code := post("application/json", `{"path":"C:\\data\\sales.csv"}`); code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", code)
	}
	if len(fake.paths) != 1 || fake.paths[0] != `C:\data\sales.csv` {
		t.Fatalf("unexpected prewarm paths: %#v", fake.paths)
	}
	// Form posts (no preflight) must not be able to trigger loads.
	if code := post("application/x-www-form-urlencoded", `path=x`); code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for form posts, got %d", code)
	}
	if code := post("application/json", `{}`); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for a missing path, got %d", code)
	}

	plain := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:19840/prewarm", strings.NewReader(`{"path":"x.csv"}`))
	req.RemoteAddr = "127.0.0.1:5000"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	plain.handlePrewarm(rec, req)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("expected 501 when the dispatcher cannot prewarm, got %d", rec.Code)
	}
}
