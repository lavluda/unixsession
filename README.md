# unixsession

[![CI](https://github.com/lavluda/unixsession/actions/workflows/test.yml/badge.svg?branch=main)](https://github.com/lavluda/unixsession/actions/workflows/test.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/lavluda/unixsession.svg)](https://pkg.go.dev/github.com/lavluda/unixsession)
[![Version](https://img.shields.io/github/v/tag/lavluda/unixsession?label=version&sort=semver)](https://github.com/lavluda/unixsession/tags)
[![Go version](https://img.shields.io/github/go-mod/go-version/lavluda/unixsession)](https://github.com/lavluda/unixsession/blob/main/go.mod)
[![License](https://img.shields.io/github/license/lavluda/unixsession)](https://github.com/lavluda/unixsession/blob/main/LICENSE)
[![Open issues](https://img.shields.io/github/issues/lavluda/unixsession)](https://github.com/lavluda/unixsession/issues)

**A go.laravel.com session store for a `sessions` table with an integer `last_activity`.**

[Install](#install) · [Quick start](#quick-start) · [Sharing with PHP](#sharing-the-table-with-a-php-application) · [Limits](#limits) · [Tests](#tests) · [License](#license)

A [go.laravel.com](https://go.laravel.com) session store for a `sessions` table
whose `last_activity` column is an integer of Unix seconds.

Laravel for PHP creates the table that way. The database session store of
go.laravel.com expects a timestamp column, so it cannot use an existing PHP
table. This store can, without a migration.

## Install

```sh
go get github.com/lavluda/unixsession
```

Requires Go 1.27 and go.laravel.com v0.3.0, or later.

## Quick start

Call `Register` in the `Register` option of the application. go.laravel.com does not let a
package replace a built-in driver, so it fails in the `Register` method of a package.

```go
laravel.Options{
	Register: func(app *laravel.Registrar) error {
		unixsession.Register(app) // replaces the "database" session driver
		return nil
	},
}
```

Set `SESSION_DRIVER=database`. The store reads `SESSION_LIFETIME` (minutes,
default 120), `SESSION_CONNECTION` and `SESSION_TABLE` (default `sessions`).

## Sharing the table with a PHP application

**Give the Go application its own session cookie name:**

```sh
SESSION_COOKIE=go_session # in the .env of the Go application only
```

Without it, a PHP and a Go application on one domain with the same table, `APP_KEY` and cookie
name use the same session id, but cannot read each other's data. Each then signs the visitor out
of the other, and PHP overwrites the Go session.

The store does not overwrite or delete the row of a PHP session when it gets such a cookie: it
logs a warning and treats the visitor as new. This saves the data of PHP, but it does not replace
the setting above. The visitor gets a new cookie in place of the PHP one. PHP sessions
written by igbinary or another custom serializer are not recognised, so they are overwritten.

Also set `SESSION_LIFETIME` to at least that of the PHP application: the sweep of old sessions
deletes PHP rows too.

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

## Contributing

Bug reports and pull requests are welcome. For a large change, please
[open an issue](https://github.com/lavluda/unixsession/issues) first. Run `go test ./...` before you send a pull request.

## License

[MIT](https://github.com/lavluda/unixsession/blob/main/LICENSE)
