package storage

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBackupAndIsolation(t *testing.T) {
	dir := t.TempDir()
	db, e := Open(dir, 11, 22)
	if e != nil {
		t.Fatal(e)
	}
	var mode string
	if e = db.QueryRow("PRAGMA journal_mode").Scan(&mode); e != nil || mode != "wal" {
		t.Fatal(mode, e)
	}
	if _, e = db.Exec("INSERT INTO chats(name) VALUES('a'),('b'); INSERT INTO items(chat,text) VALUES(1,'one'),(2,'two');"); e != nil {
		t.Fatal(e)
	}
	restore := t.TempDir()
	if e = Backup(db, filepath.Join(restore, "history.db")); e != nil {
		t.Fatal(e)
	}
	db.Close()
	if wrong, e := Open(dir, 12, 22); e == nil {
		wrong.Close()
		t.Fatal("owner mismatch")
	}
	for _, d := range []string{dir, restore} {
		db, e = Open(d, 11, 22)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec("DELETE FROM chats WHERE id=1"); e != nil {
			t.Fatal(e)
		}
		var count int
		var text string
		if e = db.QueryRow("SELECT count(*),min(text) FROM items").Scan(&count, &text); e != nil || count != 1 || text != "two" {
			t.Fatal("cascade", e)
		}
		db.Close()
	}
}

func TestDailyBackup(t *testing.T) {
	dir := t.TempDir()
	db, e := Open(dir, 11, 22)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	now := time.Now().UTC()
	for range 2 {
		if e = Snapshot(db, dir, now); e != nil {
			t.Fatal(e)
		}
	}
	records, e := os.ReadDir(filepath.Join(dir, "backups"))
	if e != nil || len(records) != 1 {
		t.Fatal(e)
	}
	info, e := records[0].Info()
	if e != nil || info.Mode().Perm() != 0600 {
		t.Fatal("доступ к копии")
	}
}
