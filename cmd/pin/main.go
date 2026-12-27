package main

import (
	"crypto/subtle"
	"fmt"
	"golang.org/x/term"
	"os"
	"path/filepath"
	"telegram-gpt/internal/access"
)

func main() {
	home, e := os.UserHomeDir()
	if e != nil {
		fmt.Println("Нет домашнего каталога")
		os.Exit(1)
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		fmt.Println("Запустите из Терминала")
		os.Exit(1)
	}
	fmt.Println("Личный PIN бота. Используйте отдельный случайный код из 6–12 цифр. Ввод скрыт.")
	for {
		fmt.Print("Новый PIN: ")
		a, e := term.ReadPassword(fd)
		fmt.Println()
		if e != nil {
			os.Exit(1)
		}
		if !access.Valid(a) {
			clear(a)
			fmt.Println("Введите 6–12 цифр.")
			continue
		}
		fmt.Print("Повторите PIN: ")
		b, e := term.ReadPassword(fd)
		fmt.Println()
		if e != nil {
			clear(a)
			os.Exit(1)
		}
		same := subtle.ConstantTimeCompare(a, b)
		clear(b)
		if same != 1 {
			clear(a)
			fmt.Println("Коды различаются. Попробуйте ещё раз.")
			continue
		}
		e = access.Set(filepath.Join(home, ".config", "telegram-gpt"), a)
		clear(a)
		if e != nil {
			fmt.Println("Не удалось сохранить PIN:", e)
			os.Exit(1)
		}
		fmt.Println("Готово. Для разблокировки после обновления бота отправьте /start и используйте только кнопки. Не пишите PIN в чат.")
		return
	}
}
