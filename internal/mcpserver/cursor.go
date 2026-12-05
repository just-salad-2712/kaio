package mcpserver

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"

	"github.com/just-salad-2712/kaio/internal/doctor"
)

// cursor is the opaque nextCursor: the hash of the call's arguments (a
// cursor is only valid for the same call), the cached result it pages
// through, if any, and the offset of the next item.
type cursor struct {
	Key    string `json:"k"`
	ID     string `json:"i,omitempty"`
	Offset int    `json:"o"`
}

func encodeCursor(c cursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(s, key string) (cursor, error) {
	var c cursor
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(b, &c) != nil || c.Offset < 0 {
		return c, &Error{Code: EInvalidCursor, Message: "the cursor is not valid", Hint: "pass nextCursor unchanged, with the same other arguments"}
	}
	if c.Key != hashKey(key) {
		return c, &Error{Code: EInvalidCursor, Message: "the cursor belongs to a call with other arguments", Hint: "pass the same other arguments as the call that returned it"}
	}
	return c, nil
}

// Doctor reports are kept so that following cursors pages through one
// consistent run: every finding exactly once (spec 300 AC5).
const (
	reportTTL      = 10 * time.Minute
	maxReportsKept = 16
)

type cachedReport struct {
	rep *doctor.Report
	at  time.Time
}

type reportCache struct {
	mu   sync.Mutex
	now  func() time.Time
	reps map[string]cachedReport
}

func newReportCache(now func() time.Time) *reportCache {
	return &reportCache{now: now, reps: map[string]cachedReport{}}
}

func (c *reportCache) put(rep *doctor.Report) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expire()
	for len(c.reps) >= maxReportsKept {
		var oldest string
		for k, r := range c.reps {
			if oldest == "" || r.at.Before(c.reps[oldest].at) {
				oldest = k
			}
		}
		delete(c.reps, oldest)
	}
	c.reps[id] = cachedReport{rep: rep, at: c.now()}
	return id
}

func (c *reportCache) get(id string) *doctor.Report {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expire()
	return c.reps[id].rep
}

func (c *reportCache) expire() {
	for k, r := range c.reps {
		if c.now().Sub(r.at) > reportTTL {
			delete(c.reps, k)
		}
	}
}
