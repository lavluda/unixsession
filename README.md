# unixsession

A [go.laravel.com](https://go.laravel.com) session store for a `sessions` table
whose `last_activity` column is an integer of Unix seconds.

Laravel for PHP creates the table that way. The database session store of
go.laravel.com expects a timestamp column, so it cannot use an existing PHP
table. This store can, without a migration.

```go
unixsession.Register(app) // replaces the "database" session driver
```

Set `SESSION_DRIVER=database`. The store reads `SESSION_LIFETIME` (minutes,
default 120), `SESSION_CONNECTION` and `SESSION_TABLE` (default `sessions`).

## Limits

- The table is shared, the payload is not: PHP and Go cannot read each other's
  session data.
- MySQL and MariaDB only.

## Tests

The tests drop and create the table `unixsession_test_sessions`. Point them at a
throwaway database, otherwise they are skipped:

```sh
UNIXSESSION_TEST_MYSQL_URL=mysql://root@127.0.0.1:3306/scratch go test ./...
```

Requires Go 1.27 or later.
