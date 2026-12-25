package diary

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	bolt "go.etcd.io/bbolt"
)

type session struct {
	Token   string `json:"token"`
	UserKey string `json:"user_key"`
}

var errStore = errors.New("session database unavailable")
var bucket = []byte("session")

func (c *Client) openStore(path string) error {
	if path == "" {
		return nil
	}
	if os.MkdirAll(filepath.Dir(path), 0700) != nil {
		return errStore
	}
	db, err := bolt.Open(path, 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return errStore
	}
	s := &c.login
	s.db = db
	s.account = sha256.Sum256([]byte(s.username))
	err = db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucket)
		if b == nil {
			return nil
		}
		if raw := b.Get(s.account[:]); raw != nil {
			var saved session
			if json.Unmarshal(raw, &saved) != nil || !validToken(saved.Token) || !validToken(saved.UserKey) {
				return errStore
			}
			s.current = &saved
		}
		return nil
	})
	if err != nil {
		db.Close()
		return errStore
	}
	return nil
}

func (c *Client) Close() error {
	if c.login.db != nil {
		return c.login.db.Close()
	}
	return nil
}

// replace runs under the login lock. Pointer identity protects newer sessions
// from late failures even when the upstream issues the same token twice.
func (s *loginState) replace(next *session) error {
	s.current = nil
	if s.db != nil {
		err := s.db.Update(func(tx *bolt.Tx) error {
			if tx.Bucket(bucket) != nil {
				if err := tx.DeleteBucket(bucket); err != nil {
					return err
				}
			}
			if next == nil {
				return nil
			}
			b, err := tx.CreateBucket(bucket)
			if err != nil {
				return err
			}
			raw, err := json.Marshal(next)
			if err != nil {
				return err
			}
			return b.Put(s.account[:], raw)
		})
		if err != nil {
			return errStore
		}
	}
	s.current = next
	return nil
}

func (c *Client) discard(failed *session) error {
	s := &c.login
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != failed {
		return nil
	}
	return s.replace(nil)
}
