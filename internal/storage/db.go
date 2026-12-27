package storage

import (
	"database/sql"
	_ "embed"
	"errors"
	_ "modernc.org/sqlite"
	"os"
	"path/filepath"
)

//go:embed 001.sql
var schema string

//go:embed 002.sql
var second string

func Open(dir string, owner, bot int64) (*sql.DB, error) {
	db, e := sql.Open("sqlite", filepath.Join(dir, "history.db")+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	if e = initDB(db, owner, bot); e != nil {
		db.Close()
		return nil, e
	}
	return db, nil
}
func initDB(db *sql.DB, owner, bot int64) error {
	tx, e := db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var version int
	if e = tx.QueryRow("PRAGMA user_version").Scan(&version); e != nil {
		return e
	}
	if version > 3 {
		return errors.New("версия базы новее приложения")
	}
	if version == 0 {
		if _, e = tx.Exec(schema); e != nil {
			return e
		}
	}
	if version < 2 {
		if _, e = tx.Exec(second); e != nil {
			return e
		}
	}
	if version < 3 {
		if _, e = tx.Exec(`CREATE TABLE usage_log(chat INTEGER NOT NULL, session INTEGER NOT NULL, tokens INTEGER);
 CREATE INDEX usage_chat ON usage_log(chat);
 CREATE INDEX usage_session ON usage_log(session);
 PRAGMA user_version=3;`); e != nil {
			return e
		}
	}
	if _, e = tx.Exec("UPDATE state SET owner=?,bot=? WHERE owner IS NULL", owner, bot); e != nil {
		return e
	}
	var ok bool
	if e = tx.QueryRow("SELECT owner=? AND bot=? FROM state", owner, bot).Scan(&ok); e != nil || !ok {
		return errors.New("эта база связана с другим пользователем или ботом")
	}
	if _, e = tx.Exec("UPDATE chats SET generation=0"); e != nil {
		return e
	}
	return tx.Commit()
}
func Backup(db *sql.DB, path string) error {
	if _, e := os.Lstat(path); !os.IsNotExist(e) {
		return errors.New("нужен новый путь резервной копии")
	}
	_, e := db.Exec("VACUUM INTO ?", path)
	return e
}
