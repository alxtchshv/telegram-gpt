package access

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSlidingIdle(t *testing.T) {
	now := time.Date(2026, 1, 1, 23, 55, 0, 0, time.UTC)
	s := State{Last: now}
	for range 4 {
		now = now.Add(23*time.Hour + 59*time.Minute)
		if !s.Touch(now) {
			t.Fatal("calendar day reset")
		}
	}
	if s.Touch(now.Add(Idle)) || s.Open(now.Add(-time.Second)) {
		t.Fatal("expiry or clock rollback")
	}
	s.Lock()
	if s.Open(now) {
		t.Fatal("lock")
	}
}
func TestPINAndCooldown(t *testing.T) {
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	pin := []byte("08927913")
	if e := Set(dir, pin); e != nil {
		t.Fatal(e)
	}
	st, e := os.Stat(filepath.Join(dir, "pin.json"))
	if e != nil || st.Mode().Perm() != 0600 {
		t.Fatal("mode")
	}
	v, s, e := Load(dir, dir)
	if e != nil {
		t.Fatal(e)
	}
	now := time.Now().UTC()
	for range 5 {
		if s.Try(v, []byte("000001"), now) {
			t.Fatal("wrong")
		}
	}
	if e = s.Save(dir); e != nil {
		t.Fatal(e)
	}
	v, s, e = Load(dir, dir)
	if e != nil || s.Try(v, pin, now.Add(Cooldown-time.Second)) {
		t.Fatal("cooldown lost")
	}
	now = now.Add(Cooldown)
	if !s.Try(v, pin, now) || !s.Open(now) {
		t.Fatal("correct pin")
	}
	if e = s.Save(dir); e != nil {
		t.Fatal(e)
	}
	_, s, e = Load(dir, dir)
	if e != nil || !s.Open(now.Add(time.Hour)) {
		t.Fatal("restart")
	}
	if e = Set(dir, []byte("987652")); e != nil {
		t.Fatal(e)
	}
	_, s, e = Load(dir, dir)
	if e != nil || s.Open(now) {
		t.Fatal("rotation")
	}
}
