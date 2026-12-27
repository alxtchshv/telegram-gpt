package main

import (
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
	"html"
	"net/url"
	"strings"
)

func chunks(markdown string) []string {
	src := []byte(markdown)
	root := goldmark.DefaultParser().Parse(text.NewReader(src))
	var out []string
	var b strings.Builder
	var stack [][2]string
	count := 0
	flush := func() {
		if count == 0 {
			return
		}
		for i := len(stack) - 1; i >= 0; i-- {
			b.WriteString(stack[i][1])
		}
		out = append(out, b.String())
		b.Reset()
		count = 0
		for _, tag := range stack {
			b.WriteString(tag[0])
		}
	}
	write := func(s string) {
		for _, r := range s {
			if count >= 1750 {
				flush()
			}
			b.WriteString(html.EscapeString(string(r)))
			count++
		}
	}
	ast.Walk(root, func(n ast.Node, in bool) (ast.WalkStatus, error) {
		var tag [2]string
		switch v := n.(type) {
		case *ast.Heading:
			tag = [2]string{"<b>", "</b>"}
		case *ast.Emphasis:
			tag = [2]string{"<i>", "</i>"}
			if v.Level == 2 {
				tag = [2]string{"<b>", "</b>"}
			}
		case *ast.CodeSpan:
			tag = [2]string{"<code>", "</code>"}
		case *ast.Link:
			u, e := url.Parse(string(v.Destination))
			if e == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && len(v.Destination) < 1000 {
				tag = [2]string{"<a href=\"" + html.EscapeString(u.String()) + "\">", "</a>"}
			}
		case *ast.ListItem:
			if in {
				write("• ")
			}
		case *ast.Text:
			if in {
				write(string(v.Segment.Value(src)))
				if v.SoftLineBreak() || v.HardLineBreak() {
					write("\n")
				}
			}
		case *ast.AutoLink:
			if in {
				write(string(v.Label(src)))
			}
		case *ast.FencedCodeBlock, *ast.CodeBlock:
			tag = [2]string{"<pre>", "</pre>"}
		}
		if tag[0] != "" {
			if in {
				stack = append(stack, tag)
				b.WriteString(tag[0])
				if tag[0] == "<pre>" {
					write(string(n.Lines().Value(src)))
				}
			} else {
				stack = stack[:len(stack)-1]
				b.WriteString(tag[1])
			}
		}
		if !in && n.Type() == ast.TypeBlock && count > 0 {
			write("\n")
		}
		return ast.WalkContinue, nil
	})
	flush()
	return out
}
func (a *app) deliver(c chat, mid int64, answer string) error {
	pieces := chunks(answer)
	stats := a.usage(c)
	fallback := func() error {
		if e := a.document(a.ctx, c.thread, "answer.md", []byte(answer)); e != nil {
			return a.say(c, "Ответ сохранён. Получите его кнопкой «Ответ .md».", c.menu())
		}
		return a.say(c, stats, usageMenu(c))
	}
	if len(pieces) == 0 {
		return fallback()
	}
	for i, text := range pieces {
		p := obj{"chat_id": a.owner, "parse_mode": "HTML", "text": text, "link_preview_options": obj{"is_disabled": true}}
		method := "sendMessage"
		if i == 0 {
			method = "editMessageText"
			p["message_id"] = mid
			p["reply_markup"] = obj{"inline_keyboard": keys{}}
		} else if c.thread > 0 {
			p["message_thread_id"] = c.thread
		}
		if i == len(pieces)-1 {
			p["text"] = text + "\n\n<i>" + html.EscapeString(stats) + "</i>"
			p["reply_markup"] = obj{"inline_keyboard": usageMenu(c)}
		}
		if e := a.call(a.ctx, method, p, nil); e != nil {
			return fallback()
		}
	}
	return nil
}
