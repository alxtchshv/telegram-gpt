package main

import (
	"strings"
	"testing"
	"time"

	"telegram-gpt/internal/plan"
	"telegram-gpt/internal/storage"
)

func TestAccountUsage(t *testing.T) {
	dir := t.TempDir()
	db, e := storage.Open(dir, 11, 101)
	if e != nil {
		t.Fatal(e)
	}
	a := &app{db: db}
	c := chat{id: 1}
	a.session.Store(7)
	n := int64(33)
	a.meter(c).Record(&n)
	a.meter(chat{id: 2}).Record(&n)
	if s := a.usage(c); !strings.Contains(s, "сеанс 100% · чат 50%") {
		t.Fatal(s)
	}
	db.Close()
	db, e = storage.Open(dir, 11, 101)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	a.db = db
	a.session.Store(8)
	a.meter(chat{id: 2}).Record(&n)
	if s := a.usage(c); !strings.Contains(s, "сеанс 33,3% · чат 33,3%") {
		t.Fatal(s)
	}
}
func TestReset(t *testing.T) {
	now := time.Now()
	used := 100.0
	q := &quotas{}
	q.update(plan.Limits{Primary: plan.Window{Minutes: 300, Used: &used, Reset: now.Add(time.Hour).Unix()}})
	if s := q.lines(); !strings.Contains(s, "лимит исчерпан") || !strings.Contains(s, "сброс "+stamp(now.Add(time.Hour))) {
		t.Fatal(s)
	}
	if s := q.five.line("5 ч", now.Add(2*time.Hour)); strings.Contains(s, "исчерпан") {
		t.Fatal(s)
	}
}

func TestUsageDisplayAndPause(t *testing.T) {
	for _, test := range []struct {
		n, d int64
		want string
	}{{0, 0, "—"}, {1, 2000, "<0,1%"}, {1999, 2000, ">99,9%"}, {1, 4, "25%"}, {0, 8, "0%"}} {
		if got := share(test.n, test.d); got != test.want {
			t.Fatal(got)
		}
	}
	q := &quotas{}
	now := time.Now()
	q.block(&plan.Limited{Exhausted: true, Retry: now.Add(time.Hour)})
	if q.blocked(now, true) == nil || q.blocked(now.Add(time.Hour), false) != nil {
		t.Fatal("timed pause")
	}
	q.block(&plan.Limited{Exhausted: true})
	if q.blocked(now, false) == nil || q.blocked(now, true) != nil {
		t.Fatal("manual pause")
	}
}
