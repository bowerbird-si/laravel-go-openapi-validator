# Changelog

All notable changes to this package. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow the package standards'
versioning rules: while the version is `0.x`, a minor release may break, a patch never does.

## [Unreleased]

## [0.3.0] - 2026-12-28

Requires `go.laravel.com` v0.7.0 (was v0.4.0).

### Changed

- **Breaking:** requires `go.laravel.com` v0.7.0 (was v0.4.0).
- Updated `github.com/bowerbird-si/laravel-go-json-schema`, `github.com/bowerbird-si/laravel-go-openapi-builder`, and `github.com/bowerbird-si/laravel-go-uri` to v0.3.0.

### Migration from 0.2

Before, your application's `go.mod` listed:

```go
require (
    github.com/bowerbird-si/laravel-go-openapi-validator v0.2.0
    go.laravel.com v0.4.0
)
```

Update both dependencies:

```sh
go get go.laravel.com@v0.7.0 github.com/bowerbird-si/laravel-go-openapi-validator@v0.3.0
go mod tidy
```

After, your `go.mod` should list:

```go
require (
    github.com/bowerbird-si/laravel-go-openapi-validator v0.3.0
    go.laravel.com v0.7.0
)
```

No package API changes are needed.

## [0.2.0] - 2026-12-17

Requires `go.laravel.com` v0.4.0 (was v0.3.0).

### Changed

- **Breaking:** requires `go.laravel.com` v0.4.0 (was v0.3.0).

### Migration from 0.1

Before, your application's `go.mod` listed:

```go
require (
    github.com/bowerbird-si/laravel-go-openapi-validator v0.1.1
    go.laravel.com v0.3.0
)
```

Update both dependencies:

```sh
go get go.laravel.com@v0.4.0 github.com/bowerbird-si/laravel-go-openapi-validator@v0.2.0
go mod tidy
```

After, your `go.mod` should list:

```go
require (
    github.com/bowerbird-si/laravel-go-openapi-validator v0.2.0
    go.laravel.com v0.4.0
)
```

No package API changes are needed.

## [0.1.1] - 2026-12-15

### Added

- Regression tests for fail-closed HTTP `digest`, `oauth2`/`openIdConnect` paired with anonymous `{}` OR branches, `nullable: true` with `enum`, impossible `format: date` calendar dates, and invalid `format: byte` base64 input.

### Changed

- Reworded security and routing difference notes in `parity.toml`, `docs/migrating-from-php.md`, and `README.md` to use neutral language describing Go behaviour.

## [0.1.0] - 2026-12-15

### Added

- Framework-free `openapivalidator` core package porting `league/openapi-psr7-validator` 0.24: YAML and JSON OpenAPI 3.0 and supported OpenAPI 3.1 loading, directory-confined local `$ref` resolution via `os.OpenRoot`, path and server matching, path/query/header/cookie parameter validation with OpenAPI styles and explode, `http` (`basic`/`bearer`) and `apiKey` security validation, JSON/form-urlencoded/multipart body validation, response and callback validators, `net/http` `ValidationMiddleware`, structured RFC 6901 pointer errors, and policy-bound document caching.
- `laravelopenapivalidator` subpackage for Laravel for Go v0.3.0: environment-backed `Config`, `New()` package registration, `Middleware()` for buffered request and response validation, `FromBuilderDocument` and `FromAppRoutes` integration with `laravel-go-openapi-builder`, and `AssertResponse`/`AssertBuilderResponse` test helpers.
- Shared PHP parity test suite (137 fixtures across 53 abilities), threat model (`design/threat-model.md`), package guide (`docs/`), and 11 native Go fuzz targets.
