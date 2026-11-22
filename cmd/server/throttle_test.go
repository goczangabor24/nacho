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
