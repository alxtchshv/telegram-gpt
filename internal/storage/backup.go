package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"
)

// Snapshot keeps seven daily slots separate from manual backups.
func Snapshot(db *sql.DB, dir string, now time.Time) error {
	dir = filepath.Join(dir, "backups")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, fmt.Sprintf("daily-%d.db", now.UTC().Weekday()))
	if info, err := os.Stat(path); err == nil && info.ModTime().UTC().Format(time.DateOnly) == now.UTC().Format(time.DateOnly) {
		return nil
	}
	tmp, err := os.MkdirTemp(dir, ".snapshot-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	copyPath := filepath.Join(tmp, "history.db")
	if err = Backup(db, copyPath); err != nil {
		return err
	}
	if err = os.Chmod(copyPath, 0600); err != nil {
		return err
	}
	check, err := sql.Open("sqlite", copyPath)
	if err != nil {
		return err
	}
	var result string
	err = check.QueryRow("PRAGMA quick_check").Scan(&result)
	if closeErr := check.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if result != "ok" {
		return errors.New("повреждённая копия")
	}
	return os.Rename(copyPath, path)
}

func Backups(ctx context.Context, db *sql.DB, dir string) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if e := Snapshot(db, dir, time.Now()); e != nil {
			log.Printf("Ошибка резервного копирования (%T)", e)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
