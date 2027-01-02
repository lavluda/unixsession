package unixsession_test

import (
	"context"
	"encoding/base64"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/lavluda/unixsession"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/session"
	"go.laravel.com/web"
)

const table = "unixsession_test_sessions"

// The tests need a throwaway MySQL database: they drop and create one table.
func newStore(t *testing.T) (context.Context, *db.DB, *unixsession.Store) {
	t.Helper()
	url := os.Getenv("UNIXSESSION_TEST_MYSQL_URL")
	if url == "" {
		t.Skip("UNIXSESSION_TEST_MYSQL_URL is not set")
	}
	conn, err := db.Open(db.Config{URL: url}, mysql.Driver)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		"drop table if exists " + table,
		"create table " + table + " (id varchar(255) primary key, user_id bigint unsigned null, ip_address varchar(45) null, user_agent text null, payload longtext not null, last_activity int not null)",
	} {
		if _, err := conn.Exec(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.Background(), "drop table if exists "+table)
		_ = conn.Close()
	})
	return conn.Context(t.Context()), conn, &unixsession.Store{Table: table, Lifetime: time.Hour}
}

func read(t *testing.T, ctx context.Context, store *unixsession.Store, id string) string {
	t.Helper()
	payload, err := store.Read(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return string(payload)
}

func write(t *testing.T, ctx context.Context, store *unixsession.Store, id, payload string, w session.Write) {
	t.Helper()
	if err := store.Write(ctx, id, []byte(payload), w); err != nil {
		t.Fatal(err)
	}
}

func TestWriteReadDestroy(t *testing.T) {
	ctx, _, store := newStore(t)

	if got := read(t, ctx, store, "missing"); got != "" {
		t.Fatalf("missing session: %q", got)
	}
	write(t, ctx, store, "one", "first", session.Write{UserID: "7", IP: "192.0.2.1", UserAgent: "test"})
	write(t, ctx, store, "one", "second", session.Write{Existing: true, UserID: "7"})
	if got := read(t, ctx, store, "one"); got != "second" {
		t.Fatalf("read: %q", got)
	}
	write(t, ctx, store, "one", "third", session.Write{})
	if got := read(t, ctx, store, "one"); got != "third" {
		t.Fatalf("upsert: %q", got)
	}
	if err := store.Destroy(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	// An update must not bring a destroyed session back.
	write(t, ctx, store, "one", "late", session.Write{Existing: true})
	if got := read(t, ctx, store, "one"); got != "" {
		t.Fatalf("restored: %q", got)
	}
}

func TestDestroyOthers(t *testing.T) {
	ctx, _, store := newStore(t)
	write(t, ctx, store, "current", "a", session.Write{UserID: "7"})
	write(t, ctx, store, "other", "b", session.Write{UserID: "7"})
	write(t, ctx, store, "someone", "c", session.Write{UserID: "8"})

	if err := store.DestroyOthers(ctx, "7", "current"); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"current": "a", "other": "", "someone": "c"} {
		if got := read(t, ctx, store, id); got != want {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}
}

// MySQL compares a text column with a number as numbers, so "12-abc" would match 12.
func TestDestroyOthersWithTextIDs(t *testing.T) {
	ctx, conn, store := newStore(t)
	if _, err := conn.Exec(ctx, "alter table "+table+" modify user_id varchar(36) null"); err != nil {
		t.Fatal(err)
	}
	for _, userID := range []string{"12", "12-abc", "012"} {
		write(t, ctx, store, "session of "+userID, "a", session.Write{UserID: userID})
	}
	if err := store.DestroyOthers(ctx, "12", ""); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"session of 12": "", "session of 12-abc": "a", "session of 012": "a"} {
		if got := read(t, ctx, store, id); got != want {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}
}

func TestUserAgentThatIsNotUTF8(t *testing.T) {
	ctx, conn, store := newStore(t)
	write(t, ctx, store, "one", "a", session.Write{UserAgent: "caf\xe9"})
	write(t, ctx, store, "one", "b", session.Write{UserAgent: "caf\xe9", Existing: true})
	var agent string
	if err := conn.QueryRowContext(ctx, "select user_agent from "+table).Scan(&agent); err != nil || agent != "caf\uFFFD" {
		t.Errorf("%q, %v", agent, err)
	}
}

func TestExpiryFollowsTheClockOfTheApplication(t *testing.T) {
	_, _, store := newStore(t)
	app := laraveltest.New(t, laravel.Options{Drivers: []db.Driver{mysql.Driver}},
		laraveltest.Env(map[string]string{"DATABASE_URL": os.Getenv("UNIXSESSION_TEST_MYSQL_URL")}))
	ctx := app.Context()
	write(t, ctx, store, "one", "a", session.Write{})
	app.Travel(2 * time.Hour)
	if got := read(t, ctx, store, "one"); got != "" {
		t.Errorf("after the lifetime: %q", got)
	}
	write(t, ctx, store, "one", "b", session.Write{})
	if err := store.CollectGarbage(ctx); err != nil {
		t.Fatal(err)
	}
	if got := read(t, ctx, store, "one"); got != "b" {
		t.Errorf("written at the new time: %q", got)
	}
}

const phpID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// phpPayloads are what Laravel (PHP) stores: base64 of the serialized, JSON or encrypted data.
var phpPayloads = map[string]string{
	"serialized": base64.StdEncoding.EncodeToString([]byte(`a:2:{s:6:"_token";s:3:"abc";s:4:"cart";s:2:"A1";}`)),
	"json":       base64.StdEncoding.EncodeToString([]byte(`{"_token":"abc","cart":"A1"}`)),
	"encrypted": base64.StdEncoding.EncodeToString([]byte(base64.StdEncoding.EncodeToString(
		[]byte(`{"iv":"AAAAAAAAAAAAAAAAAAAAAA==","value":"AAAA","mac":"00","tag":""}`)))),
}

func putPHP(t *testing.T, conn *db.DB, payload string) {
	t.Helper()
	if _, err := conn.Exec(t.Context(), "replace into "+table+" (id, user_id, ip_address, user_agent, payload, last_activity) values (?, 42, 'ip', 'agent', ?, ?)",
		phpID, payload, time.Now().Unix()-60); err != nil {
		t.Fatal(err)
	}
}

func checkPHP(t *testing.T, conn *db.DB, payload string) {
	t.Helper()
	var got string
	err := conn.QueryRowContext(t.Context(), "select concat_ws('|', user_id, ip_address, user_agent, payload, last_activity < unix_timestamp() - 30) from "+table+" where id = ?", phpID).Scan(&got)
	if want := "42|ip|agent|" + payload + "|1"; err != nil || got != want {
		t.Errorf("the PHP row is %q, %v; want %q", got, err, want)
	}
}

func TestPHPSessionStays(t *testing.T) {
	ctx, conn, store := newStore(t)
	for name, payload := range phpPayloads {
		t.Run(name, func(t *testing.T) {
			putPHP(t, conn, payload)
			if got := read(t, ctx, store, phpID); got != "" {
				t.Errorf("read: %q", got)
			}
			write(t, ctx, store, phpID, `{"token":"x"}`, session.Write{UserID: "7"})
			checkPHP(t, conn, payload)
			write(t, ctx, store, phpID, `{"token":"x"}`, session.Write{Existing: true, UserID: "7"})
			checkPHP(t, conn, payload)
			if err := store.Destroy(ctx, phpID); err != nil {
				t.Fatal(err)
			}
			checkPHP(t, conn, payload)
		})
	}
}

// A page of a Go application gets the session cookie of the PHP application.
func TestPHPSessionStaysAfterARequest(t *testing.T) {
	_, conn, _ := newStore(t)
	for _, encrypt := range []string{"false", "true"} {
		t.Run("SESSION_ENCRYPT="+encrypt, func(t *testing.T) {
			app := laraveltest.New(t, laravel.Options{
				Drivers:  []db.Driver{mysql.Driver},
				Register: func(r *laravel.Registrar) error { unixsession.Register(r); return nil },
				Routes: laravel.Routes{Web: func(route *routing.Router, _ *config.Config) {
					route.Get("/count", func(r *web.Request) *web.Response {
						n, _ := r.Session().Value[int]("n")
						r.Session().Put("n", n+1)
						return web.Text("count " + strconv.Itoa(n))
					})
					route.Get("/login", func(r *web.Request) *web.Response {
						r.Session().Regenerate()
						return web.Text("in")
					})
				}},
			}, laraveltest.Env(map[string]string{
				"DATABASE_URL": os.Getenv("UNIXSESSION_TEST_MYSQL_URL"), "APP_KEY": "base64:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=",
				"SESSION_DRIVER": "database", "SESSION_TABLE": table, "SESSION_COOKIE": "shared", "SESSION_ENCRYPT": encrypt,
			}))
			// The session of a Go visitor is kept.
			for _, want := range []string{"count 0", "count 1", "count 2"} {
				app.Get("/count").AssertOK().AssertSee(want)
			}
			for _, path := range []string{"/count", "/login"} {
				putPHP(t, conn, phpPayloads["serialized"])
				app.WithCookie("shared", phpID).Get(path).AssertOK()
				checkPHP(t, conn, phpPayloads["serialized"])
			}

			// What a visitor with a PHP cookie stores before the sign-in is there afterwards.
			app.WithCookie("shared", phpID).Get("/count").AssertSee("count 0")
			app.Get("/count").AssertSee("count 1")
			app.Get("/login").AssertOK()
			app.Get("/count").AssertSee("count 2")
			checkPHP(t, conn, phpPayloads["serialized"])
		})
	}
}

func TestExpiry(t *testing.T) {
	ctx, conn, store := newStore(t)
	write(t, ctx, store, "fresh", "a", session.Write{})
	write(t, ctx, store, "stale", "b", session.Write{})
	if _, err := conn.Exec(ctx, "update "+table+" set last_activity = ? where id = 'stale'", time.Now().Add(-2*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}

	if got := read(t, ctx, store, "stale"); got != "" {
		t.Fatalf("expired session: %q", got)
	}
	if err := store.CollectGarbage(ctx); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := conn.QueryRowContext(ctx, "select count(*) from "+table).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("rows left: %d", count)
	}
}
