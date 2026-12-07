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
	s := l.Take(key)
	return s.OK, s.RetryAfter
}

// State is the answer of Take: whether the event may happen, and what is left
// for the key afterwards.
type State struct {
	OK bool
	// Remaining is how many more events may happen at once.
	Remaining int
	// RetryAfter is when the next event may happen, when OK is false.
	RetryAfter time.Duration
	// Reset is how long until the key may again make a full burst.
	Reset time.Duration
}

// Burst is the most events a key may make at once.
func (l *Limiter) Burst() int { return int(l.burst) }

// PerMinute is how many events a key may make in a minute.
func (l *Limiter) PerMinute() int { return int(l.perSecond*60 + 0.5) }

// Take takes one token for key if one is available, and reports what is left.
func (l *Limiter) Take(key string) State { return l.TakeN(key, 1) }

// TakeN takes n tokens for key at once if that many are available (M7-D13:
// the records of a batch). An n above the burst is never available.
func (l *Limiter) TakeN(key string, n int) State {
	cost := float64(max(n, 1))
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
				return State{RetryAfter: time.Minute, Reset: time.Minute}
			}
		}
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	} else {
		b.tokens = min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.perSecond)
		b.last = now
	}
	if b.tokens < cost {
		return State{
			RetryAfter: time.Duration((cost-b.tokens)/l.perSecond*float64(time.Second)) + time.Second,
			Reset:      l.untilFull(b),
		}
	}
	b.tokens -= cost
	return State{OK: true, Remaining: int(b.tokens), Reset: l.untilFull(b)}
}

// untilFull is how long the bucket takes to refill completely.
func (l *Limiter) untilFull(b *bucket) time.Duration {
	return time.Duration((l.burst - b.tokens) / l.perSecond * float64(time.Second))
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

// Burst64 is Burst as an int64.
func (l *Limiter) Burst64() int64 { return int64(l.burst) }
