package main

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"telegram-gpt/internal/plan"
)

const usageURL = "https://chatgpt.com/settings/usage"

var minsk = time.FixedZone("Минск", 3*3600)

type snapshot struct {
	w  plan.Window
	at time.Time
}
type quotas struct {
	sync.Mutex
	five, week snapshot
	pause      *plan.Limited
}

var shared quotas // One Plus subscription for both Telegram accounts.
func (q *quotas) update(l plan.Limits) {
	q.Lock()
	defer q.Unlock()
	for _, w := range []plan.Window{l.Primary, l.Secondary} {
		if !w.Valid() {
			continue
		}
		s := snapshot{w, time.Now()}
		if w.Minutes == 300 {
			q.five = s
		} else {
			q.week = s
		}
	}
}
func stamp(t time.Time) string { return t.In(minsk).Format("02.01 15:04") }
func (s snapshot) line(label string, now time.Time) string {
	t := time.Unix(s.w.Reset, 0)
	if s.at.IsZero() || now.Sub(s.at) > 15*time.Minute || now.Before(s.at) || s.w.Reset != 0 && !t.After(now) {
		return label + " · нет данных"
	}
	left := 100 - *s.w.Used
	text := fmt.Sprintf("%s · осталось %.1f%%", label, left)
	if left == 0 {
		text = "⛔ " + label + " · 0% · лимит исчерпан"
	} else if left < 0.1 {
		text = label + " · осталось <0.1%"
	}
	if t.After(now) && t.Sub(now) <= time.Duration(s.w.Minutes+1)*time.Minute {
		text += " · сброс " + stamp(t)
	} else {
		text += " · сброс неизвестен"
	}
	return text
}
func (q *quotas) lines() string {
	q.Lock()
	defer q.Unlock()
	now := time.Now()
	if q.five.at.IsZero() && q.week.at.IsZero() {
		return "5 ч и неделя · проверить в настройках ↗"
	}
	return q.five.line("5 ч", now) + "\n" + q.week.line("Неделя", now) + " · UTC+3"
}
func (a *app) meter(c chat) plan.Meter {
	session := a.session.Load()
	return plan.Meter{Limits: shared.update, Record: func(tokens *int64) {
		if _, err := a.db.Exec("INSERT INTO usage_log(chat,session,tokens) VALUES(?,?,?)", c.id, session, tokens); err != nil {
			log.Print("Не удалось сохранить расход токенов")
			a.missing.Store(true)
		}
	}}
}
func share(part, total int64) string {
	if total <= 0 || part < 0 || part > total {
		return "—"
	}
	percentage := 100 * float64(part) / float64(total)
	if part > 0 && percentage < 0.1 {
		return "<0,1%"
	}
	if part < total && percentage > 99.9 {
		return ">99,9%"
	}
	return strings.Replace(strings.TrimSuffix(fmt.Sprintf("%.1f", percentage), ".0"), ".", ",", 1) + "%"
}

// These ratios describe this Telegram account's recorded bot activity only.
// Adding them would double-count messages in the current chat and session.
func (a *app) usage(c chat) string {
	var total, session, chatTotal, unknown int64
	err := a.db.QueryRow(`SELECT coalesce(sum(tokens),0),
 coalesce(sum(tokens) FILTER(WHERE session=?),0),
 coalesce(sum(tokens) FILTER(WHERE chat=?),0),
 count(*)-count(tokens) FROM usage_log`, a.session.Load(), c.id).Scan(&total, &session, &chatTotal, &unknown)
	result := "📊 Plus · " + shared.lines()
	if err != nil || a.missing.Load() {
		return result + "\nСтатистика бота недоступна"
	}
	if total == 0 || unknown > 0 && (session == 0 || chatTotal == 0) {
		return result + "\nСеанс и чат · пока нет данных"
	}
	result += "\nДоля переписки в боте · сеанс " + share(session, total) + " · чат " + share(chatTotal, total)
	if unknown > 0 {
		result += " (неполные данные)"
	}
	return result
}
func manageUsage() obj { return obj{"text": "Лимиты Plus ↗", "url": usageURL} }
func usageMenu(c chat) keys {
	return append(keys{{manageUsage(), c.b("📊 Расход", "usage")}}, c.menu()...)
}

func (q *quotas) block(l *plan.Limited) {
	q.Lock()
	defer q.Unlock()
	if l.Exhausted || !l.Retry.IsZero() {
		q.pause = l
	}
}

func (q *quotas) blocked(now time.Time, resume bool) *plan.Limited {
	q.Lock()
	defer q.Unlock()
	if p := q.pause; p != nil && ((!p.Retry.IsZero() && !now.Before(p.Retry)) || (resume && p.Retry.IsZero())) {
		q.pause = nil
	}
	return q.pause
}
func limitMenu(c chat, e *plan.Limited) keys {
	k := usageMenu(c)
	if e.Exhausted && e.Retry.IsZero() {
		k = append(keys{{manageUsage()}, {c.b("Проверил лимиты · снять паузу", "resumeplan")}}, c.menu()...)
	}
	return k
}
func limitMessage(e *plan.Limited) string {
	label := "OpenAI временно ограничил запросы."
	if e.Exhausted {
		label = "Достигнут лимит приложения или плана ChatGPT. Проверьте остаток в настройках."
	}
	if !e.Retry.IsZero() {
		label += " Повторите после " + e.Retry.In(minsk).Format("02.01 15:04:05") + " (UTC+3)."
	} else {
		label += " Срок ожидания не передан."
	}
	return label + " Черновик сохранён.\n" + shared.lines()
}
