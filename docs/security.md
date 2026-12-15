# Security

Trust boundaries, `$ref` confinement, resource limits, and application responsibilities when validating untrusted HTTP traffic against OpenAPI specifications.

## Trust boundaries

Incoming HTTP requests (paths, query strings, headers, cookies, `Authorization` headers, JSON, form, and multipart bodies) are untrusted input. Config-supplied OpenAPI YAML and JSON files are also parsed defensively so malformed, deeply nested, or cyclic documents fail closed without exhausting server memory or CPU.

For the full threat analysis, see [design/threat-model.md](../design/threat-model.md). To report a vulnerability privately, follow [SECURITY.md](../SECURITY.md).

## What the package enforces

- **No remote `$ref` fetching:** Any `$ref` containing a URI scheme (`http:`, `https:`, `file:`, `ftp:`, etc.) or protocol-relative prefix (`//`) is rejected with `ErrInvalidSchema`. The package contains no outbound network client.
- **Directory-confined local file `$ref`s:** Relative file `$ref`s are only resolved inside `AllowedRefDir` (or the loaded spec file's parent directory for `FromYAMLFile`/`FromJSONFile`), and are disabled for string/bytes loaders unless `WithAllowedRefDir` is set. Files are opened through Go's `os.OpenRoot`, blocking `../` traversal and symlink escapes outside the root directory.
- **YAML alias bomb and nesting protection:** YAML is decoded through `yaml.Node` with hard caps on byte length (`MaxDocumentBytes`), nesting depth (`MaxYAMLDepth`), and total expanded nodes (`MaxYAMLNodes`), returning `ErrLimitExceeded` before memory grows unbounded.
- **Bounded `$ref` chains and cyclic schemas:** `$ref` resolution enforces `MaxRefDepth` and `MaxRefSteps` and rejects direct self-cycles with `ErrInvalidSchema`. Recursive schema graphs share memoized pointers and stop at `MaxSchemaDepth`.
- **Bounded HTTP body and multipart parsing:** Request and response bodies are read through `io.LimitReader(body, MaxBodyBytes+1)`, failing immediately with `ErrLimitExceeded` when exceeded. Multipart parsing caps both total bytes (`MaxBodyBytes`) and part count (`MaxMultipartParts`). Query and form parsing caps key-value count (`MaxQueryParams`) and bracket nesting (`MaxSchemaDepth`).
- **Linear-time regular expressions:** Schema `pattern` evaluation uses Go's RE2 `regexp` engine (linear time in input length), caps pattern byte length (`MaxPatternLength`), and bounds the compiled regex cache (`MaxRegexCacheEntries`).
- **No secret leakage in security errors or default middleware replies:** `SecurityValidator` errors never include raw `Authorization`, API key, or cookie values. Default middleware error handlers return fixed generic messages via `PublicMessageForError`.

## What your application must still do

- **Authenticate and authorize requests:** OpenAPI security validation checks presence and wire format (for example, a `Bearer ` prefix or an API key header), not JWT signatures, API key validity, or user permissions. Always run real authentication and authorization middleware.
- **Enforce rate limits and reverse-proxy body limits:** Keep HTTP server read timeouts (`ReadHeaderTimeout`, `ReadTimeout`) and request size limits active in front of validation middleware.
- **Skip response validation on large streaming endpoints:** Response validation buffers up to `MaxBodyBytes` before writing headers to the client; exclude file downloads and SSE streams from response validation middleware.
- **Keep OpenAPI files in a trusted directory:** Do not point `AllowedRefDir` at a directory containing secrets or user-uploaded files.
