package main

import (
	"testing"
	"time"
)

func TestLoginThrottle(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	throttle := newLoginThrottle(clock)

	const key = "192.0.2.10|ana"

	if !throttle.Allow(key) {
		t.Fatal("fresh key must be allowed")
	}

	for i := 0; i < loginMaxFailures-1; i++ {
		throttle.Fail(key)
	}
	if !throttle.Allow(key) {
		t.Fatalf("key must still be allowed after %d failures", loginMaxFailures-1)
	}

	throttle.Fail(key)
	if throttle.Allow(key) {
		t.Fatalf("key must be blocked after %d failures", loginMaxFailures)
	}

	now = now.Add(loginFailureWindow + time.Second)
	if !throttle.Allow(key) {
		t.Fatal("key must be allowed again after the window passes")
	}
}

func TestLoginThrottleSuccessClearsFailures(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	throttle := newLoginThrottle(func() time.Time { return now })

	const key = "192.0.2.10|ana"

	for i := 0; i < loginMaxFailures; i++ {
		throttle.Fail(key)
	}
	if throttle.Allow(key) {
		t.Fatal("key must be blocked")
	}

	throttle.Success(key)
	if !throttle.Allow(key) {
		t.Fatal("successful login must clear the counter")
	}
}

func TestLoginThrottleIsPerKey(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	throttle := newLoginThrottle(func() time.Time { return now })

	for i := 0; i < loginMaxFailures; i++ {
		throttle.Fail("192.0.2.10|ana")
	}

	if !throttle.Allow("192.0.2.10|bo") {
		t.Fatal("a different username must not be blocked")
	}
	if !throttle.Allow("192.0.2.11|ana") {
		t.Fatal("a different client must not be blocked")
	}
}

func TestLoginThrottleUnlock(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	throttle := newLoginThrottle(func() time.Time { return now })

	for _, key := range []string{"192.0.2.10|ana", "192.0.2.11|ana", "192.0.2.10|bo"} {
		for i := 0; i < loginMaxFailures; i++ {
			throttle.Fail(key)
		}
	}
	for i := 0; i < loginMaxFailures-1; i++ {
		throttle.Fail("192.0.2.12|cy")
	}

	if got := throttle.Unlock(" ANA "); got != 2 {
		t.Fatalf("unlock must clear every address for the user: want 2, got %d", got)
	}
	if !throttle.Allow("192.0.2.10|ana") || !throttle.Allow("192.0.2.11|ana") {
		t.Fatal("unlocked user must be allowed from every address")
	}
	if throttle.Allow("192.0.2.10|bo") {
		t.Fatal("unlocking ana must not affect bo")
	}

	// An admin also resets counts that have not reached the limit yet.
	if got := throttle.Unlock("cy"); got != 1 {
		t.Fatalf("want 1 removed record, got %d", got)
	}
	if !throttle.Allow("192.0.2.12|cy") {
		t.Fatal("reset user must start a fresh window")
	}
	if got := throttle.Unlock("nobody"); got != 0 {
		t.Fatalf("want 0 removed records, got %d", got)
	}
}

func TestLoginThrottleLockedUsernames(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	throttle := newLoginThrottle(func() time.Time { return now })

	for i := 0; i < loginMaxFailures; i++ {
		throttle.Fail("192.0.2.10|ana")
		throttle.Fail("192.0.2.11|ana")
		throttle.Fail("192.0.2.10|bo")
	}
	throttle.Fail("192.0.2.10|cy") // below the limit, not locked

	got := throttle.LockedUsernames()
	want := []string{"ana", "bo"}
	if len(got) != len(want) {
		t.Fatalf("locked usernames: want %v, got %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("locked usernames: want %v, got %v", want, got)
		}
	}

	now = now.Add(loginFailureWindow + time.Second)
	if got := throttle.LockedUsernames(); len(got) != 0 {
		t.Fatalf("expired lockouts must disappear: %v", got)
	}
}
