package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"telegram-gpt/internal/plan"
	"telegram-gpt/internal/storage"
	"time"
)

type app struct {
	session       atomic.Int64
	missing       atomic.Bool
	authDir       string
	pad           *keypad
	revoke        *approval
	cancelAccount context.CancelFunc
	pendingLink   *linkRequest // Only accessed by the polling loop.
	*telegram
	db     *sql.DB
	models []plan.Model
	ctx    context.Context
	mu     sync.Mutex
	jobs   map[int64]context.CancelFunc
	wg     sync.WaitGroup
}

func main() {
	syscall.Umask(0077)
	if e := run(); e != nil {
		log.Fatal(e)
	}
}
func run() error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	home, e := os.UserHomeDir()
	if e != nil {
		return e
	}
	dir := filepath.Join(home, ".config", "telegram-gpt")
	if len(os.Args) == 2 && os.Args[1] == "health" {
		fi, err := os.Stat(filepath.Join(dir, "heartbeat"))
		if err != nil || time.Since(fi.ModTime()) > 100*time.Second {
			return errors.New("нет свежих обновлений long polling")
		}
		return nil
	}
	if e = checkHost(dir); e != nil {
		return e
	}
	path := filepath.Join(dir, "telegram.conf")
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&077 != 0 {
		return errors.New("проверьте telegram.conf и права 0600")
	}
	data, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) < 2 || !strings.Contains(lines[0], ":") {
		return errors.New("ошибка конфигурации")
	}
	owner, _ := strconv.ParseInt(lines[1], 10, 64)
	api := &telegram{token: lines[0], owner: owner, http: &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	var me struct {
		ID       int64
		Username string
		Topics   bool `json:"has_topics_enabled"`
	}
	if e = api.call(ctx, "getMe", obj{}, &me); e != nil {
		return e
	}
	api.bot = me.ID
	api.topics = me.Topics
	if len(os.Args) == 2 && os.Args[1] == "private" {
		return api.restrictAccess(ctx)
	}
	if len(os.Args) == 2 && os.Args[1] == "topics" {
		return api.call(ctx, "setMySettings", obj{"has_topics_enabled": true, "has_topic_sidebar": true}, nil)
	}
	if len(os.Args) == 2 && owner > 0 {
		switch os.Args[1] {
		case "webhook-enable":
			if os.Getenv("TELEGRAM_MODE") != "webhook" {
				return errors.New("webhook mode is off")
			}
			return api.registerHook(ctx, dir, os.Getenv("RAILWAY_PUBLIC_DOMAIN"))
		case "webhook-disable":
			return api.call(ctx, "deleteWebhook", obj{"drop_pending_updates": false}, nil)
		}
	}
	if len(os.Args) > 1 {
		fmt.Printf("@%s, темы: %v, владелец задан: %v\n", me.Username, me.Topics, owner > 0)
	}
	if len(os.Args) == 2 && os.Args[1] == "commands" && owner > 0 {
		return api.registerCommands(ctx)
	}
	if len(os.Args) == 2 && os.Args[1] == "invite" && owner > 0 {
		return invite(dir)
	}
	if len(os.Args) == 2 && os.Args[1] == "check" {
		if _, err := os.Stat(filepath.Join(dir, "second.id")); err == nil {
			fmt.Println("Второй аккаунт привязан")
		} else {
			fmt.Println("Второй аккаунт не привязан")
		}
		return nil
	}
	lock, e := os.Open(path)
	if e != nil {
		return e
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return errors.New("бот уже запущен")
	}
	if owner <= 0 {
		if len(os.Args) != 2 || os.Args[1] != "pair" {
			return errors.New("требуется привязка владельца")
		}
		return api.pair(ctx, path)
	}
	if len(os.Args) == 2 && os.Args[1] == "pair" {
		return nil
	}
	if len(os.Args) == 2 && os.Args[1] == "limits" {
		_, err := plan.Models(plan.WithMeter(ctx, plan.Meter{Limits: shared.update}))
		if err == nil {
			fmt.Println(shared.lines())
		}
		return err
	}
	db, e := storage.Open(dir, owner, me.ID)
	if e != nil {
		return e
	}
	defer db.Close()
	models, e := plan.Models(plan.WithMeter(ctx, plan.Meter{Limits: shared.update}))
	if e != nil {
		return e
	}
	a := &app{authDir: dir, telegram: api, db: db, ctx: ctx, models: models, jobs: map[int64]context.CancelFunc{}}
	a.wg.Add(1)
	go func() { defer a.wg.Done(); storage.Backups(ctx, db, dir) }()
	defer a.wg.Wait()
	defer cancel()
	return a.loop(dir, cancel)
}
func (a *telegram) pair(ctx context.Context, path string) error {
	ctx, stop := context.WithTimeout(ctx, 10*time.Minute)
	defer stop()
	code := rand.Text()
	fmt.Println("Отправьте боту в личный чат в течение 10 минут: /start " + code)
	var offset int64
	for ctx.Err() == nil {
		var events []update
		if e := a.call(ctx, "getUpdates", obj{"offset": offset, "timeout": 25, "allowed_updates": []string{"message", "callback_query"}}, &events); e != nil {
			return e
		}
		for _, u := range events {
			offset = u.ID + 1
			m := u.Message
			if m == nil || m.From.ID <= 0 || m.From.Bot || m.Chat.Type != "private" || m.From.ID != m.Chat.ID || m.Text != "/start "+code {
				continue
			}
			tmp, e := os.CreateTemp(filepath.Dir(path), ".pair")
			if e != nil {
				return e
			}
			defer os.Remove(tmp.Name())
			_, e = fmt.Fprintln(tmp, a.token)
			if e == nil {
				_, e = fmt.Fprintln(tmp, m.From.ID)
			}
			ce := tmp.Close()
			if e != nil {
				return e
			}
			if ce != nil {
				return ce
			}
			if e = os.Rename(tmp.Name(), path); e != nil {
				return e
			}
			fmt.Println("Владелец привязан")
			return nil
		}
	}
	return ctx.Err()
}
func (a *app) loop(dir string, cancel context.CancelFunc) error {
	second, err := a.loadSecond(dir)
	if err != nil {
		return err
	}
	defer func() {
		cancel()
		if second != nil {
			second.wg.Wait()
			second.db.Close()
		}
	}()
	switch os.Getenv("TELEGRAM_MODE") {
	case "webhook":
		return a.serveHook(dir, &second)
	case "", "polling":
	default:
		return errors.New("unknown TELEGRAM_MODE")
	}
	var offset int64
	if e := a.db.QueryRow("SELECT offset FROM state").Scan(&offset); e != nil {
		return e
	}
	log.Println("Ожидание сообщений")
	for a.ctx.Err() == nil {
		a.expirePads(second)
		var events []update
		e := a.call(a.ctx, "getUpdates", obj{"timeout": 25, "offset": offset, "allowed_updates": []string{"message", "callback_query"}}, &events)
		if e != nil {
			log.Print(e)
			select {
			case <-a.ctx.Done():
				return nil
			case <-time.After(4 * time.Second):
			}
			continue
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		if err = os.WriteFile(filepath.Join(home, ".config", "telegram-gpt", "heartbeat"), nil, 0600); err != nil {
			return err
		}
		for _, u := range events {
			if u.ID < offset {
				continue
			}
			if err := a.dispatch(u, &second, time.Now()); err != nil {
				return err
			}
			offset = u.ID + 1
			if _, e = a.db.Exec("UPDATE state SET offset=?", offset); e != nil {
				return e
			}
		}
	}
	return nil
}

func (api *telegram) registerCommands(ctx context.Context) error {
	names := []string{"start", "new", "chats", "rename", "delete", "clear", "model", "memory", "settings", "stop", "retry", "help", "draft", "formats", "search", "devices", "revoke", "lock", "usage"}
	descriptions := []string{"Главное меню", "Новый чат", "Список чатов", "Переименовать чат", "Удалить чат", "Очистить контекст", "Модель и рассуждение", "Общая память", "Настройки чата", "Остановить ответ", "Повторить запрос", "Справка", "Подготовка запроса", "Файлы и распознавание", "Поиск по истории", "Мои аккаунты", "Отключить второй аккаунт", "Заблокировать доступ", "Лимиты Plus и расход в процентах"}
	var commands []obj
	for i, n := range names {
		commands = append(commands, obj{"command": n, "description": descriptions[i]})
	}
	scope := obj{"type": "chat", "chat_id": api.owner}
	if e := api.call(ctx, "setMyCommands", obj{"commands": commands, "scope": scope}, nil); e != nil {
		return e
	}
	var verified []obj
	if e := api.call(ctx, "getMyCommands", obj{"scope": scope}, &verified); e != nil {
		return e
	}
	if len(verified) != len(commands) {
		return errors.New("меню команд не совпало")
	}
	fmt.Println("Команд в меню владельца", len(verified))
	return nil
}
