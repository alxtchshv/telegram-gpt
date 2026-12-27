package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"telegram-gpt/internal/plan"
	"testing"
	"time"
)

// Opt-in only. Uses one plan request and sends its result to the configured owner.
func TestLivePlanToOwner(t *testing.T) {
	if os.Getenv("TGPT_LIVE") != "owner" {
		t.Skip("requires explicit local opt-in")
	}
	home, e := os.UserHomeDir()
	if e != nil {
		t.Fatal(e)
	}
	data, e := os.ReadFile(filepath.Join(home, ".config", "telegram-gpt", "telegram.conf"))
	if e != nil {
		t.Fatal(e)
	}
	lines := strings.Split(string(data), "\n")
	id, e := strconv.ParseInt(lines[1], 10, 64)
	if e != nil || id < 1 {
		t.Fatal("owner")
	}
	api := &telegram{token: lines[0], owner: id, http: &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	models, e := plan.Models(ctx)
	if e != nil {
		t.Fatal(e)
	}
	mid, e := api.send(ctx, 0, "Проверка соединения с ChatGPT Plus…", nil)
	if e != nil {
		t.Fatal(e)
	}
	count := 0
	answer, e := plan.Generate(ctx, models[0].Slug, "", "Отвечай кратко.", []plan.Message{{Role: "user", Content: "Сколько будет 17 + 25? Ответь только числом."}}, func(string) { count++ })
	if e != nil || answer != "42" || count == 0 {
		t.Fatal("unexpected response", e)
	}
	if e = api.call(ctx, "editMessageText", obj{"chat_id": id, "message_id": mid, "text": "Проверка ChatGPT Plus пройдена. 17 + 25 = " + answer + ".\nОтправьте /start, чтобы открыть меню."}, nil); e != nil {
		t.Fatal(e)
	}
}

// TestBothChats verifies real Telegram delivery without spending model allowance.
func TestBothChats(t *testing.T) {
	if os.Getenv("TGPT_LIVE") != "both" {
		t.Skip("requires two accounts and explicit opt-in")
	}
	home, e := os.UserHomeDir()
	if e != nil {
		t.Fatal(e)
	}
	dir := filepath.Join(home, ".config", "telegram-gpt")
	data, e := os.ReadFile(filepath.Join(dir, "telegram.conf"))
	if e != nil {
		t.Fatal(e)
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) < 2 {
		t.Fatal("config")
	}
	first, e := strconv.ParseInt(lines[1], 10, 64)
	if e != nil || first <= 0 {
		t.Fatal("primary")
	}
	raw, e := os.ReadFile(filepath.Join(dir, "second.id"))
	if e != nil {
		t.Fatal("второй аккаунт ещё не привязан")
	}
	second, e := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if e != nil || second <= 0 || first == second {
		t.Fatal("secondary")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for i, owner := range []int64{first, second} {
		api := &telegram{token: lines[0], owner: owner, http: &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
		var commands []obj
		if e = api.call(ctx, "getMyCommands", obj{"scope": obj{"type": "chat", "chat_id": owner}}, &commands); e != nil || len(commands) != 19 {
			t.Fatalf("аккаунт %d: меню %d, %v", i+1, len(commands), e)
		}
		var result message
		if e = api.call(ctx, "sendMessage", obj{"chat_id": owner, "text": "✅ Проверка связи. Аккаунт №" + strconv.Itoa(i+1) + " подключён. Для начала отправьте /start."}, &result); e != nil || result.ID <= 0 || result.Chat.ID != owner || result.Chat.Type != "private" {
			t.Fatalf("аккаунт %d: доставка не подтверждена, %v", i+1, e)
		}
		t.Logf("аккаунт %d: 19 команд, доставка в нужный личный чат подтверждена", i+1)
	}
}
