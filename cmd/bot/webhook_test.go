package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"telegram-gpt/internal/access"
	"testing"
	"time"

	"telegram-gpt/internal/storage"
)

func TestHookDelivery(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	key, e := hookKey(dir)
	if e != nil {
		t.Fatal(e)
	}
	again, e := hookKey(dir)
	if e != nil || again != key {
		t.Fatal("key changed")
	}
	db, e := storage.Open(dir, 1, 7)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	var calls atomic.Int32
	receive := func(u update) error {
		if calls.Add(1) == 1 {
			return errors.New("temporary")
		}
		return nil
	}
	handler, e := newHook(db, key, receive)
	if e != nil {
		t.Fatal(e)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	send := func(body string, status int, keys ...string) {
		t.Helper()
		r, e := http.NewRequest("POST", server.URL+hookPath, strings.NewReader(body))
		if e != nil {
			t.Fatal(e)
		}
		r.Header.Set("Content-Type", "application/json")
		for _, k := range keys {
			r.Header.Add(hookHeader, k)
		}
		response, e := server.Client().Do(r)
		if e != nil {
			t.Fatal(e)
		}
		defer response.Body.Close()
		if response.StatusCode != status {
			t.Fatalf("expected %d, got %d", status, response.StatusCode)
		}
	}
	body := `{"update_id":42,"message":{"text":"hello"}}`
	send(body, 403)
	send(body, 403, "bad")
	send(body, 403, key, key)
	send(body+body, 400, key)
	send(strings.Repeat("x", hookMaxBody+1), 413, key)
	send(`{}`, 400, key)
	if calls.Load() != 0 {
		t.Fatal("accepted invalid request")
	}
	send(body, 503, key)
	send(body, 204, key)
	send(body, 204, key)
	send(`{"update_id":41,"message":{}}`, 204, key)
	if calls.Load() != 3 {
		t.Fatal("retry or out-of-order delivery")
	}
	server.Close()
	h, e := newHook(db, key, receive)
	if e != nil {
		t.Fatal(e)
	}
	if e = h.accept(update{ID: 42}); e != nil || calls.Load() != 3 {
		t.Fatal("replayed after restart")
	}
	if e = os.Chmod(filepath.Join(dir, "webhook.key"), 0644); e != nil {
		t.Fatal(e)
	}
	if _, e = hookKey(dir); e == nil {
		t.Fatal("public key file accepted")
	}
}

func TestHookRegistration(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	domain := "bot-test.up.railway.app"
	calls := 0
	api := telegram{http: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		result := any(true)
		switch r.URL.Path {
		case "/bot/setWebhook":
			var p obj
			if json.NewDecoder(r.Body).Decode(&p) != nil || p["max_connections"] != float64(1) || p["drop_pending_updates"] != false || p["url"] != "https://"+domain+hookPath || !validSecret.MatchString(p["secret_token"].(string)) {
				t.Fatal("registration")
			}
		case "/bot/getWebhookInfo":
			result = obj{"url": "https://" + domain + hookPath, "max_connections": 1}
		default:
			t.Fatal("unexpected method")
		}
		data, _ := json.Marshal(obj{"ok": true, "result": result})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
	})}}
	for _, bad := range []string{"", domain + "@invalid.example", domain + "/test", domain + ".example"} {
		if api.registerHook(context.Background(), dir, bad) == nil {
			t.Fatal("domain validation")
		}
	}
	if e := api.registerHook(context.Background(), dir, domain); e != nil || calls != 2 {
		t.Fatal(e, calls)
	}
}

func TestRailwayHost(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("RAILWAY_PROJECT_ID", "fixture")
	t.Setenv("RAILWAY_VOLUME_MOUNT_PATH", "")
	t.Setenv("TELEGRAM_MODE", "webhook")
	if checkHost(dir) == nil {
		t.Fatal("missing volume")
	}
	t.Setenv("RAILWAY_VOLUME_MOUNT_PATH", dir)
	if e := os.Chmod(dir, 0755); e != nil {
		t.Fatal(e)
	}
	if checkHost(dir) == nil {
		t.Fatal("public data directory")
	}
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	if e := checkHost(dir); (e == nil) != (os.Geteuid() != 0) {
		t.Fatal("unexpected permission check")
	}
	t.Setenv("TELEGRAM_MODE", "polling")
	if checkHost(dir) == nil {
		t.Fatal("allowed polling in cloud")
	}
}

func TestHookGate(t *testing.T) {
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	key, e := hookKey(dir)
	if e != nil {
		t.Fatal(e)
	}
	db, e := storage.Open(dir, 1, 7)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	mockAPI := &mock{}
	a := &app{authDir: dir, db: db, ctx: context.Background(), telegram: &telegram{owner: 1, bot: 7, http: &http.Client{Transport: mockAPI}}}
	var second *app
	h, e := newHook(db, key, func(u update) error { return a.dispatch(u, &second, time.Now()) })
	if e != nil {
		t.Fatal(e)
	}
	send := func(body string) {
		r := httptest.NewRequest(http.MethodPost, hookPath, strings.NewReader(body))
		r.Header.Set(hookHeader, key)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 204 {
			t.Fatal(w.Code)
		}
	}
	send(`{"update_id":4,"message":{"chat":{"type":"private","id":9},"from":{"id":9},"text":"/start"}}`)
	if mockAPI.calls != 0 {
		t.Fatal("unknown sender got response")
	}
	if err := access.Set(dir, []byte("848284")); err != nil {
		t.Fatal(err)
	}
	send(`{"update_id":5,"message":{"chat":{"type":"private","id":1},"from":{"id":1},"text":"test"}}`)
	if mockAPI.calls != 1 || a.pad == nil {
		t.Fatal("expected PIN pad")
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM items").Scan(&n); err != nil || n != 0 {
		t.Fatal("locked request reached history")
	}
}
