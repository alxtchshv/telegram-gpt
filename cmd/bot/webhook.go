package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"time"
)

const hookHeader = "X-Telegram-Bot-Api-Secret-Token"
const hookPath = "/telegram"
const hookMaxBody = 1 << 20

var railwayDomain = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,61}[a-z0-9]\.up\.railway\.app$`)
var validSecret = regexp.MustCompile(`^[A-Za-z0-9_-]{32,256}$`)

func hookKey(dir string) (string, error) {
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return "", errors.New("webhook requires private data directory")
	}
	path := filepath.Join(dir, "webhook.key")
	st, err = os.Lstat(path)
	if os.IsNotExist(err) {
		f, e := os.CreateTemp(dir, ".webhook-*")
		if e != nil {
			return "", e
		}
		defer os.Remove(f.Name())
		_, e = f.WriteString(rand.Text() + rand.Text())
		if e == nil {
			e = f.Sync()
		}
		ce := f.Close()
		if e != nil {
			return "", e
		}
		if ce != nil {
			return "", ce
		}
		if e = os.Link(f.Name(), path); e != nil && !os.IsExist(e) {
			return "", e
		}
		st, err = os.Lstat(path)
	}
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > 256 {
		return "", errors.New("unsafe webhook configuration")
	}
	b, e := os.ReadFile(path)
	if e != nil || !validSecret.Match(b) {
		return "", errors.New("invalid webhook configuration")
	}
	return string(b), nil
}

// Registration is explicit, never a side effect of a health check, build, or restart.
func (a *telegram) registerHook(ctx context.Context, dir, domain string) error {
	if !railwayDomain.MatchString(domain) {
		return errors.New("expected a Railway service domain")
	}
	secret, err := hookKey(dir)
	if err != nil {
		return err
	}
	target := "https://" + domain + hookPath
	if err = a.call(ctx, "setWebhook", obj{"url": target, "secret_token": secret, "max_connections": 1, "allowed_updates": []string{"message", "callback_query"}, "drop_pending_updates": false}, nil); err != nil {
		return err
	}
	var info struct {
		URL string
		Max int `json:"max_connections"`
	}
	if err = a.call(ctx, "getWebhookInfo", obj{}, &info); err != nil {
		return err
	}
	if info.URL != target || info.Max != 1 {
		return errors.New("webhook verification failed")
	}
	return nil
}

type hookHandler struct {
	key      [32]byte
	db       *sql.DB
	dispatch func(update) error
	mu       sync.Mutex
}

func newHook(db *sql.DB, secret string, dispatch func(update) error) (*hookHandler, error) {
	if !validSecret.MatchString(secret) {
		return nil, errors.New("invalid webhook configuration")
	}
	if _, err := db.Exec("CREATE TABLE IF NOT EXISTS hook_seen(id INTEGER PRIMARY KEY, received INTEGER NOT NULL); CREATE INDEX IF NOT EXISTS hook_time ON hook_seen(received)"); err != nil {
		return nil, err
	}
	return &hookHandler{key: sha256.Sum256([]byte(secret)), db: db, dispatch: dispatch}, nil
}

func (h *hookHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet && r.URL.Path == "/health" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost || r.URL.Path != hookPath || r.URL.RawQuery != "" {
		w.WriteHeader(404)
		return
	}
	supplied := sha256.Sum256([]byte(r.Header.Get(hookHeader)))
	if len(r.Header.Values(hookHeader)) != 1 || subtle.ConstantTimeCompare(h.key[:], supplied[:]) != 1 {
		w.WriteHeader(403)
		return
	}
	if typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || typ != "application/json" {
		w.WriteHeader(415)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, hookMaxBody))
	if err != nil {
		w.WriteHeader(413)
		return
	}
	var u update
	if json.Unmarshal(data, &u) != nil || u.ID <= 0 || u.Message != nil && u.Callback != nil {
		w.WriteHeader(400)
		return
	}
	// One owner of the mutable PIN, link and account state, including retries.
	if !h.mu.TryLock() {
		w.WriteHeader(503)
		return
	}
	defer h.mu.Unlock()
	if err = h.accept(u); err != nil {
		log.Printf("webhook processing failed (%T)", err)
		w.WriteHeader(503)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Telegram can deliver out of order and randomizes IDs after a long idle period.
// Keep only IDs, never the incoming JSON. A failed dispatch stays retryable.
func (h *hookHandler) accept(u update) error {
	var done bool
	if err := h.db.QueryRow("SELECT EXISTS(SELECT 1 FROM hook_seen WHERE id=?)", u.ID).Scan(&done); err != nil || done {
		return err
	}
	if err := h.dispatch(u); err != nil {
		return err
	}
	_, err := h.db.Exec("INSERT INTO hook_seen VALUES(?,unixepoch()); DELETE FROM hook_seen WHERE received < unixepoch()-172800", u.ID)
	return err
}

func (a *app) serveHook(dir string, second **app) error {
	port, e := strconv.ParseUint(os.Getenv("PORT"), 10, 16)
	if e != nil || port == 0 {
		return errors.New("invalid PORT")
	}
	key, e := hookKey(dir)
	if e != nil {
		return e
	}
	handler, e := newHook(a.db, key, func(u update) error {
		if a.ctx.Err() != nil {
			return a.ctx.Err()
		}
		return a.dispatch(u, second, time.Now())
	})
	if e != nil {
		return e
	}
	srv := &http.Server{Addr: ":" + strconv.Itoa(int(port)), Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192, ErrorLog: log.New(io.Discard, "", 0)}
	result := make(chan error, 1)
	go func() { result <- srv.ListenAndServe() }()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if handler.mu.TryLock() {
				a.expirePads(*second)
				handler.mu.Unlock()
			}
		case err := <-result:
			return err
		case <-a.ctx.Done():
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			err := srv.Shutdown(ctx)
			if err != nil {
				_ = srv.Close()
			}
			handler.mu.Lock()
			defer handler.mu.Unlock()
			return err
		}
	}
}

func (a *app) expirePads(second *app) {
	for _, account := range []*app{a, second} {
		if account != nil && account.pad != nil && !time.Now().Before(account.pad.until) {
			account.clearPad()
		}
	}
}

func checkHost(dir string) error {
	mode := os.Getenv("TELEGRAM_MODE")
	if os.Getenv("RAILWAY_PROJECT_ID") != "" && (os.Getenv("RAILWAY_VOLUME_MOUNT_PATH") != dir || mode != "webhook") {
		return errors.New("Railway requires webhook mode and a private persistent volume")
	}
	if mode != "webhook" {
		return nil
	}
	if os.Geteuid() == 0 {
		return errors.New("refusing to run webhook as root")
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
		return errors.New("webhook requires private data directory (0700)")
	}
	return nil
}
