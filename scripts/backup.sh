#!/bin/sh
set -eu
umask 077
dir="${BOT_DATA:-$HOME/.config/telegram-gpt}"
test -f "$dir/history.db"
mkdir -p "$dir/backups"
target="$dir/backups/history-$(date -u +%Y%m%dT%H%M%SZ).db"
test ! -e "$target"
sqlite3 -readonly "$dir/history.db" ".timeout 5000" ".backup '$target'"
test "$(sqlite3 "$target" 'PRAGMA integrity_check')" = ok
printf '%s\n' "$target"
