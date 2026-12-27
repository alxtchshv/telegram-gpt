package plan

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const issuer = "https://auth.openai.com"
const resource = "https://api.openai.com/v1"
const dynamic = "dynamic_agent_client"
const scopes = "openid profile email offline_access resource.invoke chatgpt.tokens.use.direct"

var client = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type tokens struct {
	Access   string `json:"access_token"`
	Refresh  string `json:"refresh_token"`
	ID       string `json:"id_token"`
	Scope    string `json:"scope"`
	Type     string `json:"token_type"`
	Lifetime int64  `json:"expires_in"`
}
type session struct {
	Host, Client, Subject string
	Expires               time.Time
	Tokens                tokens
}

func (s session) save(path string) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(s)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(f.Name(), path)
}
func load(path string) (session, error) {
	var s session
	st, e := os.Lstat(path)
	if errors.Is(e, os.ErrNotExist) {
		b := make([]byte, 16)
		rand.Read(b)
		b[6] = b[6]&15 | 64
		b[8] = b[8]&63 | 128
		s.Host = fmt.Sprintf("urn:uuid:%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
		return s, s.save(path)
	}
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
		return s, errors.New("проверьте права файла сессии (0600)")
	}
	b, e := os.ReadFile(path)
	if e != nil || json.Unmarshal(b, &s) != nil || s.Host == "" {
		return s, errors.New("ошибка чтения сессии")
	}
	return s, nil
}
func callback(q url.Values, state, registered string) (string, string, error) {
	if q.Get("state") != state || len(q["state"]) != 1 || q.Has("error") || len(q["code"]) != 1 || q.Get("code") == "" || len(q["client_id"]) > 1 {
		return "", "", errors.New("вход отклонён или callback некорректен")
	}
	id := q.Get("client_id")
	if registered != "" && !q.Has("client_id") {
		id = registered
	}
	if id == "" || id == dynamic || registered != "" && id != registered {
		return "", "", errors.New("неверный client_id")
	}
	return id, q.Get("code"), nil
}
func (s session) login(ctx context.Context, path string) error {
	ln, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return e
	}
	defer ln.Close()
	host := ln.Addr().String()
	uri := "http://" + host + "/auth/callback"
	state, nonce, verifier := oauth2.GenerateVerifier(), oauth2.GenerateVerifier(), oauth2.GenerateVerifier()
	q := url.Values{"client_id": {s.Client}, "ext_agent_host_id": {s.Host}, "response_type": {"code"}, "redirect_uri": {uri}, "scope": {scopes}, "resource": {resource}, "state": {state}, "nonce": {nonce}, "code_challenge_method": {"S256"}, "code_challenge": {oauth2.S256ChallengeFromVerifier(verifier)}}
	if s.Client == "" {
		q.Set("client_id", dynamic)
		q.Set("agent_name_hint", "telegram-gpt")
	}
	var used atomic.Bool
	done := make(chan error, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /auth/callback", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		values := r.URL.Query()
		if r.Host != host || r.Method != "GET" || values.Get("state") != state || !used.CompareAndSwap(false, true) {
			http.Error(w, "Invalid callback", 400)
			return
		}
		id, code, err := callback(values, state, s.Client)
		if err == nil {
			s.Client = id
			err = s.exchange(ctx, path, nonce, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier}, "redirect_uri": {uri}})
		}
		if err != nil {
			http.Error(w, "Вход не завершён. Вернитесь в Codex.", 400)
		} else {
			fmt.Fprint(w, "Вход выполнен. Проверьте отключение расхода кредитов в ChatGPT и вернитесь в Codex.")
		}
		done <- err
	})
	srv := http.Server{Handler: mux, ReadTimeout: 8 * time.Second, WriteTimeout: 75 * time.Second, MaxHeaderBytes: 16384}
	go srv.Serve(ln)
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		srv.Shutdown(c)
	}()
	fmt.Println("Continue with ChatGPT — ожидание входа в браузере (15 минут)")
	if exec.Command("open", issuer+"/api/accounts/authorize?"+q.Encode()).Run() != nil {
		return errors.New("не удалось открыть браузер")
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		return err
	}
}
func (s session) exchange(ctx context.Context, path, nonce string, v url.Values) error {
	v.Set("client_id", s.Client)
	v.Set("resource", resource)
	req, e := http.NewRequestWithContext(ctx, "POST", issuer+"/api/accounts/oauth/token", strings.NewReader(v.Encode()))
	if e != nil {
		return e
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, e := client.Do(req)
	if e != nil {
		return errors.New("сеть недоступна при обмене OAuth")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		var problem struct{ Error string }
		json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&problem)
		if nonce == "" && slices.Contains([]string{"invalid_grant", "invalid_refresh_token", "token_expired", "refresh_token_expired", "refresh_token_invalidated", "refresh_token_reused"}, problem.Error) {
			s.Tokens = tokens{}
			if e = s.save(path); e != nil {
				return e
			}
		}
		return fmt.Errorf("OAuth HTTP %d, проверьте необходимость повторного входа", res.StatusCode)
	}
	var t tokens
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&t) != nil || t.Access == "" || t.Refresh == "" || !strings.EqualFold(t.Type, "Bearer") || t.Lifetime <= 0 {
		return errors.New("неполный ответ OAuth")
	}
	if nonce != "" || t.ID != "" {
		ctx = oidc.ClientContext(ctx, client)
		verifier := oidc.NewVerifier(issuer, oidc.NewRemoteKeySet(ctx, issuer+"/.well-known/jwks.json"), &oidc.Config{ClientID: s.Client, SupportedSigningAlgs: []string{"RS256"}})
		id, e := verifier.Verify(ctx, t.ID)
		if e != nil || id.Subject == "" || nonce != "" && id.Nonce != nonce || s.Subject != "" && s.Subject != id.Subject {
			return errors.New("проверка ID token не пройдена")
		}
		s.Subject = id.Subject
	} else {
		t.ID = s.Tokens.ID
	}
	if nonce == "" && t.Scope == "" {
		t.Scope = s.Tokens.Scope
	}
	s.Tokens = t
	s.Expires = time.Now().Add(time.Duration(t.Lifetime) * time.Second)
	if e = s.save(path); e != nil {
		return e
	}
	return s.authorized()
}
func (s session) authorized() error {
	if s.Subject == "" || s.Tokens.Access == "" || !slices.Contains(strings.Fields(s.Tokens.Scope), "chatgpt.tokens.use.direct") {
		return errors.New("нет разрешения ChatGPT plan usage, выполните login")
	}
	return nil
}
func run() error {
	if len(os.Args) != 2 {
		return errors.New("go run ./cmd/probe login|models|refresh|test-plan-only")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	action := os.Args[1]
	return withSession(ctx, action, func(token string) error { return probe(ctx, token, action) })
}

func withSession(ctx context.Context, action string, use func(string) error) error {
	home, e := os.UserHomeDir()
	if e != nil {
		return e
	}
	dir := filepath.Join(home, ".config", "telegram-gpt")
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	st, e := os.Lstat(dir)
	if e != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return errors.New("нужен закрытый каталог 0700")
	}
	lock, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return errors.New("сессия занята")
	}
	path := filepath.Join(dir, "session.json")
	s, e := load(path)
	if e != nil {
		return e
	}

	if action == "login" {
		return s.login(ctx, path)
	}
	if e = s.authorized(); e != nil {
		return e
	}
	if action == "refresh" || time.Until(s.Expires) < 2*time.Minute {
		if e = s.exchange(ctx, path, "", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s.Tokens.Refresh}}); e != nil {
			return e
		}
		if action == "refresh" {
			return nil
		}
		s, e = load(path)
		if e != nil {
			return e
		}
	}
	return use(s.Tokens.Access)
}
func Main() {
	if e := run(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
	fmt.Println("Готово")
}
