package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"telegram-gpt/internal/access"
)

// The polling goroutine owns these challenges. Button payloads are random,
// never the PIN or a digit. No PIN message is sent to the model or history.
type keypad struct {
	until   time.Time
	message int64
	codes   map[string]byte
	digits  []byte
}
type approval struct {
	nonce          string
	message, owner int64
	until          time.Time
}

func (a *app) clearPad() {
	if a.pad != nil {
		clear(a.pad.digits)
		a.pad = nil
	}
}
func (a *app) securityNote(thread int64, text string, k keys) int64 {
	id, e := a.send(a.ctx, thread, text, k)
	if e != nil {
		log.Print("Не удалось доставить сообщение управления доступом")
	}
	return id
}
func (a *app) ack(q *callback, text string) {
	if q == nil {
		return
	}
	if e := a.call(a.ctx, "answerCallbackQuery", obj{"callback_query_id": q.ID, "text": text}, nil); e != nil {
		log.Print("Не удалось подтвердить кнопку доступа")
	}
}
func (a *app) prompt(thread int64, now time.Time) {
	a.clearPad()
	p := &keypad{until: now.Add(5 * time.Minute), codes: make(map[string]byte), digits: make([]byte, 0, 12)}
	var k keys
	for _, line := range []string{"123", "456", "789", "<0!"} {
		var buttons row
		for i := 0; i < len(line); i++ {
			d := line[i]
			label := string(d)
			if d == '<' {
				label = "⌫"
			} else if d == '!' {
				label = "Войти"
			}
			payload := "pin:" + rand.Text()
			p.codes[payload] = d
			buttons = append(buttons, button(label, payload))
		}
		k = append(k, buttons)
	}
	p.message = a.securityNote(thread, "🔒 Введите PIN кнопками и нажмите «Войти». Не отправляйте его текстом. Клавиатура работает 5 минут. После входа повторите запрос.", k)
	if p.message > 0 {
		a.pad = p
	}
}
func (a *app) finishPad(text string) {
	if a.pad == nil {
		return
	}
	id := a.pad.message
	a.clearPad()
	if e := a.call(a.ctx, "editMessageText", obj{"chat_id": a.owner, "message_id": id, "text": text, "reply_markup": obj{"inline_keyboard": keys{}}}, nil); e != nil {
		log.Print("Не удалось убрать старую клавиатуру")
	}
}
func (a *app) enter(primary *app, q *callback, thread int64, v access.Verifier, s *access.State, now time.Time) error {
	p := a.pad
	if p == nil || p.message != q.Message.ID || !now.Before(p.until) {
		a.ack(q, "Клавиатура устарела. Отправьте /start.")
		return nil
	}
	key, ok := p.codes[q.Data]
	if !ok {
		a.ack(q, "Кнопка устарела")
		return nil
	}
	switch key {
	case '<':
		if n := len(p.digits); n > 0 {
			p.digits[n-1] = 0
			p.digits = p.digits[:n-1]
		}
	case '!':
		correct := s.Try(v, p.digits, now)
		clear(p.digits)
		p.digits = p.digits[:0]
		if e := s.Save(a.authDir); e != nil {
			return e
		}
		if correct {
			a.session.Store(s.Started.UnixNano())
			a.ack(q, "Вход выполнен")
			a.finishPad("🔓 Вход выполнен. Блокировка после 24 часов бездействия.")
			return a.handle(update{Message: &message{Thread: thread, Text: "/start"}})
		}
		if s.BlockedUntil.After(now) {
			a.ack(q, "Ввод заблокирован на 30 минут")
			a.finishPad("🔒 Пять ошибок. Следующая попытка через 30 минут.")
			which := "основном"
			if a != primary {
				which = "втором"
			}
			primary.securityNote(0, "⚠️ Пять неверных PIN на "+which+" аккаунте. Ввод заблокирован на 30 минут. Если это были не вы, проверьте сеансы Telegram.", nil)
		} else {
			a.ack(q, fmt.Sprintf("Неверный PIN. Осталось попыток: %d", access.MaxAttempts-s.Failures))
		}
		return nil
	default:
		if len(p.digits) == 12 {
			a.ack(q, "Максимум 12 цифр")
			return nil
		}
		p.digits = append(p.digits, key)
	}
	a.ack(q, fmt.Sprintf("Введено цифр: %d", len(p.digits)))
	return nil
}

func (a *app) stopJobs() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, stop := range a.jobs {
		stop()
	}
}
func (a *app) lock(root string) error {
	a.clearPad()
	a.stopJobs()
	a.revoke = nil
	_, s, e := access.Load(root, a.authDir)
	if e != nil {
		return e
	}
	s.Lock()
	return s.Save(a.authDir)
}
func (a *app) showAccounts(second *app, thread int64, now time.Time) error {
	text := "Аккаунты Telegram. Список телефонов и компьютеров доступен только в настройках самого Telegram."
	for i, x := range []*app{a, second} {
		if x == nil {
			text += "\n2. Не подключён"
			continue
		}
		_, s, e := access.Load(a.authDir, x.authDir)
		if e != nil {
			return e
		}
		status := "заблокирован"
		if s.Open(now) {
			status = "открыт"
		} else if now.Before(s.BlockedUntil) {
			status = "ввод временно заблокирован"
		}
		text += fmt.Sprintf("\n%d. ID …%04d · %s", i+1, x.owner%10000, status)
	}
	a.securityNote(thread, text+"\n/lock — заблокировать оба\n/revoke — отключить второй", nil)
	return nil
}
func (a *app) revokeSecond(second **app, q *callback, thread int64, now time.Time) error {
	b := *second
	if b == nil {
		a.ack(q, "Нет второго аккаунта")
		if q == nil {
			a.securityNote(thread, "Второй аккаунт не подключён.", nil)
		}
		return nil
	}
	if q == nil {
		r := &approval{nonce: rand.Text(), owner: b.owner, until: now.Add(5 * time.Minute)}
		r.message = a.securityNote(thread, fmt.Sprintf("Отключить второй аккаунт …%04d? Его история останется в закрытом локальном архиве.", b.owner%10000), keys{{button("Отключить", "revoke:yes:"+r.nonce), button("Отмена", "revoke:no:"+r.nonce)}})
		a.revoke = r
		return nil
	}
	r := a.revoke
	if r == nil || !now.Before(r.until) || r.owner != b.owner || r.message != q.Message.ID || r.message == 0 || (q.Data != "revoke:yes:"+r.nonce && q.Data != "revoke:no:"+r.nonce) {
		a.ack(q, "Подтверждение устарело")
		return nil
	}
	a.revoke = nil
	if q.Data == "revoke:no:"+r.nonce {
		a.ack(q, "Отменено")
		return nil
	}
	if e := os.Remove(filepath.Join(a.authDir, "second.id")); e != nil {
		return e
	}
	*second = nil
	b.stopJobs()
	b.clearPad()
	b.cancelAccount()
	b.wg.Wait()
	if e := b.db.Close(); e != nil {
		return e
	}
	if e := os.Rename(b.authDir, filepath.Join(a.authDir, "revoked-"+rand.Text())); e != nil {
		return e
	}
	a.ack(q, "Доступ отозван")
	a.securityNote(thread, "Второй аккаунт отключён. Для новой привязки потребуется новое приглашение.", nil)
	return nil
}

// dispatch is the only entry point from Telegram. Unknown senders may only
// submit a local invitation, never a PIN, account command or model request.
func (a *app) dispatch(u update, second **app, now time.Time) error {
	t := accountFor(u, a, *second)
	if t == nil {
		if *second == nil && u.Message != nil && strings.HasPrefix(u.Message.Text, "/connect ") {
			if _, _, e := access.Load(a.authDir, a.authDir); e != nil {
				return nil
			}
			_, e := a.tryLink(a.authDir, u)
			return e
		}
		return nil
	}
	q := u.Callback
	m := u.Message
	cmd := ""
	if q != nil {
		m = q.Message
	} else if len(m.Forward) == 0 {
		cmd = strings.TrimSpace(m.Text)
	}
	thread := m.Thread
	v, s, e := access.Load(a.authDir, t.authDir)
	if e != nil {
		if !errors.Is(e, os.ErrNotExist) {
			log.Print("Проверка PIN недоступна, доступ закрыт")
		}
		t.ack(q, "Доступ закрыт")
		t.securityNote(thread, "🔒 Задайте PIN на Mac через scripts/pin.command. Не присылайте его сообщением.", nil)
		return nil
	}
	if cmd == "/lock" {
		if t == a {
			a.pendingLink = nil
			if err := os.Remove(filepath.Join(a.authDir, "invite")); err != nil && !os.IsNotExist(err) {
				return err
			}
			if *second != nil {
				if err := (*second).lock(a.authDir); err != nil {
					return err
				}
			}
		}
		if err := t.lock(a.authDir); err != nil {
			return err
		}
		t.securityNote(thread, "🔒 Доступ заблокирован. Для входа отправьте /start.", nil)
		return nil
	}
	if now.Before(s.BlockedUntil) {
		t.ack(q, "Ввод временно заблокирован")
		if q == nil {
			t.securityNote(thread, fmt.Sprintf("🔒 Повторите через %d мин.", int(s.BlockedUntil.Sub(now)/time.Minute)+1), nil)
		}
		return nil
	}
	if q != nil && strings.HasPrefix(q.Data, "pin:") {
		return t.enter(a, q, thread, v, &s, now)
	}
	if !s.Touch(now) {
		t.ack(q, "Сначала войдите по PIN")
		t.prompt(thread, now)
		return nil
	}
	t.session.Store(s.Started.UnixNano())
	if e = s.Save(t.authDir); e != nil {
		return e
	}
	if q != nil && strings.HasPrefix(q.Data, "link:") {
		if t != a || *second != nil {
			t.ack(q, "Нет доступа")
			return nil
		}
		linked, err := a.confirmLink(a.authDir, u)
		if linked != nil {
			*second = linked
		}
		return err
	}
	if cmd == "/devices" || cmd == "/revoke" || q != nil && strings.HasPrefix(q.Data, "revoke:") {
		if t != a {
			t.ack(q, "Только основной аккаунт")
			if q == nil {
				t.securityNote(thread, "Управление доступно только основному аккаунту.", nil)
			}
			return nil
		}
		if cmd == "/devices" {
			return a.showAccounts(*second, thread, now)
		}
		return a.revokeSecond(second, q, thread, now)
	}
	// Do not test plaintext guesses against the verifier in an open session.
	plain := strings.TrimSpace(m.Text)
	if q == nil && (access.Valid([]byte(plain)) || strings.HasPrefix(plain, "/pin") || strings.HasPrefix(plain, "/connect ")) {
		t.securityNote(thread, "Коды из 6–12 цифр не передаю модели. Для обычного числа добавьте пояснение. PIN вводите только кнопками после /lock.", nil)
		return nil
	}
	return t.handle(u)
}
