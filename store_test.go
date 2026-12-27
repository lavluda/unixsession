package unixsession_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/lavluda/unixsession"
	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/laraveltest"
	"go.laravel.com/session"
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
