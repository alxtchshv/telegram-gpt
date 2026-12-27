package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"telegram-gpt/internal/access"
	"telegram-gpt/internal/plan"
	"telegram-gpt/internal/storage"
	"testing"
	"time"
)

func TestGate(t *testing.T) {
	root := t.TempDir()
	os.Chmod(root, 0700)
	db, e := storage.Open(root, 11, 101)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mockHTTP := &mock{}
	a := &app{authDir: root, telegram: &telegram{owner: 11, bot: 101, http: &http.Client{Transport: mockHTTP}}, db: db, ctx: ctx, models: []plan.Model{{Slug: "mock"}}, jobs: map[int64]context.CancelFunc{}}
	var b *app
	now := time.Now().UTC()
	msg := func(id int64, content string) update {
		m := &message{ID: 7, Thread: 4, Text: content}
		m.Chat.Type = "private"
		m.Chat.ID = id
		m.From.ID = id
		return update{Message: m}
	}
	cb := func(id int64, data string) update {
		m := msg(id, "").Message
		m.From.ID = 101
		m.ID = 42
		return update{Callback: &callback{From: user{ID: id}, Data: data, Message: m}}
	}
	dispatch := func(u update) {
		t.Helper()
		if err := a.dispatch(u, &b, now); err != nil {
			t.Fatal(err)
		}
	}
	dispatch(msg(99, "/start"))
	if mockHTTP.calls != 0 {
		t.Fatal("stranger")
	}
	dispatch(msg(11, "/start"))
	if a.pad != nil {
		t.Fatal("no PIN configured")
	}
	if err := access.Set(root, []byte("064291")); err != nil {
		t.Fatal(err)
	}
	dispatch(msg(11, "/start"))
	if a.pad == nil {
		t.Fatal("no keypad")
	}
	dispatch(msg(11, "064291"))
	var n int
	if err := db.QueryRow("SELECT count(*) FROM items").Scan(&n); err != nil || n != 0 {
		t.Fatal("PIN in history")
	}
	unlock := func() {
		for _, digit := range []byte("064291!") {
			var data string
			for k, v := range a.pad.codes {
				if v == digit {
					data = k
				}
			}
			dispatch(cb(11, data))
		}
		if a.pad != nil {
			t.Fatal("locked")
		}
	}
	unlock()
	dispatch(msg(11, "064291"))
	if err := db.QueryRow("SELECT count(*) FROM items").Scan(&n); err != nil || n != 0 {
		t.Fatal("numeric secret in history")
	}
	if e = os.WriteFile(filepath.Join(root, "second.id"), []byte("22"), 0600); e != nil {
		t.Fatal(e)
	}
	b, e = a.loadSecond(root)
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if b != nil {
			b.cancelAccount()
			b.wg.Wait()
			b.db.Close()
		}
	}()
	dispatch(msg(22, "/start"))
	if b.pad == nil {
		t.Fatal("secondary inherited primary")
	}
	now = now.Add(23 * time.Hour)
	dispatch(msg(11, "/devices"))
	now = now.Add(23 * time.Hour)
	dispatch(msg(11, "/devices"))
	if a.pad != nil {
		t.Fatal("sliding")
	}
	dispatch(msg(11, "/revoke"))
	if a.revoke == nil {
		t.Fatal("missing confirmation")
	}
	buttonData := "revoke:yes:" + a.revoke.nonce
	dispatch(cb(22, buttonData))
	if b == nil {
		t.Fatal("wrong account")
	}
	dispatch(cb(11, buttonData))
	if b != nil {
		t.Fatal("not revoked")
	}
	if _, err := os.Stat(filepath.Join(root, "second.id")); !os.IsNotExist(err) {
		t.Fatal("persistent grant")
	}
	calls := mockHTTP.calls
	dispatch(msg(22, "/start"))
	if mockHTTP.calls != calls {
		t.Fatal("revoked still accepted")
	}
	dispatch(msg(11, "/lock"))
	dispatch(msg(11, "/start"))
	if a.pad == nil {
		t.Fatal("manual lock")
	}
	unlock()
	now = now.Add(24 * time.Hour)
	dispatch(cb(11, "1:model"))
	if a.pad == nil {
		t.Fatal("expired callback")
	}
}
