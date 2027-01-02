// Package clickid makes the id a recorded click carries for conversion tracking (docs/CONVERSIONS.md).
//
// An id is a positive int64: the high 31 bits are the seconds since Epoch when the click happened, the low
// 32 bits are random. It is stored as click_event.click_id (BIGINT) and travels to the destination as
// lnk_cid=<base62>. The embedded time lets a lookup by id prune click_event's monthly partitions (the
// lookup asks for click_id = $id AND ts within a margin of Time(id)); the random half makes ids
// unguessable enough that a forged id practically never names a real click of the organization.
//
// Collisions: two clicks in the same second share an id with probability 1/2^32 per pair, which only
// matters for attribution when both clicks belong to the same organization (the lookup is per org).
package clickid

import (
	"crypto/rand"
	"encoding/binary"
	"strings"
	"time"
)

// Param is the query parameter the redirect adds to the destination.
const Param = "lnk_cid"

// Epoch is the zero of the embedded seconds (2025-01-01T00:00:00Z); 31 bits of seconds last until 2093.
var Epoch = time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

// Margin is how far from Time(id) a click's stored ts may be: the id is made just before the click row's
// timestamp is taken (on AWS in another process, after a queue), so the two differ by moments.
const Margin = time.Hour

const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// MaxLen is the longest encoded id (62^11 > 2^63).
const MaxLen = 11

// New returns a fresh id for a click at now.
func New(now time.Time) int64 {
	secs := now.Unix() - Epoch.Unix()
	if secs < 0 {
		secs = 0
	}
	secs &= 1<<31 - 1
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand never fails on supported platforms; a zero random half still yields a usable id
		b = [4]byte{}
	}
	return secs<<32 | int64(binary.BigEndian.Uint32(b[:]))
}

// Time is the second the click with this id happened.
func Time(id int64) time.Time {
	return Epoch.Add(time.Duration(id>>32) * time.Second)
}

// Format encodes an id as base62.
func Format(id int64) string {
	if id <= 0 {
		return ""
	}
	var buf [MaxLen]byte
	i := len(buf)
	for u := uint64(id); u > 0; u /= 62 {
		i--
		buf[i] = alphabet[u%62]
	}
	return string(buf[i:])
}

// Parse decodes a base62 id; ok is false for anything that isn't one (empty, too long, other characters,
// zero or out of range).
func Parse(s string) (id int64, ok bool) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > MaxLen {
		return 0, false
	}
	var u uint64
	for i := 0; i < len(s); i++ {
		d := strings.IndexByte(alphabet, s[i])
		if d < 0 {
			return 0, false
		}
		next := u*62 + uint64(d)
		if next/62 != u || next > 1<<63-1 { // overflow
			return 0, false
		}
		u = next
	}
	if u == 0 {
		return 0, false
	}
	return int64(u), true
}
