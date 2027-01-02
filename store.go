// Package unixsession is a go.laravel.com session store for a sessions table
// whose last_activity column is an integer of Unix seconds. That is the table
// which Laravel (PHP) creates, while the database store of go.laravel.com
// expects a timestamp column.
//
// The store shares the table, not the payload format: a session that PHP wrote
// is not readable as a Go session, and the reverse.
//
// Warning: when a PHP application uses the same table on the same domain, give the
// Go application its own cookie name, for example SESSION_COOKIE=go_session. With the
// same cookie name and the same APP_KEY both use one session id, and each signs the
// visitor out of the other. The store does not overwrite the row of a PHP session, but
// PHP does overwrite the row of a Go session. Also set SESSION_LIFETIME to at least
// that of the PHP application, because the sweep deletes PHP rows too.
//
// The queries use MySQL syntax, so it works with MySQL and MariaDB only.
package unixsession

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/session"
)

// isPHP is the SQL condition for a row that PHP wrote. PHP stores base64, which starts
// with YTo for serialized data ("a:"), eyJ for JSON ("{") and ZXlK for encrypted data.
// A Go payload starts with "{", or with eyJpdiI6 when it is encrypted.
const isPHP = "(payload LIKE 'YTo%' OR payload LIKE 'ZXlK%' OR (payload LIKE 'eyJ%' AND payload NOT LIKE 'eyJpdiI6%'))"

// Store implements session.Store, session.GarbageCollector, and
// session.UserSessions.
type Store struct {
	// Connection names the database connection; empty means the default one.
	Connection string
	// Table is the sessions table; empty means "sessions".
	Table string
	// Lifetime is how long an idle session stays valid.
	Lifetime time.Duration
}

// Register installs the store as the "database" session driver. It reads
// SESSION_LIFETIME (minutes), SESSION_CONNECTION and SESSION_TABLE.
func Register(app *laravel.Registrar) {
	lifetime := time.Duration(app.Env().Int("SESSION_LIFETIME", 120)) * time.Minute
	conn := app.Env().String("SESSION_CONNECTION", "")
	table := app.Env().String("SESSION_TABLE", "sessions")
	app.SessionStore("database", &Store{
		Connection: conn,
		Table:      table,
		Lifetime:   lifetime,
	})
}

func (s *Store) connCtx(ctx context.Context) context.Context {
	if s.Connection != "" {
		return db.Connection(ctx, s.Connection)
	}
	return ctx
}

func (s *Store) tableName() string {
	if s.Table != "" {
		return s.Table
	}
	return "sessions"
}

func (s *Store) idleSinceUnix(ctx context.Context) int64 {
	return now(ctx).Unix() - int64(s.Lifetime.Seconds())
}

// now reads the clock of the application, which a test can move. date.Now panics
// when ctx carries only a database connection.
func now(ctx context.Context) (t time.Time) {
	defer func() {
		if recover() != nil {
			t = time.Now()
		}
	}()
	return date.Now(ctx)
}

// Read returns the payload for id, or nil, nil if it is absent, expired or a session
// of PHP.
func (s *Store) Read(ctx context.Context, id string) ([]byte, error) {
	type row struct {
		Payload string `db:"payload"`
		PHP     bool   `db:"php"`
	}
	c := db.Writer(s.connCtx(ctx))
	res, err := db.SelectOne[row](
		c,
		"SELECT payload, "+isPHP+" AS php FROM `"+s.tableName()+"` WHERE id = ? AND last_activity >= ? LIMIT 1",
		id, s.idleSinceUnix(ctx),
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	if res.PHP {
		slog.WarnContext(ctx, "unixsession: the session cookie names a session of a PHP application; set another SESSION_COOKIE for the Go application")
		return nil, nil
	}
	return []byte(res.Payload), nil
}

// Write saves payload and request metadata for id. When w.Existing is true it
// only updates, so a request that overlaps a sign-out cannot restore the session.
// It leaves the row of a PHP session as it is.
func (s *Store) Write(ctx context.Context, id string, payload []byte, w session.Write) error {
	c := s.connCtx(ctx)
	var userID any
	if w.UserID != "" {
		userID = w.UserID
	}
	var ip any
	if w.IP != "" {
		ip = w.IP
	}
	var ua any
	if w.UserAgent != "" {
		// MySQL refuses text that is not UTF-8, and a client can send any bytes.
		ua = strings.ToValidUTF8(w.UserAgent, "\uFFFD")
	}
	lastActivity := now(ctx).Unix()

	if w.Existing {
		_, err := db.Exec(
			c,
			"UPDATE `"+s.tableName()+"` SET user_id = ?, ip_address = ?, user_agent = ?, payload = ?, last_activity = ? WHERE id = ? AND NOT "+isPHP,
			userID, ip, ua, string(payload), lastActivity, id,
		)
		return err
	}

	// MySQL assigns from left to right, so payload comes last: isPHP reads it.
	var updates []string
	for _, column := range []string{"user_id", "ip_address", "user_agent", "last_activity", "payload"} {
		updates = append(updates, column+" = IF("+isPHP+", "+column+", VALUES("+column+"))")
	}
	_, err := db.Exec(
		c,
		"INSERT INTO `"+s.tableName()+"` (id, user_id, ip_address, user_agent, payload, last_activity) VALUES (?, ?, ?, ?, ?, ?) "+
			"ON DUPLICATE KEY UPDATE "+strings.Join(updates, ", "),
		id, userID, ip, ua, string(payload), lastActivity,
	)
	return err
}

// Destroy deletes the session id, unless it is a session of PHP.
func (s *Store) Destroy(ctx context.Context, id string) error {
	_, err := db.Exec(s.connCtx(ctx), "DELETE FROM `"+s.tableName()+"` WHERE id = ? AND NOT "+isPHP, id)
	return err
}

// DestroyOthers deletes every session of userID except the session except.
func (s *Store) DestroyOthers(ctx context.Context, userID, except string) error {
	// The id stays text: MySQL would compare a number with each value of a text column as a number.
	_, err := db.Exec(s.connCtx(ctx), "DELETE FROM `"+s.tableName()+"` WHERE user_id = ? AND id <> ?", userID, except)
	return err
}

// CollectGarbage deletes expired sessions.
func (s *Store) CollectGarbage(ctx context.Context) error {
	_, err := db.Exec(s.connCtx(ctx), "DELETE FROM `"+s.tableName()+"` WHERE last_activity < ?", s.idleSinceUnix(ctx))
	return err
}
