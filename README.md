# laravel-go-openapi-validator

<!-- kit:badges -->
[![CI](https://img.shields.io/github/actions/workflow/status/bowerbird-si/laravel-go-openapi-validator/ci.yml?branch=main&style=flat&logo=githubactions&logoColor=white&label=CI)](https://github.com/bowerbird-si/laravel-go-openapi-validator/actions/workflows/ci.yml) [![status: alpha](https://img.shields.io/badge/status-alpha-orange?style=flat)](#status-and-licence) [![Go reference](https://img.shields.io/badge/pkg.go.dev-reference-blue?style=flat&logo=go)](https://pkg.go.dev/github.com/bowerbird-si/laravel-go-openapi-validator) [![docs](https://img.shields.io/badge/docs-guide-blue?style=flat&logo=readthedocs)](https://oss.bowerbird.si/go-openapi-validator/) [![PHP parity: full](https://img.shields.io/badge/parity-full%20%C2%B7%20137%20fixtures-brightgreen?style=flat&logo=php)](#php-parity) [![Go 1.27](https://img.shields.io/badge/Go-1.27-blue?style=flat&logo=go)](#compatibility) [![Licence: MIT](https://img.shields.io/badge/licence-MIT-blue?style=flat)](LICENSE) [![Discord](https://img.shields.io/badge/community-Discord-5865F2?style=flat&logo=discord)](https://bowerbird.si/community)
<!-- /kit:badges -->

Go port of [`league/openapi-psr7-validator`](https://github.com/thephpleague/openapi-psr7-validator): validate HTTP requests and responses against OpenAPI 3.0 and 3.1 documents.

The root package `openapivalidator` has no framework dependency and validates `net/http` requests, responses, callbacks, and standalone OpenAPI schemas against YAML or JSON specifications. The `laravelopenapivalidator` subpackage adds Laravel for Go v0.7.0 configuration, `web.Middleware`, `laravel-go-openapi-builder` integration, and response assertion helpers for tests.

## Quick start

```sh
go get github.com/bowerbird-si/laravel-go-openapi-validator
```

```go
package openapivalidator_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"

	openapivalidator "github.com/bowerbird-si/laravel-go-openapi-validator"
)

func ExampleServerRequestValidator_Validate() {
	const spec = `
openapi: "3.0.3"
info:
  title: Example API
  version: "1.0.0"
paths:
  /pets/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema:
            type: integer
            minimum: 1
      responses:
        "200":
          description: OK
`

	validator, err := openapivalidator.NewBuilder().
		FromYAML(spec).
		ServerRequestValidator()
	if err != nil {
		panic(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/pets/42", nil)
	matched, err := validator.Validate(req)
	if err != nil {
		panic(err)
	}

	fmt.Println(matched.String())
	// Output:
	// Request [get /pets/{id}]
}
```

The same code is in [`example_test.go`](example_test.go); CI compiles and runs it.

## PHP parity

<!-- kit:parity -->
Follows [league/openapi-psr7-validator](https://github.com/thephpleague/openapi-psr7-validator) 0.24 (commit `10675b6eb7eb`).

| Parity level | Abilities | Covered | Diverged | Planned | PHP fixtures | Last verified |
| --- | --- | --- | --- | --- | --- | --- |
| full | 53 | 50 | 3 | 0 | 137 | 2026-12-15 |

Every ability is listed in [`parity.toml`](https://github.com/bowerbird-si/laravel-go-openapi-validator/blob/main/parity.toml), with the tests that cover it or the reason it differs.
<!-- /kit:parity -->

## Differences from PHP

- **No Slim 3 adapter (`middleware.slim_adapter`):** PHP's `PSR15\SlimAdapter` adapts PSR-15 middleware to Slim 3 double-pass middleware. In Go, use `openapivalidator.ValidationMiddleware` for standard `net/http` handlers and `laravelopenapivalidator.Middleware()` for Laravel for Go `web.Middleware`.
- **No `cebe/php-openapi` schema factory (`ValidatorBuilder::setSchemaFactory`):** Use `ValidatorBuilder.FromDocument(*Document)` or `laravelopenapivalidator.FromBuilderDocument(*openapibuilder.Document)` instead of PHP's `SchemaFactory`.
- **Per-builder format registry:** `ValidatorBuilder.WithFormat` and `NewFormatRegistry()` scope custom format registrations per validator instead of mutating a global static registry (`FormatsContainer::registerFormat`).
- **Fail-closed security, routing, and OpenAPI 3.1 subset:** Unsupported security schemes (`oauth2`, `openIdConnect`, `mutualTLS`) fail closed with `ErrInvalidSchema`; `http` (`basic`/`bearer`) and `apiKey` validate unambiguous wire-format syntax; ambiguous overlapping operations fail closed; optional absent request bodies without `Content-Type` pass while required bodies fail closed; OpenAPI 3.1 support covers `type` arrays, `const`, `prefixItems`, `patternProperties`, boolean schemas, numeric `exclusiveMinimum`/`exclusiveMaximum`, conjunctive `$ref` siblings, and `null` enforcement against `enum`/`const`/combinators.
- **Bounded `$ref`, document, schema, and body limits:** Remote `$ref` URLs are rejected unconditionally, local file `$ref`s are confined to `AllowedRefDir` (or the loaded spec file's parent directory) via `os.OpenRoot`, cache keys bind loader policy, and `Limits` caps cumulative document bytes and YAML/JSON nodes, `$ref` depth and steps, schema depth and steps, body bytes, multipart part counts, and query/form parameters.
- **Redacted validation diagnostics:** Default middleware HTTP responses use fixed generic messages. Direct `ValidationError`, `SchemaError`, and loader errors omit raw header, cookie, query, path, unmatched URL path, unexpected `Content-Type`, schema input, and filesystem path values. Structured `SchemaError.BreadCrumb` pointers (and `VerboseMessage()`) retain JSON property paths, including dynamic keys matched by `additionalProperties` schemas or `patternProperties`, for pointer reporting in logs and tests.

## Installation and configuration

See the [guide](docs/index.md), starting with [Getting started](docs/getting-started.md) and [Configuration](docs/configuration.md).

## Compatibility

<!-- kit:compatibility -->
| Module | Framework | Lowest supported | Latest tested | Go |
| --- | --- | --- | --- | --- |
| `github.com/bowerbird-si/laravel-go-openapi-validator` | `go.laravel.com` v0.7.0 | v0.7.0 | v0.7.0 | 1.27 |
<!-- /kit:compatibility -->

<!-- kit:counts -->
40 tests · 137 PHP fixtures · 11 fuzz targets (counted by `kit readme`)
<!-- /kit:counts -->

<!-- kit:related -->
## Related packages

- [`laravel-rust-openapi-validator`](https://github.com/bowerbird-si/laravel-rust-openapi-validator): the Rust version of this package.
- [`laravel-go-openapi-builder`](https://github.com/bowerbird-si/laravel-go-openapi-builder): build and serve OpenAPI 3.1 documents from Laravel for Go routes.
- [`laravel-go-json-schema`](https://github.com/bowerbird-si/laravel-go-json-schema): JSON Schema validator powering draft-04/07 keyword and format checks.
- [`laravel-go-uri`](https://github.com/bowerbird-si/laravel-go-uri): RFC 3986 URI parser used for URI format and path matching.
<!-- /kit:related -->

## Contributing

Issues and pull requests are welcome, of any size: bug reports, failing test cases, docs fixes, new
features. Contributions written with AI coding agents are welcome too; please say what you checked. Run
`scripts/kit ci` before opening a pull request, and see [CONTRIBUTING.md](CONTRIBUTING.md). If you aren't
sure, open an issue first.

## Credits

Based on [league/openapi-psr7-validator](https://github.com/thephpleague/openapi-psr7-validator). Its licence notice is in [NOTICE](NOTICE).

## Status and licence

Maintenance status: active.

<!-- kit:licence -->
Licence: [MIT](LICENSE).
<!-- /kit:licence -->

Community package, not affiliated with Laravel.
