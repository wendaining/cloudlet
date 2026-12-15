package controlplane

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/alexedwards/scs/postgresstore"
	"github.com/alexedwards/scs/v2"
)

// SCS creates or replaces a session on Commit. Refresh an existing session
// when it is read instead, so the response to a slow request cannot recreate
// a session after logout or overwrite the next login's cookie.
type activeSessions struct {
	*postgresstore.PostgresStore
	db    *sql.DB
	codec scs.Codec
}

func idleExpiry(now, deadline time.Time) time.Time {
	if idle := now.Add(time.Hour); idle.Before(deadline) {
		return idle
	}
	return deadline
}

func (s activeSessions) Commit(token string, data []byte, deadline time.Time) error {
	return s.PostgresStore.Commit(token, data, idleExpiry(time.Now(), deadline))
}

func (s activeSessions) Find(token string) ([]byte, bool, error) {
	data, found, err := s.PostgresStore.Find(token)
	if err != nil || !found {
		return nil, false, err
	}
	deadline, _, err := s.codec.Decode(data)
	if err != nil {
		return nil, false, fmt.Errorf("read session deadline: %w", err)
	}
	result, err := s.db.Exec(`UPDATE sessions SET expiry=GREATEST(expiry,$1)
  WHERE token=$2 AND expiry>clock_timestamp()`, idleExpiry(time.Now(), deadline), token)
	if err != nil {
		return nil, false, fmt.Errorf("refresh active session: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return nil, false, fmt.Errorf("check session refresh: %w", err)
	}
	if count == 0 {
		return nil, false, nil
	}
	return data, true, nil
}
