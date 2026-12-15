# Configuration

Configure resource limits on the core `ValidatorBuilder` and control Laravel for Go middleware through `OPENAPI_VALIDATOR_*` environment variables or `laravelopenapivalidator.Config`.

## Core `Limits`

Start from `openapivalidator.DefaultLimits()` and adjust any bound you need before passing it to `ValidatorBuilder.WithLimits`:

| Field | Default | Purpose |
| --- | --- | --- |
| `MaxDocumentBytes` | `4 MiB` | Caps YAML/JSON spec file and string byte size |
| `MaxYAMLNodes` | `100,000` | Caps YAML node visits including alias expansions |
| `MaxYAMLDepth` | `64` | Caps YAML and JSON nesting depth |
| `MaxRefDepth` | `32` | Caps nested `$ref` chain depth |
| `MaxRefSteps` | `256` | Caps total `$ref` resolutions per document load |
| `MaxBodyBytes` | `10 MiB` | Caps HTTP request and response body bytes read |
| `MaxMultipartParts` | `100` | Caps parts parsed from a `multipart/*` body |
| `MaxQueryParams` | `1,000` | Caps query and form key-value entries parsed |
| `MaxSchemaDepth` | `64` | Caps recursive schema validation depth |
| `MaxPatternLength` | `4096` | Caps schema `pattern` regex length in bytes |
| `MaxRegexCacheEntries` | `1024` | Caps compiled regex cache entries |
| `MaxUniqueItemsComparisons` | `1,000,000` | Caps `uniqueItems` comparison work |

Every field must be strictly positive; `Limits.Validate()` returns `ErrInvalidSchema` otherwise.

## Laravel for Go environment variables

`laravelopenapivalidator.New()` reads these environment variables before running any configure callbacks:

| Environment variable | `Config` field | Default | Description |
| --- | --- | --- | --- |
| `OPENAPI_VALIDATOR_SPEC_PATH` | `SpecPath` | `""` | Path to a YAML or JSON OpenAPI spec file |
| `OPENAPI_VALIDATOR_ALLOWED_REF_DIR` | `AllowedRefDir` | `""` | Directory confining relative local file `$ref`s |
| `OPENAPI_VALIDATOR_VALIDATE_REQUESTS` | `ValidateRequests` | `true` | Validate incoming requests in `Middleware()` |
| `OPENAPI_VALIDATOR_VALIDATE_RESPONSES` | `ValidateResponses` | `false` | Validate outgoing responses in `Middleware()` |
| `OPENAPI_VALIDATOR_SKIP_VALIDATION` | `SkipValidation` | `false` | Bypass validation in `Middleware()` |
| `OPENAPI_VALIDATOR_MAX_DOCUMENT_BYTES` | `Limits.MaxDocumentBytes` | `4194304` | Max OpenAPI document size in bytes |
| `OPENAPI_VALIDATOR_MAX_BODY_BYTES` | `Limits.MaxBodyBytes` | `10485760` | Max HTTP body bytes read during validation |
| `OPENAPI_VALIDATOR_MAX_MULTIPART_PARTS` | `Limits.MaxMultipartParts` | `100` | Max parts parsed from multipart bodies |

## Document sources in `laravelopenapivalidator.Config`

When `SkipValidation` is `false`, configure one document source. Precedence order:

1. `cfg.Document`: a pre-compiled `*openapivalidator.Document`.
2. `cfg.BuilderDocument`: an `*openapibuilder.Document` from [laravel-go-openapi-builder](https://oss.bowerbird.si/go-openapi-builder/).
3. `cfg.BuilderFunc`: a callback returning `(*openapibuilder.Document, error)` during application boot.
4. `cfg.SpecPath`: a YAML or JSON file loaded from disk.

If no source is set and `SkipValidation` is `false`, `Package.Register` returns an error so misconfigured deployments fail at startup.

## Per-route middleware overrides

Override request validation, response validation, the backing service, or error responses on a single route group without changing application config:

```go
route.Middleware(laravelopenapivalidator.Middleware(
	laravelopenapivalidator.WithValidateRequests(true),
	laravelopenapivalidator.WithValidateResponses(true),
	laravelopenapivalidator.WithErrorHandler(func(r *web.Request, err error) *web.Response {
		return web.JSON(map[string]string{
			"error": openapivalidator.PublicMessageForError(err),
		}).WithStatus(openapivalidator.HTTPStatusForError(err))
	}),
))
```
