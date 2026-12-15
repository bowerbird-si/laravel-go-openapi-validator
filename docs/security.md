# Security

Trust boundaries, `$ref` confinement, resource limits, and application responsibilities when validating untrusted HTTP traffic against OpenAPI specifications.

## Trust boundaries

Incoming HTTP requests (paths, query strings, headers, cookies, `Authorization` headers, JSON, form, and multipart bodies) are untrusted input. Config-supplied OpenAPI YAML and JSON files are also parsed defensively so malformed, deeply nested, or cyclic documents fail closed without exhausting server memory or CPU.

For the full threat analysis, see [design/threat-model.md](../design/threat-model.md). To report a vulnerability privately, follow [SECURITY.md](../SECURITY.md).

## What the package enforces

- **No remote `$ref` fetching:** Any `$ref` containing a URI scheme (`http:`, `https:`, `file:`, `ftp:`, etc.) or protocol-relative prefix (`//`) is rejected with `ErrInvalidSchema`. The package contains no outbound network client.
- **Directory-confined local file `$ref`s:** Relative file `$ref`s are only resolved inside `AllowedRefDir` (or the loaded spec file's parent directory for `FromYAMLFile`/`FromJSONFile`), and are disabled for string/bytes loaders unless `WithAllowedRefDir` is set. Files are opened through Go's `os.OpenRoot`, blocking `../` traversal and symlink escapes outside the root directory. Document cache keys bind loader kind, effective `AllowedRefDir`, and load-time limits.
- **Cumulative document, alias, and duplicate-key protection:** YAML and JSON loaders share cumulative caps across all referenced files for total bytes (`MaxDocumentBytes`), nesting depth (`MaxYAMLDepth`), and total visited nodes (`MaxYAMLNodes`), and reject duplicate mapping keys and trailing JSON tokens.
- **Bounded `$ref` chains and schema work:** `$ref` resolution enforces `MaxRefDepth` and `MaxRefSteps` without allowing cycle memoization to mask limit errors, rejects direct self-cycles with `ErrInvalidSchema`, and evaluates OpenAPI 3.1 `$ref` siblings conjunctively. Schema validation bounds recursion (`MaxSchemaDepth`), total evaluation steps (`MaxSchemaSteps`), retained combinator errors (`MaxCombinatorErrors`), and `uniqueItems` work (`MaxUniqueItemsComparisons`).
- **Bounded HTTP body, multipart, and query parsing:** Request and response bodies are read through `io.LimitReader(body, MaxBodyBytes+1)` even when no schema is declared for the media type. Raw and pre-parsed multipart inputs enforce both `MaxBodyBytes` and `MaxMultipartParts`. Query, cookie, and form parsing scans incrementally up to `MaxQueryParams`, rejects malformed percent-encoding, and enforces `MaxSchemaDepth` on bracket nesting.
- **Linear-time regular expressions:** Schema `pattern` evaluation uses Go's RE2 `regexp` engine (linear time in input length), caps pattern byte length (`MaxPatternLength`), and bounds the compiled regex cache (`MaxRegexCacheEntries`).
- **Strict supported security scheme enforcement:** Only `http` (`basic`, `bearer`) and `apiKey` (`header`, `query`, `cookie`) schemes are validated at the wire-format level; unsupported scheme types (`oauth2`, `openIdConnect`, `mutualTLS`) and malformed/ambiguous credentials fail closed.
- **Redacted diagnostics and fixed default HTTP replies:** Validation errors, `SchemaError` messages, and loader errors omit raw header, cookie, query, path, `Content-Type`, unmatched URL path, schema input, unexpected `additionalProperties: false` key names, and filesystem path values. Default middleware error handlers return fixed generic messages via `PublicMessageForError` with safe status codes (`400`, `401`, `404`, `413`, `500`). Note for custom error handlers and structured loggers: `SchemaError.BreadCrumb` (and `VerboseMessage()`) intentionally retain JSON property path segments—including dynamic keys matched by `additionalProperties` schemas or `patternProperties`—to report RFC 6901 error pointers.
- **Laravel response-buffering boundary:** In `laravelopenapivalidator.Middleware`, request bodies are read with `io.LimitReader` up to `MaxBodyBytes`, while response validation checks `len(res.Body)` after the handler produces a buffered `*web.Response`, returns a materialized snapshot so deferred `Then` hooks cannot alter validated output, and fails closed with `ErrInvalidResponseMessage` (500) on unbuffered `web.File`, `web.Download`, and `web.Stream*` responses.

## What your application must still do

- **Authenticate and authorize requests:** OpenAPI security validation checks presence and wire format (for example, valid Basic base64 credentials, a `Bearer <token>` header, or an unambiguous API key), not JWT signatures, API key validity, or user permissions. Always run real authentication and authorization middleware.
- **Enforce rate limits and reverse-proxy body limits:** Keep HTTP server read timeouts (`ReadHeaderTimeout`, `ReadTimeout`) and request size limits active in front of validation middleware.
- **Exclude file downloads and streams from response validation:** Core `net/http` middleware buffers responses up to `MaxBodyBytes` before writing to the client; Laravel middleware rejects unbuffered `web.File`, `web.Download`, and `web.Stream*` responses when `ValidateResponses` is enabled. Scope response validation middleware away from streaming endpoints.
- **Keep OpenAPI files in a trusted directory:** Do not point `AllowedRefDir` at a directory containing secrets or user-uploaded files.
