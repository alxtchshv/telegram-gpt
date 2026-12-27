#!/bin/zsh
set -eu
umask 077
dir="$HOME/.config/telegram-gpt"
mkdir -p "$dir"
[[ -d "$dir" && ! -L "$dir" ]] || exit 1
echo 'Откройте @BotFather в Telegram. Для нового бота используйте /newbot.'
echo 'Вставьте токен. Ввод скрыт. Нажмите Enter.'
read -rs token
echo
[[ "$token" =~ '^[0-9]+:[A-Za-z0-9_-]{20,}$' ]] || { echo 'Неверный формат токена'; exit 1; }
echo 'Введите свой числовой Telegram User ID. Если он неизвестен, нажмите Enter для привязки через одноразовый код.'
read -r owner
[[ -z "$owner" || "$owner" =~ '^[1-9][0-9]*$' ]] || exit 1
temp=$(mktemp "$dir/.telegram.XXXXXXXX")
trap 'rm -f "$temp"' EXIT
printf '%s\n%s\n' "$token" "$owner" > "$temp"
mv "$temp" "$dir/telegram.conf"
echo 'Сохранено локально. Вернитесь в Codex.'
