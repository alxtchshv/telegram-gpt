// Package access stores the PIN verifier and independent idle timers outside chat history.
package access

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/crypto/argon2"
)

const Idle = 24 * time.Hour
const Cooldown = 30 * time.Minute
const MaxAttempts = 5

type Verifier struct{ Salt, Hash []byte }
type State struct {
	Salt         []byte
	Started      time.Time
	Last         time.Time
	Failures     int
	BlockedUntil time.Time
}

func atomicWrite(dir, name string, v any) error {
	f, e := os.CreateTemp(dir, ".access-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(v)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}
func read(dir, name string, v any) error {
	path := filepath.Join(dir, name)
	st, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > 4096 {
		return errors.New("небезопасный файл доступа")
	}
	data, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	return json.Unmarshal(data, v)
}
func Valid(pin []byte) bool {
	if len(pin) < 6 || len(pin) > 12 {
		return false
	}
	for _, b := range pin {
		if b < '0' || b > '9' {
			return false
		}
	}
	return true
}
func derive(pin, salt []byte) []byte { return argon2.IDKey(pin, salt, 3, 64*1024, 2, 32) }
func Set(dir string, pin []byte) error {
	if !Valid(pin) {
		return errors.New("нужно от 6 до 12 цифр")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return errors.New("проверьте права каталога 0700")
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	return atomicWrite(dir, "pin.json", Verifier{Salt: salt, Hash: derive(pin, salt)})
}
func Load(root, dir string) (Verifier, State, error) {
	var v Verifier
	var s State
	if e := read(root, "pin.json", &v); e != nil {
		return v, s, e
	}
	if len(v.Salt) != 16 || len(v.Hash) != 32 {
		return v, s, errors.New("неверный формат PIN")
	}
	if e := read(dir, "access.json", &s); e != nil && !os.IsNotExist(e) {
		return v, State{}, e
	}
	if subtle.ConstantTimeCompare(v.Salt, s.Salt) != 1 {
		s = State{Salt: v.Salt}
	}
	return v, s, nil
}
func (s State) Save(dir string) error { return atomicWrite(dir, "access.json", s) }
func (s State) Open(now time.Time) bool {
	return !s.Last.IsZero() && !now.Before(s.Last) && now.Sub(s.Last) < Idle && !now.Before(s.BlockedUntil)
}
func (s *State) Touch(now time.Time) bool {
	if !s.Open(now) {
		return false
	}
	if s.Started.IsZero() {
		s.Started = s.Last
	}
	s.Last = now
	return true
}
func (s *State) Lock() { s.Last = time.Time{} }
func (s *State) Try(v Verifier, pin []byte, now time.Time) bool {
	if now.Before(s.BlockedUntil) {
		return false
	}
	if Valid(pin) && subtle.ConstantTimeCompare(derive(pin, v.Salt), v.Hash) == 1 {
		*s = State{Salt: v.Salt, Last: now, Started: now}
		return true
	}
	s.Lock()
	s.Failures++
	if s.Failures >= MaxAttempts {
		s.BlockedUntil = now.Add(Cooldown)
		s.Failures = 0
	}
	return false
}
