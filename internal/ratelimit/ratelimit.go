package ratelimit

import (
	"sync"
	"time"
)

// bucket is one token bucket. Tokens refill continuously up to burst.
type bucket struct {
	tokens float64
	last   time.Time
}

// Limiter is an in-memory token bucket per key, such as a client address. All
// state lives in this process, which is the whole deployment on a single node.
type Limiter struct {
	mu        sync.Mutex
	buckets   map[string]*bucket
	perSecond float64
	burst     float64
	now       func() time.Time
	lastSweep time.Time
}

// maxBuckets bounds memory when many distinct keys show up at once, for
// example during a scan. Beyond it, new keys are refused until the next sweep.
const maxBuckets = 100_000

// New creates a limiter granting perMinute events per key, with bursts up to
// burst. burst must be at least 1.
func New(perMinute, burst int) *Limiter {
	if burst < 1 {
		burst = 1
	}
	return &Limiter{
		buckets:   map[string]*bucket{},
		perSecond: float64(perMinute) / 60,
		burst:     float64(burst),
		now:       time.Now,
	}
}

// Allow takes one token for key if one is available. When it refuses,
// retryAfter says when the next token will be ready.
func (l *Limiter) Allow(key string) (ok bool, retryAfter time.Duration) {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()

	if now.Sub(l.lastSweep) > time.Minute {
		l.sweepLocked(now)
	}

	b, exists := l.buckets[key]
	if !exists {
		if len(l.buckets) >= maxBuckets {
			l.sweepLocked(now)
			if len(l.buckets) >= maxBuckets {
				return false, time.Minute
			}
		}
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	} else {
		b.tokens = min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.perSecond)
		b.last = now
	}
	if b.tokens < 1 {
		return false, time.Duration((1-b.tokens)/l.perSecond*float64(time.Second)) + time.Second
	}
	b.tokens--
	return true, 0
}

// sweepLocked drops buckets that have refilled completely.
func (l *Limiter) sweepLocked(now time.Time) {
	stale := time.Duration(l.burst / l.perSecond * float64(time.Second))
	for k, b := range l.buckets {
		if now.Sub(b.last) > stale {
			delete(l.buckets, k)
		}
	}
	l.lastSweep = now
}
