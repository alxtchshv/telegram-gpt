package main

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type chat struct {
	id, thread                   int64
	name, model, effort, pending string
	pinned, collect, memory      bool
	profile                      int
}

var profiles = []string{"Обычный", "Программирование", "Учёба", "Только ответы", "Подробное объяснение", "Создание презентаций"}

func cut(s string, n int) string {
	if utf8.RuneCountInString(s) > n {
		return string([]rune(s)[:n])
	}
	return s
}
func (a *app) get(id int64) (chat, error) {
	var c chat
	err := a.db.QueryRow("SELECT id,coalesce(thread,0),name,model,effort,pending,pinned,collect,memory,profile FROM chats WHERE id=?", id).Scan(&c.id, &c.thread, &c.name, &c.model, &c.effort, &c.pending, &c.pinned, &c.collect, &c.memory, &c.profile)
	if c.model == "" {
		c.model = a.models[0].Slug
	}
	return c, err
}
func (a *app) create(thread int64, name string) (chat, error) {
	if name == "" {
		name = "Новый чат"
	}
	r, e := a.db.Exec("INSERT INTO chats(thread,name) VALUES(?,?)", thread, name)
	if e != nil {
		return chat{}, e
	}
	id, e := r.LastInsertId()
	if e != nil {
		return chat{}, e
	}
	_, e = a.db.Exec("UPDATE state SET active=?", id)
	if e != nil {
		return chat{}, e
	}
	return a.get(id)
}
func (a *app) current(thread int64, name string) (chat, error) {
	var id int64
	var e error
	if thread > 0 {
		e = a.db.QueryRow("SELECT id FROM chats WHERE thread=?", thread).Scan(&id)
	} else if a.topics {
		e = a.db.QueryRow("SELECT id FROM chats WHERE thread=0 ORDER BY id LIMIT 1").Scan(&id)
	} else {
		e = a.db.QueryRow("SELECT id FROM chats WHERE id=(SELECT active FROM state)").Scan(&id)
	}
	if errors.Is(e, sql.ErrNoRows) {
		return a.create(thread, name)
	}
	if e != nil {
		return chat{}, e
	}
	return a.get(id)
}
func (c chat) b(label, action string) obj { return button(label, fmt.Sprintf("%d:%s", c.id, action)) }
func (c chat) menu() keys {
	return keys{{c.b("📥 Черновик", "draft"), c.b("📂 Чаты", "chats"), c.b("＋ Новый", "new")}, {c.b("🧠 Модель", "model"), c.b("⚙ Настройки", "settings"), c.b("Память", "memory")}, {c.b("🔄 Повторить", "retry"), c.b("Остановить", "stop"), c.b("📄 Файлы", "formats")}}
}
func (a *app) say(c chat, text string, k keys) error {
	_, e := a.send(a.ctx, c.thread, cut(text, 3900), k)
	if e != nil {
		log.Print(e)
	}
	return nil
}
func (a *app) draft(c chat) error {
	var n, p, d, last int
	e := a.db.QueryRow("SELECT count(*) FILTER(WHERE file=''),count(*) FILTER(WHERE name='photo.jpg'),count(*) FILTER(WHERE file!='' AND name!='photo.jpg'),coalesce(max(id),0) FROM items WHERE chat=? AND role='draft'", c.id).Scan(&n, &p, &d, &last)
	if e != nil {
		return e
	}
	if last == 0 {
		return a.say(c, "Черновик пуст · "+c.name, c.menu())
	}
	return a.say(c, fmt.Sprintf("📥 Подготовка запроса\n📂 %s\n📝 Сообщений — %d\n🖼 Фотографий — %d\n📎 Документов — %d\n%s", c.name, n, p, d, c.model), keys{{c.b("🚀 Отправить", fmt.Sprint("send ", last))}, {c.b("📂 Сменить чат", "move"), c.b("🧠 Модель", "model")}, {c.b("↩ Удалить последнее", fmt.Sprint("undo ", last)), c.b("Отменить", fmt.Sprint("cancel ", last))}, {c.b("Меню", "start")}})
}
func (a *app) handle(u update) error {
	var c chat
	var e error
	m := u.Message
	raw := ""
	if q := u.Callback; q != nil {
		if e = a.call(a.ctx, "answerCallbackQuery", obj{"callback_query_id": q.ID}, nil); e != nil {
			log.Print(e)
		}
		id, data, ok := strings.Cut(q.Data, ":")
		if !ok {
			return nil
		}
		n, _ := strconv.ParseInt(id, 10, 64)
		c, e = a.get(n)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		raw = "/" + data
	} else {
		name := ""
		if m.Topic != nil {
			name = m.Topic.Name
		}
		c, e = a.current(m.Thread, name)
		if m.Topic != nil {
			return e
		}
		if len(m.Forward) == 0 && m.Group == "" && m.Document == nil && len(m.Photo) == 0 {
			raw = m.Text
		}
	}
	if e != nil {
		return e
	}
	if m != nil && !strings.HasPrefix(raw, "/") {
		if c.pending != "" && raw != "" {
			raw = "/" + c.pending + " " + raw
			if _, e = a.db.Exec("UPDATE chats SET pending='' WHERE id=?", c.id); e != nil {
				return e
			}
		} else {
			return a.add(c, m)
		}
	}
	cmd, arg, _ := strings.Cut(strings.TrimPrefix(raw, "/"), " ")
	arg = strings.TrimSpace(arg)
	num, _ := strconv.ParseInt(arg, 10, 64)
	say := func(s string, k keys) error { return a.say(c, s, k) }
	set := func(query string, args ...any) error { _, err := a.db.Exec(query, append(args, c.id)...); return err }
	ask := func(action, prompt string) error {
		if e := set("UPDATE chats SET pending=? WHERE id=?", action); e != nil {
			return e
		}
		return say(prompt, keys{{c.b("Отмена", "start")}})
	}
	switch cmd {
	case "resumeplan":
		if u.Callback == nil {
			return say("Сначала откройте /usage", usageMenu(c))
		}
		if p := shared.blocked(time.Now(), true); p != nil {
			return say(limitMessage(p), limitMenu(c, p))
		}
		return say("Можно отправить запрос. Черновик не отправлялся.", usageMenu(c))
	case "usage":
		details := a.usage(c) + "\n\nPlus — последние данные OpenAI за 15 минут. Точный расход лимита по чатам OpenAI не сообщает.\n\nЗа 100% в боте принят весь учтённый объём запросов и ответов этого Telegram-аккаунта. Сеанс — с входа по PIN, чат — за всё время учёта. Доли пересекаются."
		if p := shared.blocked(time.Now(), false); p != nil {
			return say(details+"\n\n"+limitMessage(p), limitMenu(c, p))
		}
		return say(details, usageMenu(c))
	case "start", "help":
		if e = set("UPDATE chats SET pending='' WHERE id=?"); e != nil {
			return e
		}
		return say("📂 "+c.name+" · "+c.model+"\nОтправьте вопрос или перешлите материалы. Фото и документы собираются до нажатия «Отправить». Инструкцию можно добавить следующим сообщением.\n/new /chats /rename /delete /clear /model /memory /settings /stop /retry /usage /help", c.menu())
	case "new":
		var thread int64
		if a.topics {
			var topic struct {
				ID int64 `json:"message_thread_id"`
			}
			if e = a.call(a.ctx, "createForumTopic", obj{"chat_id": a.owner, "name": "Новый чат"}, &topic); e != nil {
				return say("Не удалось создать тему. Попробуйте ещё раз.", c.menu())
			}
			thread = topic.ID
		}
		other, e := a.create(thread, "")
		if e != nil {
			return e
		}
		return a.say(other, "Новый чат. Отправьте первый вопрос.", other.menu())
	case "chats", "move", "page", "movepage":
		moving := cmd == "move" || cmd == "movepage"
		action := "open "
		page := "page "
		if moving {
			action = "transfer "
			page = "movepage "
		}
		if num < 0 {
			num = 0
		}
		rows, e := a.db.Query("SELECT id,name,pinned FROM chats ORDER BY pinned DESC,id DESC LIMIT 11 OFFSET ?", num)
		if e != nil {
			return e
		}
		defer rows.Close()
		var k keys
		for rows.Next() {
			var id int64
			var name string
			var pin bool
			if e = rows.Scan(&id, &name, &pin); e != nil {
				return e
			}
			if len(k) == 10 {
				k = append(k, row{c.b("Далее", page+fmt.Sprint(num+10))})
				break
			}
			if pin {
				name = "⭐ " + name
			}
			k = append(k, row{c.b(cut(name, 40), action+fmt.Sprint(id))})
		}
		if num > 0 {
			k = append(k, row{c.b("Назад", page+fmt.Sprint(num-10))})
		}
		k = append(k, row{c.b("＋ Новый", "new"), c.b("🔎 Поиск", "search")})
		if e = rows.Err(); e != nil {
			return e
		}
		return say("Выберите чат", k)
	case "open", "transfer":
		target, e := a.get(num)
		if e != nil {
			return say("Чат недоступен", c.menu())
		}
		if cmd == "transfer" && num != c.id {
			if a.busy(c.id) || a.busy(num) {
				return say("Сначала остановите генерацию", c.menu())
			}
			if e = set("UPDATE items SET chat=? WHERE role='draft' AND chat=?", num); e != nil {
				return e
			}
		}
		if _, e = a.db.Exec("UPDATE state SET active=?", num); e != nil {
			return e
		}
		return a.draft(target)
	case "rename":
		if arg == "" {
			return ask("rename", "Введите название чата")
		}
		return a.rename(c, cut(arg, 80), true)
	case "delete", "clear":
		return say("Подтвердите действие для «"+c.name+"». Очистка начинает новый контекст, удаление стирает историю чата.", keys{{c.b("Подтверждаю", "confirm "+cmd), c.b("Отмена", "start")}})
	case "confirm":
		if u.Callback == nil || a.busy(c.id) {
			return say("Используйте кнопку после остановки генерации", c.menu())
		}
		if arg == "delete" {
			if c.thread > 0 {
				if e = a.call(a.ctx, "deleteForumTopic", obj{"chat_id": a.owner, "message_thread_id": c.thread}, nil); e != nil {
					return say("Telegram не удалил тему. История сохранена.", c.menu())
				}
			}
			if e = set("DELETE FROM chats WHERE id=?"); e != nil {
				return e
			}
			return a.say(chat{}, "Чат удалён. /chats", nil)
		}
		if arg == "clear" {
			if e = set("UPDATE chats SET cleared=(SELECT coalesce(max(id),0) FROM items WHERE chat=? AND role!='draft'),summary='',summarized=0 WHERE id=?", c.id); e != nil {
				return e
			}
			return say("Контекст очищен. История сохранена.", c.menu())
		}
	case "settings", "pin", "collect", "memorytoggle", "profile":
		if cmd == "pin" {
			c.pinned = !c.pinned
		}
		if cmd == "collect" {
			c.collect = !c.collect
		}
		if cmd == "memorytoggle" {
			c.memory = !c.memory
		}
		if cmd == "profile" && num >= 0 && num < int64(len(profiles)) {
			c.profile = int(num)
		}
		if e = set("UPDATE chats SET pinned=?,collect=?,memory=?,profile=? WHERE id=?", c.pinned, c.collect, c.memory, c.profile); e != nil {
			return e
		}
		mode := "Быстрый"
		if c.collect {
			mode = "Сбор"
		}
		mem := "вкл"
		if !c.memory {
			mem = "выкл"
		}
		k := keys{{c.b("Режим · "+mode, "collect"), c.b("Память · "+mem, "memorytoggle")}, {c.b("⭐ Закрепить / снять", "pin"), c.b("Переименовать", "rename")}, {c.b("Очистить контекст", "clear"), c.b("Удалить чат", "delete")}}
		for i, p := range profiles {
			k = append(k, row{c.b(p, fmt.Sprint("profile ", i))})
		}
		return say(c.name+" · "+profiles[c.profile], append(k, row{c.b("Меню", "start")}))
	case "model", "choose", "effort":
		if cmd == "model" {
			var k keys
			for i, m := range a.models {
				k = append(k, row{c.b(m.Name, fmt.Sprint("choose ", i))})
			}
			return say("Модель · "+c.model+"\nИспользуется план ChatGPT", append(k, row{manageUsage()}))
		}
		if cmd == "choose" && num >= 0 && num < int64(len(a.models)) {
			model := a.models[num]
			if e = set("UPDATE chats SET model=?,effort='' WHERE id=?", model.Slug); e != nil {
				return e
			}
			k := keys{{c.b("По умолчанию", "draft")}}
			for _, l := range model.Levels {
				k = append(k, row{c.b(l.Effort, "effort "+l.Effort)})
			}
			return say("Глубина рассуждения · "+model.Name, k)
		}
		for _, model := range a.models {
			if model.Slug == c.model {
				for _, l := range model.Levels {
					if arg == l.Effort {
						if e = set("UPDATE chats SET effort=? WHERE id=?", arg); e != nil {
							return e
						}
						return a.draft(c)
					}
				}
			}
		}
	case "draft":
		return a.draft(c)
	case "send", "undo", "cancel":
		var last int64
		if e = a.db.QueryRow("SELECT coalesce(max(id),0) FROM items WHERE chat=? AND role='draft'", c.id).Scan(&last); e != nil {
			return e
		}
		if last != num || num == 0 || a.busy(c.id) {
			return a.draft(c)
		}
		if cmd == "send" {
			return a.start(c, last)
		}
		if cmd == "undo" {
			e = set("DELETE FROM items WHERE id=? AND role='draft' AND chat=?", last)
		} else {
			e = set("DELETE FROM items WHERE role='draft' AND chat=?")
		}
		if e != nil {
			return e
		}
		return a.draft(c)
	case "retry":
		return a.retry(c)
	case "stop":
		a.mu.Lock()
		if cancel := a.jobs[c.id]; cancel != nil {
			cancel()
		}
		a.mu.Unlock()
		return say("Остановка запрошена", c.menu())
	case "file":
		var text string
		if e = a.db.QueryRow("SELECT text FROM items WHERE chat=? AND role='assistant' ORDER BY id DESC LIMIT 1", c.id).Scan(&text); e != nil {
			return say("Нет ответа", c.menu())
		}
		if e = a.document(a.ctx, c.thread, "answer.md", []byte(text)); e != nil {
			return say("Ошибка отправки файла", c.menu())
		}
		return nil
	default:
		return a.extra(c, cmd, arg, ask)
	}
	return say("Кнопка устарела", c.menu())
}
func (a *app) rename(c chat, name string, notify bool) error {
	if c.thread > 0 {
		if e := a.call(a.ctx, "editForumTopic", obj{"chat_id": a.owner, "message_thread_id": c.thread, "name": name}, nil); e != nil && notify {
			return a.say(c, "Telegram не изменил название", c.menu())
		}
	}
	_, e := a.db.Exec("UPDATE chats SET name=? WHERE id=?", name, c.id)
	if e == nil && notify {
		return a.say(c, "Новое название · "+name, c.menu())
	}
	return e
}
