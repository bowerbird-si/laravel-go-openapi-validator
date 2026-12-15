# laravel-go-openapi-validator

<!-- kit:badges -->
[![CI](https://img.shields.io/github/actions/workflow/status/bowerbird-si/laravel-go-openapi-validator/ci.yml?branch=main&style=flat&logo=githubactions&logoColor=white&label=CI)](https://github.com/bowerbird-si/laravel-go-openapi-validator/actions/workflows/ci.yml) [![status: pre-release](https://img.shields.io/badge/status-pre--release-orange?style=flat)](#status-and-licence) [![docs](https://img.shields.io/badge/docs-guide-blue?style=flat&logo=readthedocs)](https://github.com/bowerbird-si/laravel-go-openapi-validator/blob/main/docs/index.md) [![PHP parity: full](https://img.shields.io/badge/parity-full%20%C2%B7%20137%20fixtures-brightgreen?style=flat&logo=php)](#php-parity) [![Go 1.27](https://img.shields.io/badge/Go-1.27-blue?style=flat&logo=go)](#compatibility) [![Licence: MIT](https://img.shields.io/badge/licence-MIT-blue?style=flat)](LICENSE)
<!-- /kit:badges -->

Go port of [`league/openapi-psr7-validator`](https://github.com/thephpleague/openapi-psr7-validator): validate HTTP requests and responses against OpenAPI 3.0 and 3.1 documents.

It aims to produce the same output as the PHP package on Laravel for Go, and is tested against fixtures
that PHP itself generates.

**Status:** in development, not released yet.

## Quick start

```sh
go get github.com/bowerbird-si/laravel-go-openapi-validator
```

```go
package openapivalidator_test

import (
	"fmt"

	"github.com/bowerbird-si/laravel-go-openapi-validator"
)

// The quick start: the README shows this example, and CI runs it.
func Example() {
	fmt.Println(openapivalidator.Version != "")
	// Output: true
}
```

The same code is in [`example_test.go`](example_test.go); CI compiles it, and runs it when it has an `// Output:` line.

## PHP parity

<!-- kit:parity -->
Follows [league/openapi-psr7-validator](https://github.com/thephpleague/openapi-psr7-validator) 0.24 (commit `10675b6eb7eb`).

| Parity level | Abilities | Covered | Diverged | Planned | PHP fixtures | Last verified |
| --- | --- | --- | --- | --- | --- | --- |
| full | 51 | 50 | 1 | 0 | 137 | 2026-12-15 |

Every ability is listed in [`parity.toml`](https://github.com/bowerbird-si/laravel-go-openapi-validator/blob/main/parity.toml), with the tests that cover it or the reason it differs.
<!-- /kit:parity -->

## Differences from PHP

None yet. Every deliberate difference is listed here, with its reason.

## Installation and configuration

See the [guide](https://github.com/bowerbird-si/laravel-go-openapi-validator/blob/main/docs/index.md).

## Compatibility

<!-- kit:compatibility -->
| Module | Framework | Lowest supported | Latest tested | Go |
| --- | --- | --- | --- | --- |
| `github.com/bowerbird-si/laravel-go-openapi-validator` | `go.laravel.com` v0.3.0 | v0.3.0 | v0.3.0 | 1.27 |
<!-- /kit:compatibility -->

<!-- kit:counts -->
25 tests · 137 PHP fixtures · 5 fuzz targets (counted by `kit readme`)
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
