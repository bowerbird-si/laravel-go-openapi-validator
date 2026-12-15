# Troubleshooting

Diagnose validation failures by sentinel error, inspect RFC 6901 JSON Pointers and breadcrumb chains, and resolve common OpenAPI 3.0 and 3.1 setup issues.

## Inspecting structured validation errors

Match categories with `errors.Is` and extract pointer details with `errors.As`:

```go
if err != nil {
	var ve *openapivalidator.ValidationError
	if errors.As(err, &ve) {
		fmt.Println("part:", ve.Part)
		fmt.Println("pointer:", ve.Pointer())
		fmt.Println("verbose:", ve.VerboseMessage())
	}
}
```

## Common errors

### `ErrNoOperation` or `ErrNoPath` on a route that exists

- **Cause:** The spec declares a `servers` entry with a base path (for example `https://api.example.test/v1`), or the Laravel API router mounts routes under `/api`, so the request path and spec path prefix do not align.
- **Fix:** Ensure either the OpenAPI `servers` URL includes the base path (`/api` or `/v1`) or the `paths` keys include the full prefix (`/api/books`). Check `NewPathFinder(doc, req.URL.String(), req.Method).Search()` in a unit test.

### `ErrInvalidSchema` when loading a YAML/JSON spec with `$ref`

- **Cause:** One of:
  1. The `$ref` uses a remote URL (`http://`, `https://`, `file://`) — remote `$ref`s are always blocked.
  2. The spec was loaded from a string (`FromYAML`/`FromJSON`) and references a local file without calling `WithAllowedRefDir(dir)`.
  3. A relative `$ref` uses `../` or a symlink to escape `AllowedRefDir`.
  4. A direct self-referential `$ref` cycle (`A -> A`) exists.
- **Fix:** Vendor external schemas locally inside one directory and pass `WithAllowedRefDir(dir)` (or load via `FromYAMLFile`/`FromJSONFile` from inside that directory).

### `ErrLimitExceeded` on large specs, bodies, or multipart uploads

- **Cause:** A document exceeded `MaxDocumentBytes` (default 4 MiB) or `MaxYAMLNodes` (default 100,000), a request/response body exceeded `MaxBodyBytes` (default 10 MiB), or a multipart payload exceeded `MaxMultipartParts` (default 100).
- **Fix:** Start from `openapivalidator.DefaultLimits()`, raise only the specific limit required by your endpoint, and pass it with `ValidatorBuilder.WithLimits(lim)` or the `OPENAPI_VALIDATOR_MAX_*` environment variables.

### `ErrInvalidHeaders` reporting missing `Content-Type`

- **Cause:** The OpenAPI operation defines a `requestBody.content` or `response.content` map, and the HTTP request or response omitted the `Content-Type` header.
- **Fix:** Send the expected `Content-Type` header (parameters such as `; charset=utf-8` are stripped before matching), or remove `content` from operations that expect no body (for example `204 No Content`).

### `ErrInvalidSecurity` even when an `Authorization` header is present

- **Cause:** For `type: http`, `scheme: bearer` requires a `Bearer ` prefix and `scheme: basic` requires a `Basic ` prefix. For `security` entries with multiple keys (AND union), every listed scheme must be satisfied simultaneously.
- **Fix:** Check both the `Authorization` prefix and whether the operation's `security` array lists schemes in one object (AND) or separate objects (OR). Use `security: []` on public operations to override document-level security.

### `ErrFormatMismatch` on `date-time`, `email`, or `uri`

- **Cause:** `date-time` requires a timezone (`Z` or `±HH:MM`), `email` requires a domain containing a dot or IP literal, and `uri` validates syntax with `laravel-go-uri`.
- **Fix:** Provide RFC 3339 timestamps with a timezone offset, or override a format per builder with `ValidatorBuilder.WithFormat("string", "custom", fn)`.
