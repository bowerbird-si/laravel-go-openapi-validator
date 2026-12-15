# Threat model

`laravel-go-openapi-validator` validates untrusted HTTP requests and application HTTP responses against OpenAPI 3.0 and 3.1 documents supplied from YAML, JSON, files, or an in-memory builder document.

## Trust boundaries

| Trusted | Untrusted |
| --- | --- |
| Application configuration (`Limits`, `AllowedRefDir`, `laravelopenapivalidator.Config`, custom `FormatFunc` registrations) | Incoming HTTP requests: method, URI, path segments, query parameters, headers, cookies, Authorization headers, and request bodies (JSON, form-urlencoded, multipart) |
| Application-authored OpenAPI specs compiled into the binary or stored in a trusted directory | Config-supplied OpenAPI YAML/JSON documents and local `$ref` targets (treated as untrusted parser input so malformed, oversized, cyclic, or alias-bomb specs fail closed without exhausting CPU or memory) |

Adversaries:

- A remote HTTP client sending oversized JSON/form/multipart bodies, deeply nested JSON or `deepObject` bracket keys, thousands of multipart parts, malformed Content-Type or Cookie headers, ReDoS-triggering strings against schema `pattern` regexes, or missing/forged authentication headers.
- An untrusted or compromised OpenAPI specification containing remote `$ref` URLs (SSRF), path-traversal or symlink-escaping local file `$ref`s (arbitrary local file read), cyclic `$ref` chains, YAML anchor/alias expansion bombs (billion laughs), or oversized schema regexes.

## Assets

- Availability and memory safety of the HTTP server: validating untrusted requests or loading specs must not cause unbounded memory allocation, stack overflow, or super-linear CPU blowup.
- Confidentiality of server files and internal network: loading specs and resolving `$ref`s must never make outbound network requests and must never read files outside the explicitly configured `AllowedRefDir`.
- Confidentiality of credentials and secrets: values of `Authorization` headers, API key headers/query params/cookies, and other sensitive request parameters must never be echoed into security error messages or middleware HTTP responses.
- Integrity of contract enforcement: validation failures must fail closed; invalid or contradictory schemas must return `ErrInvalidSchema` rather than silently passing.

## Threats and mitigations

| Threat | Mitigation | Where |
| --- | --- | --- |
| SSRF via remote `$ref` (`http://`, `https://`, `ftp://`, `file://`, or schemed URIs) | Remote and schemed `$ref`s are unconditionally rejected with `ErrInvalidSchema`. No network client exists anywhere in the package. | `ref.go` |
| Arbitrary local file read via `$ref` path traversal (`../`) or symlinks | Local file `$ref`s are only resolved when an `AllowedRefDir` is active (explicitly configured via `WithAllowedRefDir`, or automatically confined to the parent directory of the root file passed to `FromYAMLFile`/`FromJSONFile`; disabled completely for string/bytes loaders unless `WithAllowedRefDir` is set). Resolution uses `os.OpenRoot` to confine opens and prevent `..` traversal and symlink escapes out of the root directory, and rejects absolute paths. | `ref.go`, `document.go` |
| YAML alias/anchor expansion bombs (billion laughs) or deeply nested YAML/JSON specs | YAML is decoded via `yaml.Node` and walked with strict limits on input byte length (`MaxDocumentBytes`, default 4 MiB), nesting depth (`MaxYAMLDepth`, default 64), and total expanded nodes (`MaxYAMLNodes`, default 100,000). JSON decoding enforces `MaxDocumentBytes` and `MaxYAMLDepth`. Exceeding any bound returns `ErrLimitExceeded`. | `document.go`, `limits.go` |
| Cyclic or excessively deep `$ref` chains causing stack overflow or infinite loops | `$ref` resolution tracks both active recursion stack (rejecting direct self-referential loops with `ErrInvalidSchema`), maximum depth (`MaxRefDepth`, default 32), and total resolution steps (`MaxRefSteps`, default 256). Recursive schema graphs (e.g. linked-list nodes) reuse memoized `*Schema` pointers and are bounded during validation by `MaxSchemaDepth` (default 64). | `ref.go`, `schema.go` |
| Memory exhaustion from oversized HTTP bodies or multipart part floods | Request and response body reads are wrapped in `io.LimitReader(body, MaxBodyBytes+1)` (default 10 MiB); reading more than `MaxBodyBytes` aborts immediately with `ErrLimitExceeded` without buffering the rest of the stream. Multipart parsing enforces both `MaxBodyBytes` and `MaxMultipartParts` (default 100). Deeply nested `deepObject` query/form bracket parsing is bounded by `MaxSchemaDepth` and `MaxQueryParams` (default 1,000). | `body.go`, `params.go`, `middleware.go` |
| Regular expression denial of service (ReDoS) via schema `pattern` or path templates | All regex matching uses Go's standard `regexp` (RE2 linear-time engine), guaranteeing O(n) matching time. Schema pattern length is bounded by `MaxPatternLength` (default 4096) and compiled patterns are cached with a bounded cache size (`MaxRegexCacheEntries`, default 1024). Path matching uses linear-time segment matching / RE2. | `schema.go`, `address.go`, `pathfinder.go` |
| Quadratic blowup in `uniqueItems` validation on large arrays | Pairwise/canonical comparison work in `uniqueItems` is bounded by `MaxUniqueItemsComparisons` (default 1,000,000), failing with `ErrLimitExceeded` if exceeded. | `schema.go` |
| Credential leakage in security errors or HTTP middleware responses | `SecurityValidator` errors never include raw `Authorization` header values, API key values, or cookie values. Default HTTP middleware error responses return fixed, generic JSON error bodies (`400 Bad Request` / `401 Unauthorized` / `415 Unsupported Media Type` / `500 Internal Server Error`) without echoing raw request payloads or internal server paths. | `security.go`, `errors.go`, `middleware.go`, `laravelopenapivalidator/middleware.go` |
| OpenAPI 3.0/3.1 ambiguity or fail-open on unknown/malformed schemas | Invalid schema types, unbalanced path braces, undefined security scheme references, conflicting `schema`+`content` on parameters, and invalid regexes fail closed with `ErrInvalidSchema`. | `schema.go`, `params.go`, `security.go`, `address.go` |
| Header/cookie smuggling or case-sensitivity bypasses | Header lookups use canonical case-insensitive HTTP header matching. Security checks validate `Authorization` scheme prefixes strictly (`Basic ` / `Bearer `). Content-Type parameter parsing strips parameters cleanly and normalizes media type/subtype case-insensitively. | `params.go`, `body.go`, `security.go` |

## Assumptions

- Applications that use `SecurityValidator` understand that OpenAPI security validation checks presence and wire format (for example, `Bearer <token>` prefix or API key parameter presence), not cryptographic token verification or authorization; real authentication middleware must still verify credentials and scopes.
- When response validation is enabled in middleware, responses up to `MaxBodyBytes` are buffered in memory before being written to the client; streaming or large binary download endpoints should skip response validation or configure appropriate route scoping.
- OpenAPI documents loaded from files reside in a directory trusted by the operator; if user-supplied specs are ever loaded, callers must use `FromYAML`/`FromJSON` (which disables file `$ref`s by default) and conservative `Limits`.

## Pre-release verification

Before releasing, run the independent `review-port` audit, the independent `gpt-6.2-astra` security review, all conformance and security tests, and the Go fuzz targets over their committed seed corpora.
