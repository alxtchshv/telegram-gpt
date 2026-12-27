package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"telegram-gpt/internal/plan"
	"telegram-gpt/internal/storage"
	"testing"
	"time"
)

func TestOwner(t *testing.T) {
	for _, c := range []struct {
		from, chat int64
		kind       string
		ok         bool
	}{{1, 1, "private", true}, {2, 1, "private", false}, {1, 2, "private", false}, {1, 1, "group", false}, {0, 0, "private", false}} {
		m := &message{}
		m.From.ID = c.from
		m.Chat.ID = c.chat
		m.Chat.Type = c.kind
		if (update{Message: m}).valid(1, 7) != c.ok {
			t.Fatal(c)
		}
		m.From.ID = 7
		q := &callback{From: user{ID: c.from}, Message: m}
		m.ID = 1
		if (update{Callback: q}).valid(1, 7) != c.ok {
			t.Fatal(c)
		}
		m.From.ID = 8
		if (update{Callback: q}).valid(1, 7) {
			t.Fatal("foreign button")
		}
	}
}
func TestMarkdown(t *testing.T) {
	parts := chunks("**Привет** [сайт](https://example.com)\n\n```go\n" + strings.Repeat("<a>&", 1300) + "\n```")
	if len(parts) < 3 || !strings.Contains(parts[0], "<b>Привет</b>") {
		t.Fatal("split")
	}
	for _, s := range parts {
		if strings.Count(s, "<pre>") != strings.Count(s, "</pre>") || strings.Contains(s, "<a>") {
			t.Fatal("tags")
		}
	}
}

type mock struct {
	sync.Mutex
	calls int
}

func (m *mock) RoundTrip(r *http.Request) (*http.Response, error) {
	m.Lock()
	defer m.Unlock()
	m.calls++
	if r.Context().Err() != nil {
		return nil, r.Context().Err()
	}
	if strings.HasSuffix(r.URL.Path, "/getMyCommands") {
		data, _ := json.Marshal(obj{"ok": true, "result": make([]obj, 19)})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":{"message_id":42}}`))}, nil
}
func TestAlbumDraftAndNavigation(t *testing.T) {
	db, e := storage.Open(t.TempDir(), 1, 7)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &app{telegram: &telegram{owner: 1, bot: 7, http: &http.Client{Transport: &mock{}}}, db: db, ctx: ctx, models: []plan.Model{{Slug: "mock"}}, jobs: map[int64]context.CancelFunc{}}
	defer a.wg.Wait()
	defer cancel()
	for i := 0; i < 20; i++ {
		if e = a.handle(update{Message: &message{Thread: 3, Group: "album", Photo: []file{{ID: "file"}}}}); e != nil {
			t.Fatal(e)
		}
	}
	for _, m := range []*message{{Thread: 3, Document: &file{ID: "pdf", Name: "a.pdf"}}, {Thread: 3, Text: "solve"}, {Thread: 4, Text: "/delete", Forward: json.RawMessage("{}")}, {Thread: 4, Text: "/rename test"}, {Thread: 4, Text: "/chats"}} {
		if e = a.handle(update{Message: m}); e != nil {
			t.Fatal(e)
		}
	}
	var one, two int
	if e = db.QueryRow("SELECT count(*) FILTER(WHERE chat=1), count(*) FILTER(WHERE chat=2) FROM items WHERE role='draft'").Scan(&one, &two); e != nil || one != 22 || two != 1 {
		t.Fatal(one, two, e)
	}
	c, e := a.current(4, "")
	if e != nil || c.name != "test" {
		t.Fatal("name", e)
	}
	if e = a.handle(update{Callback: &callback{Data: "2:open 1"}}); e != nil {
		t.Fatal(e)
	}
	active, e := a.current(0, "")
	if e != nil || active.id != 1 {
		t.Fatal("switch", e)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestGeneration(t *testing.T) {
	for _, mode := range []string{"ok", "429", "offline", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			dir := filepath.Join(home, ".config", "telegram-gpt")
			if e := os.MkdirAll(dir, 0700); e != nil {
				t.Fatal(e)
			}
			fixture := `{"Host":"test","Subject":"owner","Client":"test","Expires":"2099-01-01T00:00:00Z","Tokens":{"access_token":"fake","scope":"chatgpt.tokens.use.direct"}}`
			if e := os.WriteFile(filepath.Join(dir, "session.json"), []byte(fixture), 0600); e != nil {
				t.Fatal(e)
			}
			db, e := storage.Open(dir, 1, 7)
			if e != nil {
				t.Fatal(e)
			}
			defer db.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			a := &app{telegram: &telegram{owner: 1, bot: 7, http: &http.Client{Transport: &mock{}}}, db: db, ctx: ctx, models: []plan.Model{{Slug: "mock"}}, jobs: map[int64]context.CancelFunc{}}
			old := http.DefaultTransport
			defer func() { http.DefaultTransport = old }()
			started := make(chan struct{}, 1)
			http.DefaultTransport = roundTrip(func(r *http.Request) (*http.Response, error) {
				started <- struct{}{}
				if r.URL.Host != "api.openai.com" || r.URL.Path != "/v1/responses" {
					return nil, errors.New("route")
				}
				switch mode {
				case "offline":
					return nil, errors.New("offline")
				case "cancel":
					<-r.Context().Done()
					return nil, r.Context().Err()
				case "429":
					return &http.Response{StatusCode: 429, Body: http.NoBody}, nil
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("data: {\"type\":\"response.output_text.delta\",\"delta\":\"42\"}\n\ndata: {\"type\":\"response.completed\"}\n\n"))}, nil
			})
			if e = a.handle(update{Message: &message{Text: "test"}}); e != nil {
				t.Fatal(e)
			}
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("request timeout")
			}
			if mode == "cancel" {
				if e = a.handle(update{Message: &message{Text: "/stop"}}); e != nil {
					t.Fatal(e)
				}
			}
			a.wg.Wait()
			var drafts, answers int
			if e = db.QueryRow("SELECT count(*) FILTER(WHERE role='draft'),count(*) FILTER(WHERE role='assistant') FROM items").Scan(&drafts, &answers); e != nil {
				t.Fatal(e)
			}
			if mode == "ok" && (drafts != 0 || answers != 1) || mode != "ok" && (drafts != 1 || answers != 0) {
				t.Fatal(drafts, answers)
			}
		})
	}
}
func TestRepeatAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 2; i++ {
		db, e := storage.Open(dir, 1, 7)
		if e != nil {
			t.Fatal(e)
		}
		a := &app{telegram: &telegram{owner: 1, bot: 7, http: &http.Client{Transport: &mock{}}}, db: db, ctx: context.Background(), models: []plan.Model{{Slug: "mock"}}, jobs: map[int64]context.CancelFunc{}}
		if e = a.handle(update{Message: &message{ID: 99, Text: "sample", Forward: json.RawMessage("{}")}}); e != nil {
			t.Fatal(e)
		}
		var n int
		if e = db.QueryRow("SELECT count(*) FROM items").Scan(&n); e != nil || n != 1 {
			t.Fatal("duplicate", n, e)
		}
		db.Close()
	}
}

func TestGeneralDoesNotReuseTopic(t *testing.T) {
	db, e := storage.Open(t.TempDir(), 1, 7)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	a := &app{telegram: &telegram{topics: true}, db: db, models: []plan.Model{{Slug: "mock"}}}
	main, e := a.current(0, "")
	if e != nil {
		t.Fatal(e)
	}
	topic, e := a.current(27, "")
	if e != nil {
		t.Fatal(e)
	}
	after, e := a.current(0, "")
	if e != nil || after.id != main.id || after.id == topic.id {
		t.Fatal("неверная тема", e)
	}
}
