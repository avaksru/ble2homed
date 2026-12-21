package ble

import (
	"testing"
	"time"
)

func TestAdvertisementThrottleKeepsNewName(t *testing.T) {
	m := newShardedTimeMap()
	now := time.Unix(1000, 0)
	if !m.Accept("addr", "", now) {
		t.Fatal("first unnamed advertisement dropped")
	}
	if !m.Accept("addr", "iTAG", now.Add(100*time.Millisecond)) {
		t.Fatal("new iTAG name dropped after unnamed advertisement")
	}
	if m.Accept("addr", "", now.Add(200*time.Millisecond)) ||
		m.Accept("addr", "iTAG", now.Add(300*time.Millisecond)) {
		t.Fatal("repeated advertisements were not throttled")
	}
	if !m.Accept("addr", "new name", now.Add(400*time.Millisecond)) {
		t.Fatal("changed name dropped")
	}
	if !m.Accept("addr", "new name", now.Add(2*time.Second)) {
		t.Fatal("advertisement after throttle window dropped")
	}
}
