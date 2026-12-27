"""Restore a stopped telegram-gpt database. Save the previous version first."""
import fcntl
import os
from pathlib import Path
import sqlite3
import sys
import tempfile

os.umask(0o077)
if len(sys.argv) != 2:
    raise SystemExit("Использование: python3 scripts/restore.py путь-к-копии.db")
root = Path(os.environ.get("BOT_DATA", Path.home()/".config"/"telegram-gpt")).resolve()
source = Path(sys.argv[1]).resolve(strict=True)
target = root/"history.db"
if source == target or not source.is_file():
    raise SystemExit("Укажите другой файл резервной копии")
config = root/"telegram.conf"
if root.name == "second" and not config.exists():
    config = root.parent/"telegram.conf"
lock = config.open("rb")
try:
    fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
except BlockingIOError:
    raise SystemExit("Сначала остановите бота")
with tempfile.TemporaryDirectory(dir=root) as work:
    restored = Path(work)/"history.db"
    src = sqlite3.connect(source.as_uri()+"?mode=ro", uri=True)
    dst = sqlite3.connect(restored)
    src.backup(dst)
    src.close()
    if dst.execute("PRAGMA integrity_check").fetchall() != [("ok",)] or dst.execute("PRAGMA foreign_key_check").fetchone():
        raise SystemExit("Повреждённая копия")
    if dst.execute("PRAGMA user_version").fetchone()[0] not in (1,2,3):
        raise SystemExit("Неизвестная версия базы")
    owner = dst.execute("SELECT owner,bot FROM state WHERE id=1").fetchone()
    if not owner or not all(owner):
        raise SystemExit("Нет привязки владельца")
    if target.exists():
        current = sqlite3.connect(target)
        if current.execute("SELECT owner,bot FROM state WHERE id=1").fetchone()!=owner:
            raise SystemExit("Другой владелец или бот")
        # Never replay messages that Telegram has already delivered to this installation.
        offset = current.execute("SELECT offset FROM state").fetchone()[0]
        dst.execute("UPDATE state SET offset=max(offset,?)",(offset,))
        dst.commit()
        folder = root/"backups"
        folder.mkdir(exist_ok=True)
        with tempfile.NamedTemporaryFile(dir=folder,prefix="before-restore-",suffix=".db",delete=False) as previous:
            snapshot = sqlite3.connect(previous.name)
            current.backup(snapshot)
            snapshot.close()
        current.close()
    dst.close()
    if any(Path(str(target)+suffix).exists() for suffix in ("-wal","-shm","-journal")):
        raise SystemExit("Остались служебные файлы SQLite. Убедитесь, что все подключения закрыты")
    os.replace(restored,target)
print("База восстановлена, целостность проверена")
