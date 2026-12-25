package web

import (
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// limiter allows each key a burst of events and then a steady rate.
type limiter struct {
	every time.Duration
	burst int

	mu      sync.Mutex
	entries map[string]*limitEntry
	swept   time.Time
}

type limitEntry struct {
	*rate.Limiter
	used time.Time
}

func newLimiter(burst int, every time.Duration) *limiter {
	return &limiter{every: every, burst: burst, entries: map[string]*limitEntry{}, swept: time.Now()}
}

func (l *limiter) allow(key string) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	// An entry unused for this long is full again, so forgetting it changes
	// nothing except memory use.
	if full := l.every * time.Duration(l.burst); now.Sub(l.swept) > full {
		for key, entry := range l.entries {
			if now.Sub(entry.used) > full {
				delete(l.entries, key)
			}
		}
		l.swept = now
	}
	entry, ok := l.entries[key]
	if !ok {
		entry = &limitEntry{Limiter: rate.NewLimiter(rate.Every(l.every), l.burst)}
		l.entries[key] = entry
	}
	entry.used = now
	return entry.AllowN(now, 1)
}

// clientIP finds who sent a request. X-Forwarded-For is only believed when it
// was added by a proxy we trust; otherwise anyone could pick their own address
// and walk around the rate limits.
func clientIP(r *http.Request, trusted []netip.Prefix) netip.Addr {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	isTrusted := func(ip netip.Addr) bool {
		for _, prefix := range trusted {
			if prefix.Contains(ip) {
				return true
			}
		}
		return false
	}
	ip := peer.Addr().Unmap()
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0 && isTrusted(ip); i-- {
		hop, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		ip = hop.Unmap()
	}
	return ip
}

// limitKey groups IPv6 addresses by /64, since one household has them all.
func limitKey(ip netip.Addr) string {
	if ip.Is6() {
		if prefix, err := ip.Prefix(64); err == nil {
			return prefix.String()
		}
	}
	return ip.String()
}

// oneAtATime lets each user have a limited number of some activity in progress.
type oneAtATime struct {
	mu    sync.Mutex
	count map[int64]int
	limit int
}

func (o *oneAtATime) start(user int64) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.count == nil {
		o.count = map[int64]int{}
	}
	if o.count[user] >= o.limit {
		return false
	}
	o.count[user]++
	return true
}

func (o *oneAtATime) done(user int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.count[user]--; o.count[user] <= 0 {
		delete(o.count, user)
	}
}
