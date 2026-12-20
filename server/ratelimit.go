package main

import (
	"context"
	"log"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// pairLimit is the count of refused attempts of one user from one address in a window.
	pairLimit = 3
	// maxAddressLimit is the ceiling for one address as a whole.
	maxAddressLimit = 10 * pairLimit
	failureWindow   = 10 * time.Minute
	maxAddresses    = 10000
)

// addressKey is what attempts are counted by. One IPv6 client holds a whole /64, so that is one key.
func addressKey(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil || addr.Unmap().Is4() {
		return strings.TrimPrefix(ip, "::ffff:")
	}
	prefix, err := addr.Prefix(64)
	if err != nil {
		return ip
	}
	return prefix.String()
}

// addressHash is what a session remembers of its address. The prefix keeps it apart from the visitor statistic.
func (a *App) addressHash(r *http.Request) string {
	return hashVisitor(a.cfg.IPHashKey, "session:"+addressKey(clientIP(r)))
}

// counter counts per key in fixed windows, in memory.
// ponytail: a fixed window allows twice the limit across its edge; a sliding window if that matters.
type counter struct {
	mu    sync.Mutex
	start time.Time
	n     map[string]int
}

func (c *counter) roll(now time.Time) {
	if start := now.Truncate(failureWindow); !start.Equal(c.start) {
		c.start, c.n = start, map[string]int{}
	}
}

func (c *counter) add(key string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.roll(now)
	if _, known := c.n[key]; !known && len(c.n) >= maxAddresses {
		// Forget those below the limit: reaching the size must neither unblock nor refuse anyone else.
		for k, n := range c.n {
			if n < pairLimit {
				delete(c.n, k)
			}
		}
		if len(c.n) >= maxAddresses {
			return
		}
	}
	c.n[key]++
}

func (c *counter) get(key string, now time.Time) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.roll(now)
	return c.n[key]
}

func pairKey(address string, userID int64) string {
	return address + " " + strconv.FormatInt(userID, 10)
}

// refused records one refused sign-in, invite or confirmation. userID is the user it was for, 0 if none.
func (a *App) refused(r *http.Request, userID int64) {
	address, now := addressKey(clientIP(r)), a.store.now()
	a.failures.add(address, now)
	if userID != 0 {
		a.pairFailures.add(pairKey(address, userID), now)
	}
}

// userBlocked reports whether this user had too many refused attempts from this address.
func (a *App) userBlocked(r *http.Request, userID int64) bool {
	return a.pairFailures.get(pairKey(addressKey(clientIP(r)), userID), a.store.now()) >= pairLimit
}

// addressBlocked allows 3 refused attempts, and 3 more for each user signed in from the address.
func (a *App) addressBlocked(ctx context.Context, r *http.Request) bool {
	n := a.failures.get(addressKey(clientIP(r)), a.store.now())
	if n < pairLimit { // the usual case needs no query
		return false
	}
	users, err := a.store.usersAtAddress(ctx, a.addressHash(r))
	if err != nil {
		log.Printf("users at address: %v", err) // the stranger's limit applies
	}
	return n >= min(pairLimit*(1+users), maxAddressLimit)
}

func (s *Store) usersAtAddress(ctx context.Context, hash string) (int, error) {
	if hash == "" {
		return 0, nil
	}
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT user_id) FROM sessions WHERE address_hash = $1 AND expires_at > $2`, hash, s.now().Unix()).Scan(&n)
	return n, err
}

func tooMany(w http.ResponseWriter) {
	jsonError(w, http.StatusTooManyRequests, "too_many", "Zu viele Fehlversuche. Bitte in zehn Minuten erneut versuchen.")
}

// maxAuthBody bounds a passkey answer. The library itself reads a body of any size.
const maxAuthBody = 64 << 10

// limitAuth guards sign-in, registration and account changes.
func (a *App) limitAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		guarded := strings.HasPrefix(r.URL.Path, "/api/webauthn/") ||
			((strings.HasPrefix(r.URL.Path, "/api/users") || strings.HasPrefix(r.URL.Path, "/api/account")) && r.Method != http.MethodGet)
		if guarded {
			r.Body = http.MaxBytesReader(w, r.Body, maxAuthBody)
			if a.addressBlocked(r.Context(), r) {
				tooMany(w)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
