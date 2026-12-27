package main

import (
	"context"
	"crypto/sha256"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"telegram-gpt/internal/plan"
	"telegram-gpt/internal/storage"
)

func TestTwoAccounts(t *testing.T) {
	dir := t.TempDir()
	db, e := storage.Open(dir, 11, 101)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &app{telegram: &telegram{owner: 11, bot: 101, http: &http.Client{Transport: &mock{}}}, db: db, ctx: ctx, models: []plan.Model{{Slug: "test"}}}
	msg := func(id int64, code string) update {
		m := &message{ID: 5, Thread: 7, Text: "/connect " + code}
		m.Chat.Type = "private"
		m.Chat.ID = id
		m.From.ID = id
		return update{Message: m}
	}
	hash := sha256.Sum256([]byte("test"))
	path := filepath.Join(dir, "invite")
	if e = os.WriteFile(path, hash[:], 0600); e != nil {
		t.Fatal(e)
	}
	group := msg(22, "test")
	group.Message.Chat.Type = "group"
	for _, u := range []update{group, msg(11, "test"), msg(22, "wrong")} {
		if x, e := a.tryLink(dir, u); e != nil || x != nil {
			t.Fatal("unexpected access", e)
		}
	}
	old := time.Now().Add(-11 * time.Minute)
	if e = os.Chtimes(path, old, old); e != nil {
		t.Fatal(e)
	}
	if x, e := a.tryLink(dir, msg(22, "test")); e != nil || x != nil {
		t.Fatal("expired", e)
	}
	if e = os.Chtimes(path, time.Now(), time.Now()); e != nil {
		t.Fatal(e)
	}
	pending, e := a.tryLink(dir, msg(22, "test"))
	if pending != nil || e != nil || a.pendingLink == nil {
		t.Fatal("invite alone must not grant access", e)
	}
	if _, e = os.Stat(filepath.Join(dir, "second.id")); !os.IsNotExist(e) {
		t.Fatal("premature grant")
	}
	approve := func(id int64, action string) update {
		m := msg(id, "").Message
		m.From.ID = 101
		m.ID = a.pendingLink.messageID
		return update{Callback: &callback{Message: m, From: user{ID: id}, Data: "link:" + action + ":" + a.pendingLink.nonce}}
	}
	for _, u := range []update{approve(22, "yes"), approve(33, "yes"), approve(11, "other")} {
		if x, err := a.confirmLink(dir, u); err != nil || x != nil || a.pendingLink == nil {
			t.Fatal("unauthorized approval", err)
		}
	}
	rejected := approve(11, "no")
	if x, err := a.confirmLink(dir, rejected); err != nil || x != nil || a.pendingLink != nil {
		t.Fatal("denial", err)
	}
	request := func() {
		if err := os.WriteFile(path, hash[:], 0600); err != nil {
			t.Fatal(err)
		}
		if x, err := a.tryLink(dir, msg(22, "test")); err != nil || x != nil || a.pendingLink == nil {
			t.Fatal("new request", err)
		}
	}
	request()
	expired := approve(11, "yes")
	a.pendingLink.expires = time.Now().Add(-time.Minute)
	if x, err := a.confirmLink(dir, expired); err != nil || x != nil {
		t.Fatal("expired approval", err)
	}
	request()
	if x, err := a.confirmLink(dir, expired); err != nil || x != nil {
		t.Fatal("stale button", err)
	}
	valid := approve(11, "yes")
	b, e := a.confirmLink(dir, valid)
	if x, err := a.confirmLink(dir, valid); err != nil || x != nil {
		t.Fatal("replay approval", err)
	}
	if e != nil || b == nil {
		t.Fatal("link", e)
	}
	defer func() { cancel(); b.wg.Wait(); b.db.Close() }()
	if x, e := a.tryLink(dir, msg(33, "test")); e != nil || x != nil {
		t.Fatal("replay", e)
	}
	if accountFor(msg(11, "x"), a, b) != a || accountFor(msg(22, "x"), a, b) != b || accountFor(msg(33, "x"), a, b) != nil {
		t.Fatal("routing")
	}
	cb := msg(22, "x").Message
	cb.From.ID = 101
	q := update{Callback: &callback{Message: cb, From: user{ID: 11}}}
	if accountFor(q, a, b) != nil {
		t.Fatal("cross-account button")
	}
	q.Callback.From.ID = 22
	if accountFor(q, a, b) != b {
		t.Fatal("button")
	}
	for _, instance := range []*app{a, b} {
		c, e := instance.current(7, "")
		if e != nil {
			t.Fatal(e)
		}
		if _, e = instance.db.Exec("INSERT INTO items(chat,text,telegram_id) VALUES(?,?,5)", c.id, instance.owner); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = a.db.Exec("INSERT INTO memory(text) VALUES('private')"); e != nil {
		t.Fatal(e)
	}
	var n int
	if e = b.db.QueryRow("SELECT count(*) FROM memory").Scan(&n); e != nil || n != 0 {
		t.Fatal("memory leak", e)
	}
	if e = b.db.QueryRow("SELECT count(*) FROM items WHERE text='22'").Scan(&n); e != nil || n != 1 {
		t.Fatal("history", e)
	}
}

func TestSecondRestart(t *testing.T) {
	dir := t.TempDir()
	if e := os.WriteFile(filepath.Join(dir, "second.id"), []byte("22\n"), 0600); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		a := &app{telegram: &telegram{owner: 11, bot: 101}, ctx: ctx, models: []plan.Model{{Slug: "test"}}}
		other, e := a.loadSecond(dir)
		if e != nil || other == nil {
			cancel()
			t.Fatal("загрузка привязки", e)
		}
		if i == 0 {
			_, e = other.db.Exec("INSERT INTO memory(text) VALUES ('two')")
		} else {
			var n int
			e = other.db.QueryRow("SELECT count(*) FROM memory WHERE text='two'").Scan(&n)
			if n != 1 || other.owner != 22 {
				t.Error("после перезапуска потеряна привязка или память")
			}
		}
		cancel()
		other.wg.Wait()
		other.db.Close()
		if e != nil {
			t.Fatal(e)
		}
	}
}
