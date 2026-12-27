package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"telegram-gpt/internal/storage"
)

const invitationTTL = 10 * time.Minute

func invite(dir string) error {
	if _, err := os.Lstat(filepath.Join(dir, "second")); !os.IsNotExist(err) {
		return errors.New("проверьте существующие данные второго аккаунта")
	}
	if _, err := os.Lstat(filepath.Join(dir, "second.id")); !os.IsNotExist(err) {
		return errors.New("второй аккаунт уже привязан или файл недоступен")
	}
	code := rand.Text()
	hash := sha256.Sum256([]byte(code))
	tmp, err := os.CreateTemp(dir, ".invite-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(hash[:])
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(tmp.Name(), filepath.Join(dir, "invite")); err != nil {
		return err
	}
	fmt.Println("Отправьте со ВТОРОГО аккаунта в личный чат бота эту строку. Срок — 10 минут. Никому её не пересылайте.")
	fmt.Println("/connect " + code)
	return nil
}

func (a *app) loadSecond(dir string) (*app, error) {
	b, e := os.ReadFile(filepath.Join(dir, "second.id"))
	if os.IsNotExist(e) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	id, e := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if e != nil || id <= 0 || id == a.owner {
		return nil, errors.New("неверная привязка второго аккаунта")
	}
	sub := filepath.Join(dir, "second")
	if e = os.MkdirAll(sub, 0700); e != nil {
		return nil, e
	}
	db, e := storage.Open(sub, id, a.bot)
	if e != nil {
		return nil, e
	}
	api := *a.telegram
	api.owner = id
	ctx, cancel := context.WithCancel(a.ctx)
	other := &app{authDir: sub, cancelAccount: cancel, telegram: &api, db: db, ctx: ctx, models: a.models, jobs: map[int64]context.CancelFunc{}}
	other.wg.Add(1)
	go func() { defer other.wg.Done(); storage.Backups(other.ctx, db, sub) }()
	return other, nil
}

type linkRequest struct {
	user, thread, messageID int64
	nonce                   string
	expires                 time.Time
}

func (a *app) tryLink(dir string, u update) (*app, error) {
	m := u.Message
	if m == nil || m.From.ID == a.owner || !u.valid(m.From.ID, a.bot) || len(m.Forward) != 0 || !strings.HasPrefix(m.Text, "/connect ") {
		return nil, nil
	}
	path := filepath.Join(dir, "invite")
	st, e := os.Lstat(path)
	if os.IsNotExist(e) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	age := time.Since(st.ModTime())
	if age < 0 || age > invitationTTL || !st.Mode().IsRegular() || st.Mode().Perm()&077 != 0 {
		return nil, nil
	}
	b, e := os.ReadFile(path)
	if e != nil {
		return nil, e
	}
	hash := sha256.Sum256([]byte(strings.TrimPrefix(m.Text, "/connect ")))
	if subtle.ConstantTimeCompare(b, hash[:]) != 1 {
		return nil, nil
	}
	// A correct invite only allows the sender to request approval.
	if e = os.Remove(path); e != nil {
		return nil, e
	}
	a.pendingLink = nil
	request := &linkRequest{user: m.From.ID, thread: m.Thread, nonce: rand.Text(), expires: st.ModTime().Add(invitationTTL)}
	marker := rand.Text()[:8]
	candidate := *a.telegram
	candidate.owner = m.From.ID
	if _, e = candidate.send(a.ctx, m.Thread, "Сверьте метку "+marker+" с сообщением в первом аккаунте. До подтверждения доступ закрыт.", nil); e != nil {
		log.Print("Не удалось доставить метку. Создайте новое приглашение.")
		return nil, nil
	}
	choices := keys{{button("Подключить", "link:yes:"+request.nonce), button("Отклонить", "link:no:"+request.nonce)}}
	request.messageID, e = a.send(a.ctx, 0, "Запрос на подключение второго аккаунта. Подтверждайте только если сами начали привязку и видите метку "+marker+" во втором аккаунте. Он сможет расходовать ваш лимит Plus.", choices)
	if e != nil || request.messageID <= 0 {
		log.Print("Не удалось запросить подтверждение привязки")
		return nil, nil
	}
	a.pendingLink = request
	return nil, nil
}

func (a *app) confirmLink(dir string, u update) (*app, error) {
	q := u.Callback
	if q == nil || !u.valid(a.owner, a.bot) {
		return nil, nil
	}
	reply := func(text string) {
		if err := a.call(a.ctx, "answerCallbackQuery", obj{"callback_query_id": q.ID, "text": text}, nil); err != nil {
			log.Print("Не удалось подтвердить нажатие кнопки")
		}
	}
	r := a.pendingLink
	if r == nil || q.Message.ID != r.messageID || !time.Now().Before(r.expires) || (q.Data != "link:yes:"+r.nonce && q.Data != "link:no:"+r.nonce) {
		reply("Запрос недействителен")
		return nil, nil
	}
	a.pendingLink = nil
	if q.Data == "link:no:"+r.nonce {
		reply("Доступ отклонён")
		return nil, nil
	}
	// A freshly issued local invitation invalidates the previous request.
	if _, e := os.Lstat(filepath.Join(dir, "invite")); !os.IsNotExist(e) {
		reply("Создано новое приглашение или проверка недоступна")
		return nil, nil
	}
	tmp, e := os.CreateTemp(dir, ".second-")
	if e != nil {
		return nil, e
	}
	defer os.Remove(tmp.Name())
	_, e = fmt.Fprintln(tmp, r.user)
	ce := tmp.Close()
	if e != nil {
		return nil, e
	}
	if ce != nil {
		return nil, ce
	}
	if e = os.Link(tmp.Name(), filepath.Join(dir, "second.id")); e != nil {
		if os.IsExist(e) {
			reply("Второй аккаунт уже подключён")
			return nil, nil
		}
		return nil, e
	}
	reply("Привязка подтверждена")
	other, e := a.loadSecond(dir)
	if e != nil {
		return nil, e
	}
	if e = other.registerCommands(a.ctx); e != nil {
		log.Print("Не удалось настроить меню второго аккаунта")
	}
	c, e := other.current(r.thread, "Подключение")
	if e != nil {
		return other, e
	}
	if r.thread > 0 {
		if e = other.rename(c, "Подключение", false); e != nil {
			return other, e
		}
	}
	_, e = other.send(a.ctx, r.thread, "Второй аккаунт подключён. Для входа отправьте /start. История и память отдельные. Лимит ChatGPT Plus общий.", nil)
	if e != nil {
		log.Print("Подтверждение привязки не доставлено")
	}
	return other, nil
}

func accountFor(u update, primary, second *app) *app {
	if u.valid(primary.owner, primary.bot) {
		return primary
	}
	if second != nil && u.valid(second.owner, second.bot) {
		return second
	}
	return nil
}
