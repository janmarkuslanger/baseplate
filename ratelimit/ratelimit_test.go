package ratelimit

import (
	"fmt"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newLimiter() (*Limiter, *clock) {
	c := &clock{t: time.Unix(1_700_000_000, 0)}
	return &Limiter{Now: c.now}, c
}

func TestAllowLimitsPerKey(t *testing.T) {
	l, _ := newLimiter()
	for i := range 3 {
		if !l.Allow("a", 3, time.Minute) {
			t.Fatalf("attempt %d rejected", i+1)
		}
	}
	if l.Allow("a", 3, time.Minute) {
		t.Fatal("4th attempt allowed")
	}
	if !l.Allow("b", 3, time.Minute) {
		t.Fatal("other key limited")
	}
}

func TestAllowSlidesWindow(t *testing.T) {
	l, c := newLimiter()
	l.Allow("a", 2, time.Minute)
	c.t = c.t.Add(30 * time.Second)
	l.Allow("a", 2, time.Minute)
	if l.Allow("a", 2, time.Minute) {
		t.Fatal("limit not reached")
	}
	c.t = c.t.Add(31 * time.Second) // first attempt left the window
	if !l.Allow("a", 2, time.Minute) {
		t.Fatal("expired attempt still counted")
	}
	if l.Allow("a", 2, time.Minute) {
		t.Fatal("window must still hold two attempts")
	}
}

func TestRejectedAttemptsAreNotRecorded(t *testing.T) {
	l, c := newLimiter()
	l.Allow("a", 1, time.Minute)
	for range 5 {
		c.t = c.t.Add(10 * time.Second)
		l.Allow("a", 1, time.Minute)
	}
	c.t = c.t.Add(11 * time.Second) // 61s after the only recorded attempt
	if !l.Allow("a", 1, time.Minute) {
		t.Fatal("rejected attempts kept the key locked")
	}
}

func TestReset(t *testing.T) {
	l, _ := newLimiter()
	l.Allow("a", 1, time.Minute)
	l.Reset("a")
	if !l.Allow("a", 1, time.Minute) {
		t.Fatal("reset key still limited")
	}
}

func TestExpiredKeysAreDropped(t *testing.T) {
	l, c := newLimiter()
	for i := range 1000 {
		l.Allow(fmt.Sprint("client-", i), 5, time.Minute)
	}
	c.t = c.t.Add(2 * time.Minute)
	l.Allow("new", 5, time.Minute)
	if n := len(l.hits); n != 1 {
		t.Fatalf("%d keys kept after their window, want 1", n)
	}
}

func TestActiveKeysSurviveSweep(t *testing.T) {
	l, c := newLimiter()
	l.Allow("old", 1, time.Minute)
	c.t = c.t.Add(50 * time.Second)
	l.Allow("active", 1, time.Minute)
	c.t = c.t.Add(20 * time.Second) // sweep: "old" expired, "active" not
	l.Allow("x", 1, time.Minute)
	if _, ok := l.hits["old"]; ok {
		t.Error("expired key kept")
	}
	if l.Allow("active", 1, time.Minute) {
		t.Error("sweep dropped an active key's attempts")
	}
}

func TestIPv6KeysShareTheirSlash64(t *testing.T) {
	l, _ := newLimiter()
	if !l.Allow("2001:db8:1:2::1", 1, time.Minute) {
		t.Fatal("first attempt rejected")
	}
	if l.Allow("2001:db8:1:2:ffff:ffff:ffff:ffff", 1, time.Minute) {
		t.Error("another address in the same /64 got its own limit")
	}
	if !l.Allow("2001:db8:1:3::1", 1, time.Minute) {
		t.Error("an address in another /64 shares the limit")
	}
	l.Reset("2001:db8:1:2::42")
	if !l.Allow("2001:db8:1:2::1", 1, time.Minute) {
		t.Error("Reset did not clear the /64")
	}
}

func TestIPv4KeysAreNotGrouped(t *testing.T) {
	l, _ := newLimiter()
	for _, key := range []string{"203.0.113.1", "203.0.113.2", "::ffff:203.0.113.3", "::ffff:203.0.113.4", "not-an-ip"} {
		if !l.Allow(key, 1, time.Minute) {
			t.Errorf("%s shares a limit with another key", key)
		}
	}
}

func TestKeysAreBounded(t *testing.T) {
	l, c := newLimiter()
	l.MaxKeys = 100
	for i := range 1000 {
		l.Allow(fmt.Sprint("client-", i), 5, time.Minute)
	}
	if n := len(l.hits); n > 100 {
		t.Fatalf("%d keys kept, want at most 100", n)
	}
	if l.Allow("new", 5, time.Minute) {
		t.Error("new key allowed while the table is full of active keys")
	}
	if !l.Allow("client-0", 5, time.Minute) {
		t.Error("known key rejected while the table is full")
	}
	c.t = c.t.Add(2 * time.Minute)
	if !l.Allow("new", 5, time.Minute) {
		t.Error("new key rejected after the old keys expired")
	}
}

func TestReleaseTakesBackOneAttempt(t *testing.T) {
	l, _ := newLimiter()
	for range 3 {
		l.Allow("a", 3, time.Minute)
	}
	l.Release("a")
	if !l.Allow("a", 3, time.Minute) {
		t.Fatal("released attempt still counted")
	}
	if l.Allow("a", 3, time.Minute) {
		t.Fatal("Release forgot the earlier attempts")
	}
	l.Release("unknown") // no attempts: nothing to do
	l.Allow("b", 1, time.Minute)
	l.Release("b")
	if _, ok := l.hits["b"]; ok {
		t.Error("key without attempts kept")
	}
}
