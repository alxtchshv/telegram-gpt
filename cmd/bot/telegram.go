package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

type obj = map[string]any
type user struct {
	ID  int64
	Bot bool `json:"is_bot"`
}
type file struct {
	ID   string `json:"file_id"`
	Size int64  `json:"file_size"`
	Name string `json:"file_name"`
}
type message struct {
	ID     int64 `json:"message_id"`
	Thread int64 `json:"message_thread_id"`
	From   user
	Chat   struct {
		ID   int64
		Type string
	}
	Text, Caption string
	Photo         []file
	Voice         *file
	Document      *file
	Forward       json.RawMessage        `json:"forward_origin"`
	Group         string                 `json:"media_group_id"`
	Topic         *struct{ Name string } `json:"forum_topic_created"`
}
type callback struct {
	ID, Data string
	From     user
	Message  *message
}
type update struct {
	ID       int64 `json:"update_id"`
	Message  *message
	Callback *callback `json:"callback_query"`
}

func (u update) valid(owner, bot int64) bool {
	if owner <= 0 {
		return false
	}
	m := u.Message
	if c := u.Callback; c != nil {
		if m != nil || c.From.ID != owner || c.From.Bot || c.Message == nil || c.Message.From.ID != bot || c.Message.ID <= 0 {
			return false
		}
		m = c.Message
	} else if m == nil || m.From.ID != owner || m.From.Bot {
		return false
	}
	return m.Chat.Type == "private" && m.Chat.ID == owner
}

type telegram struct {
	token      string
	owner, bot int64
	topics     bool
	http       *http.Client
}

func (a *telegram) call(ctx context.Context, method string, p obj, dst any) error {
	data, e := json.Marshal(p)
	if e != nil {
		return e
	}
	return a.post(ctx, method, "application/json", bytes.NewReader(data), dst)
}
func (a *telegram) post(ctx context.Context, method, ct string, data io.Reader, dst any) error {
	req, e := http.NewRequestWithContext(ctx, "POST", "https://api.telegram.org/bot"+a.token+"/"+method, data)
	if e != nil {
		return errors.New("адрес Telegram")
	}
	req.Header.Set("Content-Type", ct)
	res, e := a.http.Do(req)
	if e != nil {
		return errors.New("нет связи с Telegram")
	}
	defer res.Body.Close()
	var envelope struct {
		OK         bool
		Result     json.RawMessage
		Parameters struct {
			Delay int `json:"retry_after"`
		}
	}
	if json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&envelope) != nil {
		return errors.New("формат Telegram")
	}
	if !envelope.OK {
		if d := envelope.Parameters.Delay; d > 0 && d <= 60 {
			select {
			case <-ctx.Done():
			case <-time.After(time.Duration(d) * time.Second):
			}
		}
		return fmt.Errorf("%s HTTP %d", method, res.StatusCode)
	}
	if dst != nil {
		return json.Unmarshal(envelope.Result, dst)
	}
	return nil
}
func (a *telegram) download(ctx context.Context, id string) ([]byte, error) {
	var f struct {
		Path string `json:"file_path"`
	}
	if e := a.call(ctx, "getFile", obj{"file_id": id}, &f); e != nil {
		return nil, e
	}
	if f.Path == "" || strings.ContainsAny(f.Path, "?%#\\") || strings.Contains(f.Path, "..") {
		return nil, errors.New("путь файла отклонён")
	}
	r, e := http.NewRequestWithContext(ctx, "GET", "https://api.telegram.org/file/bot"+a.token+"/"+f.Path, nil)
	if e != nil {
		return nil, errors.New("путь Telegram")
	}
	res, e := a.http.Do(r)
	if e != nil {
		return nil, errors.New("не удалось скачать файл")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, errors.New("ошибка загрузки Telegram")
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, 20<<20+1))
	if e != nil || len(b) > 20<<20 {
		return nil, errors.New("ошибка чтения или файл больше 20 МиБ")
	}
	return b, nil
}

type row []obj
type keys []row

func button(text, data string) obj { return obj{"text": text, "callback_data": data} }
func (a *telegram) send(ctx context.Context, thread int64, text string, k keys) (int64, error) {
	p := obj{"chat_id": a.owner, "text": text}
	if thread > 0 {
		p["message_thread_id"] = thread
	}
	if len(k) > 0 {
		p["reply_markup"] = obj{"inline_keyboard": k}
	}
	var m message
	e := a.call(ctx, "sendMessage", p, &m)
	return m.ID, e
}
func (a *telegram) document(ctx context.Context, thread int64, name string, data []byte) error {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	w.WriteField("chat_id", fmt.Sprint(a.owner))
	if thread > 0 {
		w.WriteField("message_thread_id", fmt.Sprint(thread))
	}
	f, e := w.CreateFormFile("document", name)
	if e != nil {
		return e
	}
	f.Write(data)
	w.Close()
	return a.post(ctx, "sendDocument", w.FormDataContentType(), &b, nil)
}

// restrictAccess disables entry points that this personal bot does not use.
// Every incoming message still has to pass update.valid.
func (a *telegram) restrictAccess(ctx context.Context) error {
	settings := obj{"can_join_groups": false, "can_read_all_group_messages": false, "supports_guest_queries": false, "can_communicate_with_bots": false}
	if err := a.call(ctx, "setMySettings", settings, nil); err != nil {
		return err
	}
	var info map[string]json.RawMessage
	if err := a.call(ctx, "getMe", obj{}, &info); err != nil {
		return err
	}
	var id int64
	if json.Unmarshal(info["id"], &id) != nil || id != a.bot {
		return errors.New("не удалось подтвердить бота")
	}
	for key := range settings {
		raw, exists := info[key]
		if (!exists && key == "can_join_groups") || (exists && string(raw) != "false") {
			return fmt.Errorf("Telegram не подтвердил отключение %s", key)
		}
	}
	fmt.Println("Telegram подтвердил ограничения группы, гостевого доступа и общения с ботами")
	return nil
}
