package execute

import (
	"testing"
	"time"
)

func TestDirectBinXMLTileByteLimiterBlocksUntilBudgetReleased(t *testing.T) {
	limiter := newDirectBinXMLTileByteLimiter(10)
	limiter.acquire(8)

	done := make(chan struct{})
	go func() {
		limiter.acquire(8)
		close(done)
	}()

	select {
	case <-done:
		t.Fatalf("expected second acquire to wait for byte budget")
	case <-time.After(25 * time.Millisecond):
	}

	limiter.release(8)

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatalf("expected second acquire to complete after release")
	}
	limiter.release(8)
	if got := limiter.maxObserved(); got != 8 {
		t.Fatalf("maxObserved() = %d, want 8", got)
	}
}

func TestDirectBinXMLTileByteLimiterAllowsOversizedTileWhenAlone(t *testing.T) {
	limiter := newDirectBinXMLTileByteLimiter(10)
	limiter.acquire(32)
	if got := limiter.maxObserved(); got != 32 {
		t.Fatalf("maxObserved() = %d, want oversized tile recorded", got)
	}
	limiter.release(32)
}
