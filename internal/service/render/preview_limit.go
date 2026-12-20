package render

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// Limits on the interactive personal-rules previews (context, check, and the
// check inside every save). Constants, not settings: they follow from what one
// preview costs, and an operator has no better number to give.
//
// Measured on the shipped template + default rule set (9.5k rules, 8 threads,
// BenchmarkPersonalRulesPreview): a Mihomo preview render is about 127 ms and
// 73 MB allocated, a sing-box one about 175 ms and 88 MB. A check renders both,
// so it costs about 0.3 s of one core and ~160 MB of transient garbage. That is
// the same order as a cold /sub render, which is why previews share the render
// semaphore instead of bypassing it.
const (
	// previewRefill is one token per 6 s (10 a minute): an editor that checks on
	// save, plus a few retries, never notices; 10 a minute is 5% of one core.
	previewRefill = 6 * time.Second
	// previewBurst lets a person save, fix and save again in a row.
	previewBurst = 3
	// previewQueueWait is how long a preview may wait for a slot. A preview is
	// something a person is waiting on and a render takes 0.3 s, so queueing a
	// few renders deep is kinder than failing at once; past a few seconds the
	// host is genuinely busy and a 429 with Retry-After is the honest answer.
	// A request that ends earlier still returns its own context error.
	previewQueueWait = 3 * time.Second
	// previewBucketIdle is how long an untouched full bucket is remembered.
	previewBucketIdle = 10 * time.Minute
)

// previewSlots is the share of the render semaphore previews may hold: half,
// and never all but zero of it. renderSlots() is at least 2, so the result is
// at most slots-1: a subscription render always has a slot that no preview can
// take (with 2 slots the cap is 1).
func previewSlots(total int) int { return max(1, total/2) }

// ErrPreviewBusy is returned when no preview slot freed up within
// previewQueueWait. It wraps domain.ErrResourceExhausted, which HTTP maps to 429.
var ErrPreviewBusy = fmt.Errorf("%w: previews are busy", domain.ErrResourceExhausted)

// acquirePreview takes a preview slot and then a global render slot, in that
// order everywhere so two previews cannot deadlock each other. The returned
// context carries the render slot like a /sub render does.
func (s *Service) acquirePreview(ctx context.Context) (context.Context, func(), error) {
	if s.previewSem == nil || s.renderSem == nil {
		return ctx, func() {}, nil
	}
	wctx, cancel := context.WithTimeout(ctx, previewQueueWait)
	defer cancel()
	busy := func() error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrPreviewBusy
	}
	select {
	case s.previewSem <- struct{}{}:
	case <-wctx.Done():
		return ctx, nil, busy()
	}
	slot := &renderSlot{sem: s.renderSem}
	if err := slot.acquire(wctx); err != nil {
		<-s.previewSem
		return ctx, nil, busy()
	}
	release := func() {
		slot.release()
		<-s.previewSem
	}
	return context.WithValue(ctx, renderSlotKey{}, slot), release, nil
}

type previewBuckets struct {
	mu sync.Mutex
	m  map[int64]*previewBucket
}

type previewBucket struct {
	tokens float64
	last   time.Time
}

func newPreviewBuckets() *previewBuckets { return &previewBuckets{m: map[int64]*previewBucket{}} }

// AllowPreview spends one of the user's preview tokens. When none is left it
// reports how long until one is.
func (s *Service) AllowPreview(userID int64) (retryAfter time.Duration, ok bool) {
	if s.previewBuckets == nil {
		return 0, true
	}
	now := s.now()
	b := s.previewBuckets
	b.mu.Lock()
	defer b.mu.Unlock()
	// Drop buckets nobody has touched for a while, so the map is bounded by the
	// people active in the last few minutes.
	if len(b.m) > 256 {
		for id, v := range b.m {
			if now.Sub(v.last) > previewBucketIdle {
				delete(b.m, id)
			}
		}
	}
	v := b.m[userID]
	if v == nil {
		v = &previewBucket{tokens: previewBurst, last: now}
		b.m[userID] = v
	}
	v.tokens = min(previewBurst, v.tokens+float64(now.Sub(v.last))/float64(previewRefill))
	v.last = now
	if v.tokens < 1 {
		return time.Duration((1 - v.tokens) * float64(previewRefill)), false
	}
	v.tokens--
	return 0, true
}
