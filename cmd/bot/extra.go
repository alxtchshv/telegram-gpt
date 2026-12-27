package main

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"telegram-gpt/internal/files"
)

func (a *app) extra(c chat, cmd, arg string, ask func(string, string) error) error {
	say := func(s string, k keys) error { return a.say(c, s, k) }
	switch cmd {
	case "formats":
		return say("Сохранить последний ответ или распознать последнее фото", keys{{c.b("Word", "export docx"), c.b("PDF", "export pdf")}, {c.b("PowerPoint", "export pptx"), c.b("Excel", "export xlsx")}, {c.b("Markdown", "file"), c.b("OCR", "ocr")}, {c.b("Меню", "start")}})
	case "ocr", "export":
		var data []byte
		if cmd == "ocr" {
			var id string
			if e := a.db.QueryRow("SELECT file FROM items WHERE chat=? AND name='photo.jpg' ORDER BY id DESC LIMIT 1", c.id).Scan(&id); e != nil {
				return say("Пришлите фото", c.menu())
			}
			var e error
			data, e = a.download(a.ctx, id)
			if e != nil {
				return say("Фото недоступно", c.menu())
			}
			arg = "ocr"
		} else {
			if arg != "docx" && arg != "pdf" && arg != "pptx" && arg != "xlsx" {
				return say("Выберите формат", c.menu())
			}
			if e := a.db.QueryRow("SELECT text FROM items WHERE chat=? AND role='assistant' ORDER BY id DESC LIMIT 1", c.id).Scan(&data); e != nil {
				return say("Сначала получите ответ", c.menu())
			}
		}
		out, e := files.Export(a.ctx, arg, data)
		if e != nil {
			return say("Не удалось создать файл. Проверьте Python и зависимости.", c.menu())
		}
		if cmd == "ocr" {
			arg = "txt"
		}
		if e = a.document(a.ctx, c.thread, "answer."+arg, out); e != nil {
			return say("Не удалось отправить файл", c.menu())
		}
		return nil
	case "search":
		if arg == "" {
			return ask("search", "Введите фразу для поиска")
		}
		rows, e := a.db.Query("SELECT chats.id,chats.name,items.text FROM items JOIN chats ON items.chat=chats.id WHERE instr(items.text,?)>0 ORDER BY items.id DESC LIMIT 12", arg)
		if e != nil {
			return e
		}
		defer rows.Close()
		var k keys
		for rows.Next() {
			var id int64
			var name, text string
			if e = rows.Scan(&id, &name, &text); e != nil {
				return e
			}
			k = append(k, row{c.b(cut(name+" · "+text, 50), fmt.Sprint("open ", id))})
		}
		if e = rows.Err(); e != nil {
			return e
		}
		return say("Совпадений (до 12) · "+fmt.Sprint(len(k)), append(k, row{c.b("Меню", "start")}))
	case "memory", "remember", "forget", "change", "knowledge", "view":
		first, rest, _ := strings.Cut(arg, " ")
		n, _ := strconv.ParseInt(first, 10, 64)
		switch cmd {
		case "remember":
			if arg == "" {
				return ask("remember", "Введите факт для общей памяти")
			}
			_, e := a.db.Exec("INSERT INTO memory(text) VALUES(?)", arg)
			if e != nil {
				return e
			}
		case "knowledge":
			var id, name string
			if e := a.db.QueryRow("SELECT file,name FROM items WHERE chat=? AND file!='' ORDER BY id DESC LIMIT 1", c.id).Scan(&id, &name); e != nil {
				return say("Добавьте документ в черновик", c.menu())
			}
			b, e := a.download(a.ctx, id)
			if e != nil {
				return say("Файл недоступен", c.menu())
			}
			text, e := files.Convert(a.ctx, strings.ToLower(filepath.Ext(name)), b)
			if e != nil {
				return say("Для базы знаний используйте Office или текст до 180 КБ", c.menu())
			}
			if _, e = a.db.Exec("INSERT INTO memory(text,document) VALUES(?,1)", string(text)); e != nil {
				return e
			}
		case "forget":
			if _, e := a.db.Exec("DELETE FROM memory WHERE id=?", n); e != nil {
				return e
			}
		case "view":
			var text string
			if e := a.db.QueryRow("SELECT text FROM memory WHERE id=?", n).Scan(&text); e != nil {
				return say("Запись недоступна", c.menu())
			}
			if len(text) > 3500 {
				if e := a.document(a.ctx, c.thread, "memory.txt", []byte(text)); e != nil {
					return say("Не удалось отправить запись", c.menu())
				}
				text = "Полная запись в файле"
			}
			return say(text, keys{{c.b("Изменить", "change "+first), c.b("Удалить", "forget "+first)}, {c.b("Назад", "memory")}})
		case "change":
			if rest == "" {
				return ask("change "+first, "Введите новый текст")
			}
			if _, e := a.db.Exec("UPDATE memory SET text=? WHERE id=?", rest, n); e != nil {
				return e
			}
		}
		k := keys{{c.b("Добавить факт", "remember"), c.b("Последний документ в базу", "knowledge")}, {c.b("Вкл / выкл", "memorytoggle"), c.b("Меню", "start")}}
		rows, e := a.db.Query("SELECT id,text,document FROM memory ORDER BY id DESC LIMIT 80")
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var text string
			var doc bool
			if e = rows.Scan(&id, &text, &doc); e != nil {
				return e
			}
			if doc {
				text = "📄 " + text
			}
			k = append(k, row{c.b(cut(text, 45), fmt.Sprint("view ", id))})
		}
		if e = rows.Err(); e != nil {
			return e
		}
		return say("Общая память и база знаний. При включённой памяти записи передаются модели в каждом запросе.", k)
	}
	return say("Команда не найдена. /help", c.menu())
}
