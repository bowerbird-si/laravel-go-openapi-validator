package openapivalidator_test

import (
	"bytes"
	"errors"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	openapivalidator "github.com/bowerbird-si/laravel-go-openapi-validator"
)

func TestSecurityRejectsRemoteRefs(t *testing.T) {
	cases := []string{
		"http://example.test/evil.yaml#/Schema",
		"https://example.test/evil.yaml#/Schema",
		"file:///etc/passwd",
		"//example.test/evil.yaml",
		"ftp://example.test/schema.json",
	}

	for _, ref := range cases {
		spec := "openapi: '3.0.3'\npaths:\n  /x:\n    get:\n      responses:\n        '200':\n          description: ok\n          content:\n            application/json:\n              schema:\n                $ref: '" + ref + "'\n"
		_, err := openapivalidator.NewBuilder().FromYAML(spec).Document()
		if !errors.Is(err, openapivalidator.ErrInvalidSchema) {
			t.Fatalf("ref %q: expected ErrInvalidSchema, got %v", ref, err)
		}
	}
}

func TestSecurityRejectsTraversalAndSymlinkEscapeRefs(t *testing.T) {
	outer := t.TempDir()
	allowed := filepath.Join(outer, "specs")
	if err := os.MkdirAll(allowed, 0o700); err != nil {
		t.Fatal(err)
	}

	secretFile := filepath.Join(outer, "secret.yaml")
	if err := os.WriteFile(secretFile, []byte("Secret:\n  type: string\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Direct path traversal (`../secret.yaml`) must be rejected.
	traversalSpec := filepath.Join(allowed, "traversal.yaml")
	if err := os.WriteFile(traversalSpec, []byte(`
openapi: "3.0.3"
paths:
  /x:
    get:
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema:
                $ref: "../secret.yaml#/Secret"
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openapivalidator.NewBuilder().FromYAMLFile(traversalSpec).Document(); !errors.Is(err, openapivalidator.ErrInvalidSchema) {
		t.Fatalf("expected ErrInvalidSchema for traversal ref, got %v", err)
	}

	// 2. Symlink inside allowed dir pointing outside allowed dir must be rejected by os.OpenRoot.
	symlinkPath := filepath.Join(allowed, "link.yaml")
	if err := os.Symlink(secretFile, symlinkPath); err != nil {
		t.Skipf("symlinks not supported: %v", err)
	}
	symlinkSpec := filepath.Join(allowed, "symlink.yaml")
	if err := os.WriteFile(symlinkSpec, []byte(`
openapi: "3.0.3"
paths:
  /x:
    get:
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema:
                $ref: "./link.yaml#/Secret"
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openapivalidator.NewBuilder().FromYAMLFile(symlinkSpec).Document(); !errors.Is(err, openapivalidator.ErrInvalidSchema) {
		t.Fatalf("expected ErrInvalidSchema for symlink escape ref, got %v", err)
	}

	// 3. String loader without AllowedRefDir rejects local file refs.
	if _, err := openapivalidator.NewBuilder().FromYAML(`
openapi: "3.0.3"
paths:
  /x:
    get:
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema:
                $ref: "./other.yaml#/A"
`).Document(); !errors.Is(err, openapivalidator.ErrInvalidSchema) {
		t.Fatalf("expected ErrInvalidSchema for file ref from string without AllowedRefDir, got %v", err)
	}
}

func TestSecurityRejectsYAMLAliasBombAndLimits(t *testing.T) {
	// Classic billion-laughs YAML alias bomb.
	bomb := `
openapi: "3.0.3"
x-a: &a ["lol", "lol", "lol", "lol", "lol", "lol", "lol", "lol", "lol", "lol"]
x-b: &b [*a, *a, *a, *a, *a, *a, *a, *a, *a, *a]
x-c: &c [*b, *b, *b, *b, *b, *b, *b, *b, *b, *b]
x-d: &d [*c, *c, *c, *c, *c, *c, *c, *c, *c, *c]
x-e: &e [*d, *d, *d, *d, *d, *d, *d, *d, *d, *d]
x-f: &f [*e, *e, *e, *e, *e, *e, *e, *e, *e, *e]
paths: {}
`
	_, err := openapivalidator.NewBuilder().FromYAML(bomb).Document()
	if !errors.Is(err, openapivalidator.ErrLimitExceeded) {
		t.Fatalf("expected ErrLimitExceeded for YAML alias bomb, got %v", err)
	}

	// Document size bound.
	lim := openapivalidator.DefaultLimits()
	lim.MaxDocumentBytes = 128
	_, err = openapivalidator.NewBuilder().
		WithLimits(lim).
		FromYAML(strings.Repeat(" ", 200)).
		Document()
	if !errors.Is(err, openapivalidator.ErrLimitExceeded) {
		t.Fatalf("expected ErrLimitExceeded for oversized document, got %v", err)
	}
}

func TestSecurityRejectsDirectCyclicRefAndBoundsRecursiveSchema(t *testing.T) {
	// Direct self-cycle: A -> A.
	directCycle := `
openapi: "3.0.3"
components:
  schemas:
    A:
      $ref: "#/components/schemas/A"
paths: {}
`
	if _, err := openapivalidator.NewBuilder().FromYAML(directCycle).Document(); !errors.Is(err, openapivalidator.ErrInvalidSchema) {
		t.Fatalf("expected ErrInvalidSchema for direct self-ref cycle, got %v", err)
	}

	// Legitimate recursive schema (linked list) loads cleanly and enforces MaxSchemaDepth.
	recursiveSpec := `
openapi: "3.0.3"
components:
  schemas:
    Node:
      type: object
      properties:
        next:
          $ref: "#/components/schemas/Node"
paths:
  /nodes:
    post:
      requestBody:
        content:
          application/json:
            schema:
              $ref: "#/components/schemas/Node"
      responses:
        "200":
          description: ok
`
	lim := openapivalidator.DefaultLimits()
	lim.MaxSchemaDepth = 4
	v, err := openapivalidator.NewBuilder().FromYAML(recursiveSpec).WithLimits(lim).ServerRequestValidator()
	if err != nil {
		t.Fatalf("recursive schema should load: %v", err)
	}
	// Depth 6 JSON nested object exceeds MaxSchemaDepth=4.
	deep := `{"next":{"next":{"next":{"next":{"next":{"next":{}}}}}}}`
	req := httptest.NewRequest(http.MethodPost, "/nodes", strings.NewReader(deep))
	req.Header.Set("Content-Type", "application/json")
	if _, err := v.Validate(req); !errors.Is(err, openapivalidator.ErrLimitExceeded) {
		t.Fatalf("expected ErrLimitExceeded for deep recursive schema payload, got %v", err)
	}
}

func TestSecurityBodySizeAndMultipartPartLimitsAndNoSecretLeak(t *testing.T) {
	spec := `
openapi: "3.0.3"
components:
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
paths:
  /data:
    post:
      security:
        - bearerAuth: []
      requestBody:
        content:
          application/json:
            schema:
              type: object
          multipart/form-data:
            schema:
              type: object
      responses:
        "200":
          description: ok
`
	lim := openapivalidator.DefaultLimits()
	lim.MaxBodyBytes = 64
	lim.MaxMultipartParts = 2
	v, err := openapivalidator.NewBuilder().FromYAML(spec).WithLimits(lim).ServerRequestValidator()
	if err != nil {
		t.Fatalf("build validator: %v", err)
	}

	// Oversized JSON body.
	big := `{"a":"` + strings.Repeat("x", 100) + `"}`
	reqBig := httptest.NewRequest(http.MethodPost, "/data", strings.NewReader(big))
	reqBig.Header.Set("Content-Type", "application/json")
	reqBig.Header.Set("Authorization", "Bearer tok")
	if _, err := v.Validate(reqBig); !errors.Is(err, openapivalidator.ErrLimitExceeded) {
		t.Fatalf("expected ErrLimitExceeded for oversized body, got %v", err)
	}

	// Multipart with 3 parts > MaxMultipartParts=2.
	limMP := openapivalidator.DefaultLimits()
	limMP.MaxMultipartParts = 2
	vMP, err := openapivalidator.NewBuilder().FromYAML(spec).WithLimits(limMP).ServerRequestValidator()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("a", "1")
	_ = mw.WriteField("b", "2")
	_ = mw.WriteField("c", "3")
	_ = mw.Close()

	reqMP := httptest.NewRequest(http.MethodPost, "/data", bytes.NewReader(buf.Bytes()))
	reqMP.Header.Set("Content-Type", mw.FormDataContentType())
	reqMP.Header.Set("Authorization", "Bearer tok")
	if _, err := vMP.Validate(reqMP); !errors.Is(err, openapivalidator.ErrLimitExceeded) {
		t.Fatalf("expected ErrLimitExceeded for too many multipart parts, got %v", err)
	}

	// Security failure must NEVER echo secret credential values.
	secretToken := "SYNTHETIC_SECRET_VALUE_987654"
	reqBadAuth := httptest.NewRequest(http.MethodPost, "/data", strings.NewReader(`{}`))
	reqBadAuth.Header.Set("Content-Type", "application/json")
	reqBadAuth.Header.Set("Authorization", "Token "+secretToken)
	_, err = v.Validate(reqBadAuth)
	if !errors.Is(err, openapivalidator.ErrInvalidSecurity) {
		t.Fatalf("expected ErrInvalidSecurity, got %v", err)
	}
	if strings.Contains(err.Error(), secretToken) {
		t.Fatalf("security error leaked raw secret token: %s", err.Error())
	}
}

func TestSecurityRejectsUnsupportedSecuritySchemesAndUndefinedRefs(t *testing.T) {
	unsupportedSpecs := []struct {
		name string
		spec string
	}{
		{
			name: "oauth2",
			spec: `
openapi: "3.0.3"
components:
  securitySchemes:
    oauth:
      type: oauth2
security:
  - oauth: [read]
paths:
  /x:
    get:
      responses:
        "200": { description: ok }
`,
		},
		{
			name: "openIdConnect",
			spec: `
openapi: "3.0.3"
components:
  securitySchemes:
    oidc:
      type: openIdConnect
paths:
  /x:
    get:
      security:
        - oidc: []
      responses:
        "200": { description: ok }
`,
		},
		{
			name: "mutualTLS",
			spec: `
openapi: "3.1.0"
components:
  securitySchemes:
    mtls:
      type: mutualTLS
paths:
  /x:
    get:
      security:
        - mtls: []
      responses:
        "200": { description: ok }
`,
		},
		{
			name: "unknown-http-scheme",
			spec: `
openapi: "3.0.3"
components:
  securitySchemes:
    digestAuth:
      type: http
      scheme: digest
paths:
  /x:
    get:
      security:
        - digestAuth: []
      responses:
        "200": { description: ok }
`,
		},
		{
			name: "unknown-apikey-in",
			spec: `
openapi: "3.0.3"
components:
  securitySchemes:
    badKey:
      type: apiKey
      in: body
      name: api_key
paths:
  /x:
    get:
      security:
        - badKey: []
      responses:
        "200": { description: ok }
`,
		},
		{
			name: "empty-apikey-name",
			spec: `
openapi: "3.0.3"
components:
  securitySchemes:
    badKey:
      type: apiKey
      in: header
      name: ""
paths:
  /x:
    get:
      security:
        - badKey: []
      responses:
        "200": { description: ok }
`,
		},
		{
			name: "undefined-scheme-at-compile-time",
			spec: `
openapi: "3.0.3"
paths:
  /x:
    get:
      security:
        - doesNotExist: []
      responses:
        "200": { description: ok }
`,
		},
	}

	for _, tc := range unsupportedSpecs {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := openapivalidator.NewBuilder().FromYAML(tc.spec).Document(); !errors.Is(err, openapivalidator.ErrInvalidSchema) {
				t.Fatalf("%s: expected ErrInvalidSchema at compile time, got %v", tc.name, err)
			}
		})
	}

	// Manually constructed Document via FromDocument also fails closed at request time.
	manualDoc := &openapivalidator.Document{
		OpenAPI: "3.0.3",
		Servers: []openapivalidator.Server{{URL: "/"}},
		Components: openapivalidator.Components{
			SecuritySchemes: map[string]*openapivalidator.SecurityScheme{
				"oauth": {Type: "oauth2"},
			},
		},
		PathOrder: []string{"/x"},
		Paths: map[string]*openapivalidator.PathItem{
			"/x": {
				Operations: map[string]*openapivalidator.Operation{
					"get": {
						Security: []openapivalidator.SecurityRequirement{{"oauth": {}}},
					},
				},
			},
		},
	}
	// FromDocument validates security declarations immediately at build time.
	if _, err := openapivalidator.NewBuilder().FromDocument(manualDoc).ServerRequestValidator(); !errors.Is(err, openapivalidator.ErrInvalidSchema) {
		t.Fatalf("FromDocument manual oauth2 doc expected ErrInvalidSchema, got %v", err)
	}
	// Direct NewServerRequestValidator also fails closed at request time even when
	// an earlier OR branch would have matched.
	manualDocOR := &openapivalidator.Document{
		OpenAPI: "3.0.3",
		Servers: []openapivalidator.Server{{URL: "/"}},
		Components: openapivalidator.Components{
			SecuritySchemes: map[string]*openapivalidator.SecurityScheme{
				"bearerAuth": {Type: "http", Scheme: "bearer"},
				"oauth":      {Type: "oauth2"},
			},
		},
		PathOrder: []string{"/x"},
		Paths: map[string]*openapivalidator.PathItem{
			"/x": {
				Operations: map[string]*openapivalidator.Operation{
					"get": {
						Security: []openapivalidator.SecurityRequirement{
							{"bearerAuth": {}},
							{"oauth": {}},
						},
					},
				},
			},
		},
	}
	vDirect := openapivalidator.NewServerRequestValidator(manualDocOR, openapivalidator.DefaultLimits(), nil)
	reqOR := httptest.NewRequest(http.MethodGet, "/x", nil)
	reqOR.Header.Set("Authorization", "Bearer valid-tok")
	if _, err := vDirect.Validate(reqOR); !errors.Is(err, openapivalidator.ErrInvalidSchema) {
		t.Fatalf("direct validator with matching first OR branch + unsupported second branch expected ErrInvalidSchema, got %v", err)
	}
}

func TestSecurityStrictCredentialWireFormatValidation(t *testing.T) {
	spec := `
openapi: "3.0.3"
components:
  securitySchemes:
    basicAuth:
      type: http
      scheme: basic
    bearerAuth:
      type: http
      scheme: bearer
    hdrKey:
      type: apiKey
      in: header
      name: X-Api-Key
    qryKey:
      type: apiKey
      in: query
      name: api_key
    ckKey:
      type: apiKey
      in: cookie
      name: sess_key
paths:
  /basic:
    get:
      security: [{ basicAuth: [] }]
      responses: { "200": { description: ok } }
  /bearer:
    get:
      security: [{ bearerAuth: [] }]
      responses: { "200": { description: ok } }
  /hdr:
    get:
      security: [{ hdrKey: [] }]
      responses: { "200": { description: ok } }
  /qry:
    get:
      security: [{ qryKey: [] }]
      responses: { "200": { description: ok } }
  /ck:
    get:
      security: [{ ckKey: [] }]
      responses: { "200": { description: ok } }
`
	v, err := openapivalidator.NewBuilder().FromYAML(spec).ServerRequestValidator()
	if err != nil {
		t.Fatal(err)
	}

	rejectCases := []struct {
		name string
		req  func() *http.Request
	}{
		{
			name: "basic-empty",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/basic", nil)
				r.Header.Set("Authorization", "Basic ")
				return r
			},
		},
		{
			name: "basic-invalid-base64",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/basic", nil)
				r.Header.Set("Authorization", "Basic !!!notbase64!!!")
				return r
			},
		},
		{
			name: "basic-missing-colon",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/basic", nil)
				r.Header.Set("Authorization", "Basic Zm9vYmFy") // "foobar" (no ':')
				return r
			},
		},
		{
			name: "basic-duplicate-authorization-headers",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/basic", nil)
				r.Header.Add("Authorization", "Basic dGVzdDpzZWNyZXQ=")
				r.Header.Add("Authorization", "Basic dGVzdDpzZWNyZXQ=")
				return r
			},
		},
		{
			name: "bearer-empty-token",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/bearer", nil)
				r.Header.Set("Authorization", "Bearer ")
				return r
			},
		},
		{
			name: "bearer-whitespace-in-token",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/bearer", nil)
				r.Header.Set("Authorization", "Bearer tok1 tok2")
				return r
			},
		},
		{
			name: "bearer-duplicate-headers",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/bearer", nil)
				r.Header.Add("Authorization", "Bearer tok1")
				r.Header.Add("Authorization", "Bearer tok2")
				return r
			},
		},
		{
			name: "apikey-header-empty",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/hdr", nil)
				r.Header.Set("X-Api-Key", "   ")
				return r
			},
		},
		{
			name: "apikey-header-duplicate",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/hdr", nil)
				r.Header.Add("X-Api-Key", "k1")
				r.Header.Add("X-Api-Key", "k2")
				return r
			},
		},
		{
			name: "apikey-query-empty",
			req:  func() *http.Request { return httptest.NewRequest(http.MethodGet, "/qry?api_key=", nil) },
		},
		{
			name: "apikey-query-no-equals",
			req:  func() *http.Request { return httptest.NewRequest(http.MethodGet, "/qry?api_key", nil) },
		},
		{
			name: "apikey-query-duplicate",
			req:  func() *http.Request { return httptest.NewRequest(http.MethodGet, "/qry?api_key=k1&api_key=k2", nil) },
		},
		{
			name: "apikey-query-structured-bracket",
			req:  func() *http.Request { return httptest.NewRequest(http.MethodGet, "/qry?api_key[0]=k1", nil) },
		},
		{
			name: "apikey-cookie-without-equals",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/ck", nil)
				r.Header.Set("Cookie", "sess_key")
				return r
			},
		},
		{
			name: "apikey-cookie-empty",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/ck", nil)
				r.Header.Set("Cookie", "sess_key=")
				return r
			},
		},
		{
			name: "apikey-cookie-quoted-empty",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/ck", nil)
				r.Header.Set("Cookie", `sess_key=""`)
				return r
			},
		},
		{
			name: "apikey-cookie-duplicate",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/ck", nil)
				r.Header.Set("Cookie", "sess_key=v1; sess_key=v2")
				return r
			},
		},
	}

	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := v.Validate(tc.req()); !errors.Is(err, openapivalidator.ErrInvalidSecurity) {
				t.Fatalf("%s: expected ErrInvalidSecurity, got %v", tc.name, err)
			}
		})
	}
}

func TestSecurityRedactsSecretsAndPathsAcrossAllErrors(t *testing.T) {
	secret := "SYNTHETIC_TOP_SECRET_CREDENTIAL_7788"
	spec := `
openapi: "3.0.3"
paths:
  /redact/{token}:
    post:
      parameters:
        - name: token
          in: path
          required: true
          schema:
            type: integer
        - name: X-Secret-Header
          in: header
          schema:
            type: integer
        - name: secret_cookie
          in: cookie
          schema:
            type: integer
        - name: secret_query
          in: query
          schema:
            type: integer
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              properties:
                pwd:
                  type: string
                  maxLength: 4
      responses:
        "200":
          description: ok
`
	v, err := openapivalidator.NewBuilder().FromYAML(spec).ServerRequestValidator()
	if err != nil {
		t.Fatal(err)
	}

	checkNoLeak := func(label string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: expected error, got nil", label)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("%s: err.Error() leaked secret: %s", label, err.Error())
		}
		var ve *openapivalidator.ValidationError
		if errors.As(err, &ve) && strings.Contains(ve.VerboseMessage(), secret) {
			t.Fatalf("%s: VerboseMessage() leaked secret: %s", label, ve.VerboseMessage())
		}
		var se *openapivalidator.SchemaError
		if errors.As(err, &se) {
			if se.Data != nil {
				t.Fatalf("%s: SchemaError.Data must not retain raw input, got %v", label, se.Data)
			}
			if strings.Contains(se.Error(), secret) {
				t.Fatalf("%s: SchemaError.Error() leaked secret: %s", label, se.Error())
			}
		}
	}

	// Header failure.
	rHdr := httptest.NewRequest(http.MethodPost, "/redact/1", strings.NewReader(`{}`))
	rHdr.Header.Set("Content-Type", "application/json")
	rHdr.Header.Set("X-Secret-Header", secret)
	_, err = v.Validate(rHdr)
	checkNoLeak("header", err)

	// Cookie failure.
	rCk := httptest.NewRequest(http.MethodPost, "/redact/1", strings.NewReader(`{}`))
	rCk.Header.Set("Content-Type", "application/json")
	rCk.Header.Set("Cookie", "secret_cookie="+secret)
	_, err = v.Validate(rCk)
	checkNoLeak("cookie", err)

	// Query failure.
	rQry := httptest.NewRequest(http.MethodPost, "/redact/1?secret_query="+secret, strings.NewReader(`{}`))
	rQry.Header.Set("Content-Type", "application/json")
	_, err = v.Validate(rQry)
	checkNoLeak("query", err)

	// Path failure.
	rPath := httptest.NewRequest(http.MethodPost, "/redact/"+secret, strings.NewReader(`{}`))
	rPath.Header.Set("Content-Type", "application/json")
	_, err = v.Validate(rPath)
	checkNoLeak("path", err)

	// Body schema failure (maxLength).
	rBody := httptest.NewRequest(http.MethodPost, "/redact/1", strings.NewReader(`{"pwd":"`+secret+`"}`))
	rBody.Header.Set("Content-Type", "application/json")
	_, err = v.Validate(rBody)
	checkNoLeak("body-maxLength", err)

	// Loader errors must not leak configured AllowedRefDir filesystem path.
	secretDir := filepath.Join(t.TempDir(), "PRIVATE_INTERNAL_DIR_MARKER")
	_, err = openapivalidator.NewBuilder().
		WithAllowedRefDir(secretDir).
		FromYAML("openapi: '3.0.3'\npaths: {}\n").
		Document()
	if err == nil {
		t.Fatal("expected error for non-existent AllowedRefDir")
	}
	if strings.Contains(err.Error(), "PRIVATE_INTERNAL_DIR_MARKER") {
		t.Fatalf("loader error leaked AllowedRefDir path: %s", err.Error())
	}
}

func TestSecurityRoutingNoAuthFallthroughAndAnchoredParamsAndServerBase(t *testing.T) {
	// 1. Overlapping candidates: /items/{id} (protected) vs /items/{slug} (public).
	// Ambiguous request (/items/42 matches both) MUST fail closed, and a request
	// matching only /items/{id} without auth MUST fail with ErrInvalidSecurity.
	ambigSpec := `
openapi: "3.0.3"
components:
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
paths:
  /items/{id}:
    get:
      security: [{ bearerAuth: [] }]
      parameters:
        - name: id
          in: path
          required: true
          schema: { type: integer }
      responses: { "200": { description: ok } }
  /items/{slug}:
    get:
      parameters:
        - name: slug
          in: path
          required: true
          schema: { type: string }
      responses: { "200": { description: ok } }
`
	vAmbig, err := openapivalidator.NewBuilder().FromYAML(ambigSpec).ServerRequestValidator()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vAmbig.Validate(httptest.NewRequest(http.MethodGet, "/items/42", nil)); !errors.Is(err, openapivalidator.ErrMultipleOperationsMismatch) {
		t.Fatalf("ambiguous /items/42 must fail closed with ErrMultipleOperationsMismatch, got %v", err)
	}

	// 2. Disjoint path param schemas: /items/{id} (int, protected) vs /items/{slug} (^[a-z]+$, public).
	// /items/42 resolves uniquely to /items/{id} and MUST fail with ErrInvalidSecurity (never falling through).
	disjointSpec := `
openapi: "3.0.3"
components:
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
paths:
  /items/{id}:
    get:
      security: [{ bearerAuth: [] }]
      parameters:
        - name: id
          in: path
          required: true
          schema: { type: integer }
      responses: { "200": { description: ok } }
  /items/{slug}:
    get:
      parameters:
        - name: slug
          in: path
          required: true
          schema:
            type: string
            pattern: "^[a-z]+$"
      responses: { "200": { description: ok } }
`
	vDisjoint, err := openapivalidator.NewBuilder().FromYAML(disjointSpec).ServerRequestValidator()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vDisjoint.Validate(httptest.NewRequest(http.MethodGet, "/items/42", nil)); !errors.Is(err, openapivalidator.ErrInvalidSecurity) {
		t.Fatalf("unique path match /items/42 without auth expected ErrInvalidSecurity, got %v", err)
	}

	// 3. Server base path narrowing: /v1/users/me picks static /users/me over /users/{id}.
	srvSpec := `
openapi: "3.0.3"
servers:
  - url: https://api.example.test/v1
paths:
  /users/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema: { type: integer }
      responses: { "200": { description: ok } }
  /users/me:
    get:
      responses: { "200": { description: ok } }
`
	vSrv, err := openapivalidator.NewBuilder().FromYAML(srvSpec).ServerRequestValidator()
	if err != nil {
		t.Fatal(err)
	}
	matched, err := vSrv.Validate(httptest.NewRequest(http.MethodGet, "https://api.example.test/v1/users/me", nil))
	if err != nil {
		t.Fatalf("server-prefixed static route failed: %v", err)
	}
	if matched.Path != "/users/me" {
		t.Fatalf("expected /users/me, got %s", matched.Path)
	}

	// 4. Anchored ParseParams rejects prefix/suffix substring match.
	addr := openapivalidator.NewOperationAddress("/users/{id}", "get")
	if _, err := addr.ParseParams("/extra/users/42"); !errors.Is(err, openapivalidator.ErrInvalidPath) {
		t.Fatalf("expected ErrInvalidPath for unanchored prefix path, got %v", err)
	}
	if _, err := addr.ParseParams("/users/42/extra"); !errors.Is(err, openapivalidator.ErrInvalidPath) {
		t.Fatalf("expected ErrInvalidPath for unanchored suffix path, got %v", err)
	}
}

func TestSecurityCachePolicyIsolation(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	if err := os.WriteFile(filepath.Join(dirA, "ref.yaml"), []byte("Val:\n  type: string\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := `
openapi: "3.0.3"
paths:
  /x:
    get:
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema:
                $ref: "./ref.yaml#/Val"
`
	cache := openapivalidator.NewMemoryCache()
	// Builder A allows refs in dirA -> succeeds and populates cache.
	if _, err := openapivalidator.NewBuilder().
		FromYAML(spec).
		WithAllowedRefDir(dirA).
		WithCache(cache, 0).
		OverrideCacheKey("shared-key").
		Document(); err != nil {
		t.Fatalf("builder A should succeed: %v", err)
	}
	// Builder B has NO AllowedRefDir -> MUST NOT get a cache hit from Builder A!
	if _, err := openapivalidator.NewBuilder().
		FromYAML(spec).
		WithCache(cache, 0).
		OverrideCacheKey("shared-key").
		Document(); !errors.Is(err, openapivalidator.ErrInvalidSchema) {
		t.Fatalf("builder B without AllowedRefDir must fail closed instead of hitting cache, got %v", err)
	}
	// Builder C points AllowedRefDir at dirB (missing ref.yaml) -> MUST NOT hit Builder A's cache!
	if _, err := openapivalidator.NewBuilder().
		FromYAML(spec).
		WithAllowedRefDir(dirB).
		WithCache(cache, 0).
		OverrideCacheKey("shared-key").
		Document(); !errors.Is(err, openapivalidator.ErrInvalidSchema) {
		t.Fatalf("builder C with different AllowedRefDir must fail closed, got %v", err)
	}
	// Builder D uses stricter MaxDocumentBytes -> MUST NOT hit permissive cache entry!
	strict := openapivalidator.DefaultLimits()
	strict.MaxDocumentBytes = 32
	if _, err := openapivalidator.NewBuilder().
		FromYAML(spec).
		WithAllowedRefDir(dirA).
		WithLimits(strict).
		WithCache(cache, 0).
		OverrideCacheKey("shared-key").
		Document(); !errors.Is(err, openapivalidator.ErrLimitExceeded) {
		t.Fatalf("builder D with stricter MaxDocumentBytes must return ErrLimitExceeded, got %v", err)
	}
}

func TestSecurityRefLimitNotSwallowedAndCumulativeMultiFileAndDuplicateKeys(t *testing.T) {
	// 1. Recursive schema exceeding MaxRefSteps must return ErrLimitExceeded (not swallowed by cycle memo).
	recSpec := `
openapi: "3.0.3"
components:
  schemas:
    A:
      type: object
      properties:
        b: { $ref: "#/components/schemas/B" }
    B:
      type: object
      properties:
        a: { $ref: "#/components/schemas/A" }
paths:
  /x:
    get:
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/A"
`
	limSteps := openapivalidator.DefaultLimits()
	limSteps.MaxRefSteps = 1
	if _, err := openapivalidator.NewBuilder().FromYAML(recSpec).WithLimits(limSteps).Document(); !errors.Is(err, openapivalidator.ErrLimitExceeded) {
		t.Fatalf("expected ErrLimitExceeded when MaxRefSteps=1 on recursive schema, got %v", err)
	}

	// 2. Cumulative multi-file MaxDocumentBytes budget.
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "main.yaml")
	extPath := filepath.Join(dir, "ext.yaml")
	mainBytes := []byte("openapi: '3.0.3'\npaths:\n  /x:\n    get:\n      responses:\n        '200':\n          description: ok\n          content:\n            application/json:\n              schema:\n                $ref: './ext.yaml#/S'\n")
	extBytes := []byte("S:\n  type: string\n  description: " + strings.Repeat("a", 200) + "\n")
	if err := os.WriteFile(mainPath, mainBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(extPath, extBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	limCum := openapivalidator.DefaultLimits()
	limCum.MaxDocumentBytes = int64(len(mainBytes) + 50)
	if _, err := openapivalidator.NewBuilder().FromYAMLFile(mainPath).WithLimits(limCum).Document(); !errors.Is(err, openapivalidator.ErrLimitExceeded) {
		t.Fatalf("expected cumulative ErrLimitExceeded across main+ext files, got %v", err)
	}

	// 3. Duplicate YAML and JSON keys rejected.
	dupYAML := "openapi: '3.0.3'\npaths:\n  /x:\n    get:\n      responses:\n        '200': { description: a }\n        '200': { description: b }\n"
	if _, err := openapivalidator.NewBuilder().FromYAML(dupYAML).Document(); !errors.Is(err, openapivalidator.ErrInvalidSchema) {
		t.Fatalf("expected ErrInvalidSchema for duplicate YAML key, got %v", err)
	}
	dupJSON := `{"openapi":"3.0.3","paths":{"/x":{"get":{"responses":{"200":{"description":"a"},"200":{"description":"b"}}}}}}`
	if _, err := openapivalidator.NewBuilder().FromJSON(dupJSON).Document(); !errors.Is(err, openapivalidator.ErrInvalidSchema) {
		t.Fatalf("expected ErrInvalidSchema for duplicate JSON key, got %v", err)
	}

	// 4. Malformed declarations rejected at compile time.
	badDecl := "openapi: '3.0.3'\npaths:\n  /x:\n    get:\n      parameters: 'not-an-array'\n      responses:\n        '200': { description: ok }\n"
	if _, err := openapivalidator.NewBuilder().FromYAML(badDecl).Document(); !errors.Is(err, openapivalidator.ErrInvalidSchema) {
		t.Fatalf("expected ErrInvalidSchema for malformed parameters declaration, got %v", err)
	}
	badReqBool := "openapi: '3.0.3'\npaths:\n  /x:\n    get:\n      parameters:\n        - name: q\n          in: query\n          required: 'yes'\n          schema: { type: string }\n      responses:\n        '200': { description: ok }\n"
	if _, err := openapivalidator.NewBuilder().FromYAML(badReqBool).Document(); !errors.Is(err, openapivalidator.ErrInvalidSchema) {
		t.Fatalf("expected ErrInvalidSchema for non-boolean required declaration, got %v", err)
	}
}

func TestSecuritySchemaStepBudgetUniqueItemsBudgetQueryAndBodyHardening(t *testing.T) {
	// 1. Combinator work budget bounds exponential revisiting within MaxSchemaDepth.
	lim := openapivalidator.DefaultLimits()
	lim.MaxSchemaSteps = 20
	lim.MaxCombinatorErrors = 3
	sv := openapivalidator.NewSchemaValidator(openapivalidator.ValidateAsRequest, openapivalidator.WithSchemaLimits(lim))
	leaf := &openapivalidator.Schema{HasType: true, Types: []string{"integer"}}
	cur := leaf
	for range 6 {
		cur = &openapivalidator.Schema{OneOf: []*openapivalidator.Schema{cur, cur}}
	}
	if err := sv.Validate("not-an-int", cur); !errors.Is(err, openapivalidator.ErrLimitExceeded) {
		t.Fatalf("expected ErrLimitExceeded from MaxSchemaSteps combinator blowup, got %v", err)
	}

	// 2. uniqueItems charges work incrementally for distinct items without waiting for hash collision.
	limU := openapivalidator.DefaultLimits()
	limU.MaxUniqueItemsComparisons = 10
	svU := openapivalidator.NewSchemaValidator(openapivalidator.ValidateAsRequest, openapivalidator.WithSchemaLimits(limU))
	tTrue := true
	uSchema := &openapivalidator.Schema{HasType: true, Types: []string{"array"}, UniqueItems: &tTrue}
	distinct := make([]any, 25)
	for i := range distinct {
		distinct[i] = i
	}
	if err := svU.Validate(distinct, uSchema); !errors.Is(err, openapivalidator.ErrLimitExceeded) {
		t.Fatalf("expected ErrLimitExceeded from uniqueItems incremental work budget, got %v", err)
	}

	// 3. Query limits: malformed percent-encoding, delimited split cap, deep bracket nesting.
	qSpec := `
openapi: "3.0.3"
paths:
  /q:
    get:
      parameters:
        - name: tags
          in: query
          style: form
          explode: false
          schema:
            type: array
            items: { type: string }
        - name: filter
          in: query
          style: deepObject
          explode: true
          schema:
            type: object
      responses: { "200": { description: ok } }
`
	limQ := openapivalidator.DefaultLimits()
	limQ.MaxQueryParams = 5
	limQ.MaxSchemaDepth = 3
	vQ, err := openapivalidator.NewBuilder().FromYAML(qSpec).WithLimits(limQ).ServerRequestValidator()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vQ.Validate(httptest.NewRequest(http.MethodGet, "/q?tags=%ZZ", nil)); !errors.Is(err, openapivalidator.ErrInvalidQueryArgs) {
		t.Fatalf("malformed percent-encoding expected ErrInvalidQueryArgs, got %v", err)
	}
	if _, err := vQ.Validate(httptest.NewRequest(http.MethodGet, "/q?tags=a,b,c,d,e,f", nil)); !errors.Is(err, openapivalidator.ErrLimitExceeded) {
		t.Fatalf("delimited array exceeding MaxQueryParams expected ErrLimitExceeded, got %v", err)
	}
	if _, err := vQ.Validate(httptest.NewRequest(http.MethodGet, "/q?filter[a][b][c][d]=1", nil)); !errors.Is(err, openapivalidator.ErrLimitExceeded) {
		t.Fatalf("deep bracket nesting exceeding MaxSchemaDepth expected ErrLimitExceeded, got %v", err)
	}

	// 4. Media-type casing precedence (exact case-insensitive beats */*) and MaxBodyBytes when schema is nil.
	bodySpec := `
openapi: "3.0.3"
paths:
  /media:
    post:
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              required: [must]
              properties:
                must: { type: integer }
          "*/*":
            schema:
              type: string
      responses: { "200": { description: ok } }
  /noschema:
    post:
      requestBody:
        required: true
        content:
          text/plain: {}
      responses: { "200": { description: ok } }
`
	limB := openapivalidator.DefaultLimits()
	limB.MaxBodyBytes = 16
	vB, err := openapivalidator.NewBuilder().FromYAML(bodySpec).WithLimits(limB).ServerRequestValidator()
	if err != nil {
		t.Fatal(err)
	}
	// Uppercase APPLICATION/JSON must select exact application/json (rejecting `{}`), NOT `*/*`.
	reqUpper := httptest.NewRequest(http.MethodPost, "/media", strings.NewReader(`{}`))
	reqUpper.Header.Set("Content-Type", "APPLICATION/JSON")
	if _, err := vB.Validate(reqUpper); !errors.Is(err, openapivalidator.ErrInvalidBody) {
		t.Fatalf("APPLICATION/JSON must match exact application/json schema, got %v", err)
	}
	// Missing schema on text/plain still enforces MaxBodyBytes.
	reqBigNoSchema := httptest.NewRequest(http.MethodPost, "/noschema", strings.NewReader(strings.Repeat("x", 32)))
	reqBigNoSchema.Header.Set("Content-Type", "text/plain")
	if _, err := vB.Validate(reqBigNoSchema); !errors.Is(err, openapivalidator.ErrLimitExceeded) {
		t.Fatalf("oversized body with nil schema expected ErrLimitExceeded, got %v", err)
	}
}

func TestSecurityServeMuxParityEscapedSegmentsAndFinalHardening(t *testing.T) {
	// 1. Escaped static segment (/users/%6d%65) matches /users/me consistently with http.ServeMux.
	muxSpec := `
openapi: "3.0.3"
components:
  securitySchemes:
    bearerAuth: { type: http, scheme: bearer }
paths:
  /users/me:
    get:
      security: [{ bearerAuth: [] }]
      responses: { "200": { description: ok } }
  /users/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema: { type: string }
      responses: { "200": { description: ok } }
`
	vMux, err := openapivalidator.NewBuilder().FromYAML(muxSpec).ServerRequestValidator()
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	muxDispatched := ""
	mux.HandleFunc("GET /users/me", func(w http.ResponseWriter, _ *http.Request) {
		muxDispatched = "/users/me"
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /users/{id}", func(w http.ResponseWriter, _ *http.Request) {
		muxDispatched = "/users/{id}"
		w.WriteHeader(http.StatusOK)
	})

	reqEscaped := httptest.NewRequest(http.MethodGet, "/users/%6d%65", nil)
	mux.ServeHTTP(httptest.NewRecorder(), reqEscaped)
	if muxDispatched != "/users/me" {
		t.Fatalf("ServeMux dispatched %q, expected /users/me", muxDispatched)
	}
	// Validator MUST select /users/me (requiring bearer auth), NOT fall into public /users/{id}.
	if _, err := vMux.Validate(reqEscaped); !errors.Is(err, openapivalidator.ErrInvalidSecurity) {
		t.Fatalf("escaped static path /users/%%6d%%65 without auth must fail with ErrInvalidSecurity, got %v", err)
	}
	reqEscapedAuth := httptest.NewRequest(http.MethodGet, "/users/%6d%65", nil)
	reqEscapedAuth.Header.Set("Authorization", "Bearer valid-tok")
	matched, err := vMux.Validate(reqEscapedAuth)
	if err != nil || matched.Path != "/users/me" {
		t.Fatalf("escaped static path with auth expected /users/me, got (%v, %v)", matched, err)
	}

	// 2. Schema-free required body, empty required text/plain, pre-parsed multipart without
	// boundary, math.MaxInt64 file size overflow, file+value collision, unreadable FileHeader.
	bodyHardSpec := `
openapi: "3.0.3"
paths:
  /bin:
    post:
      requestBody:
        required: true
        content:
          application/octet-stream: {}
          text/plain:
            schema: { type: string }
      responses: { "200": { description: ok } }
  /mp:
    post:
      requestBody:
        required: true
        content:
          multipart/form-data:
            schema:
              type: object
              properties:
                field: { type: string }
      responses: { "200": { description: ok } }
`
	vBody, err := openapivalidator.NewBuilder().FromYAML(bodyHardSpec).ServerRequestValidator()
	if err != nil {
		t.Fatal(err)
	}
	reqEmptyBin := httptest.NewRequest(http.MethodPost, "/bin", nil)
	reqEmptyBin.Header.Set("Content-Type", "application/octet-stream")
	if _, err := vBody.Validate(reqEmptyBin); !errors.Is(err, openapivalidator.ErrInvalidBody) {
		t.Fatalf("empty required schema-free octet-stream expected ErrInvalidBody, got %v", err)
	}
	reqEmptyText := httptest.NewRequest(http.MethodPost, "/bin", nil)
	reqEmptyText.Header.Set("Content-Type", "text/plain")
	if _, err := vBody.Validate(reqEmptyText); !errors.Is(err, openapivalidator.ErrInvalidBody) {
		t.Fatalf("empty required text/plain expected ErrInvalidBody, got %v", err)
	}
	// Pre-parsed multipart without boundary fails.
	reqNoBoundary := httptest.NewRequest(http.MethodPost, "/mp", nil)
	reqNoBoundary.Header.Set("Content-Type", "multipart/form-data")
	reqNoBoundary.MultipartForm = &multipart.Form{Value: map[string][]string{"field": {"ok"}}}
	if _, err := vBody.Validate(reqNoBoundary); !errors.Is(err, openapivalidator.ErrInvalidBody) {
		t.Fatalf("pre-parsed multipart without boundary expected ErrInvalidBody, got %v", err)
	}
	// FileHeader with Size == math.MaxInt64 must not overflow int64 addition.
	reqMaxInt := httptest.NewRequest(http.MethodPost, "/mp", nil)
	reqMaxInt.Header.Set("Content-Type", "multipart/form-data; boundary=abc")
	reqMaxInt.MultipartForm = &multipart.Form{
		File: map[string][]*multipart.FileHeader{
			"field": {{Filename: "huge.bin", Size: math.MaxInt64}},
		},
	}
	if _, err := vBody.Validate(reqMaxInt); !errors.Is(err, openapivalidator.ErrLimitExceeded) {
		t.Fatalf("FileHeader Size=MaxInt64 expected ErrLimitExceeded, got %v", err)
	}
	// Unreadable FileHeader (no backing bytes) fails closed instead of placeholder string.
	reqUnreadable := httptest.NewRequest(http.MethodPost, "/mp", nil)
	reqUnreadable.Header.Set("Content-Type", "multipart/form-data; boundary=abc")
	reqUnreadable.MultipartForm = &multipart.Form{
		File: map[string][]*multipart.FileHeader{
			"field": {{Filename: "ghost.bin", Size: 5}},
		},
	}
	if _, err := vBody.Validate(reqUnreadable); !errors.Is(err, openapivalidator.ErrInvalidBody) {
		t.Fatalf("unreadable FileHeader expected ErrInvalidBody, got %v", err)
	}
	// Same-name Value + File in MultipartForm must combine into slice (rejected by type: string).
	var mpBuf bytes.Buffer
	mpW := multipart.NewWriter(&mpBuf)
	_ = mpW.WriteField("field", "text-val")
	fw, _ := mpW.CreateFormFile("field", "f.txt")
	_, _ = fw.Write([]byte("file-val"))
	_ = mpW.Close()
	mf, err := multipart.NewReader(bytes.NewReader(mpBuf.Bytes()), mpW.Boundary()).ReadForm(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mf.RemoveAll() })
	reqCollision := httptest.NewRequest(http.MethodPost, "/mp", nil)
	reqCollision.Header.Set("Content-Type", mpW.FormDataContentType())
	reqCollision.MultipartForm = mf
	if _, err := vBody.Validate(reqCollision); !errors.Is(err, openapivalidator.ErrInvalidBody) {
		t.Fatalf("same-name Value+File collision against string schema expected ErrInvalidBody, got %v", err)
	}

	// 3. Diagnostic redaction: unmatched path, unexpected Content-Type, additionalProperties: false.
	marker := "SYNTHETIC_LEAK_MARKER_4455"
	_, err = vBody.Validate(httptest.NewRequest(http.MethodGet, "/secret/"+marker, nil))
	if !errors.Is(err, openapivalidator.ErrNoOperation) {
		t.Fatalf("expected ErrNoOperation, got %v", err)
	}
	if strings.Contains(err.Error(), marker) {
		t.Fatalf("unmatched-route error leaked path marker: %s", err.Error())
	}
	var ve *openapivalidator.ValidationError
	if errors.As(err, &ve) && strings.Contains(ve.Address.Path, marker) {
		t.Fatalf("unmatched-route ValidationError.Address.Path leaked marker: %q", ve.Address.Path)
	}

	reqBadCT := httptest.NewRequest(http.MethodPost, "/bin", strings.NewReader("hi"))
	reqBadCT.Header.Set("Content-Type", "application/"+marker)
	_, err = vBody.Validate(reqBadCT)
	if !errors.Is(err, openapivalidator.ErrInvalidHeaders) {
		t.Fatalf("expected ErrInvalidHeaders, got %v", err)
	}
	if strings.Contains(err.Error(), marker) {
		t.Fatalf("unexpected Content-Type error leaked marker: %s", err.Error())
	}

	sv := openapivalidator.NewSchemaValidator(openapivalidator.ValidateAsRequest)
	apFalse, err := openapivalidator.ParseSchemaFromJSON([]byte(`{"type":"object","additionalProperties":false}`))
	if err != nil {
		t.Fatal(err)
	}
	err = sv.Validate(map[string]any{marker: 1}, apFalse)
	if !errors.Is(err, openapivalidator.ErrKeywordMismatch) {
		t.Fatalf("expected ErrKeywordMismatch, got %v", err)
	}
	if strings.Contains(err.Error(), marker) {
		t.Fatalf("additionalProperties: false error leaked key marker: %s", err.Error())
	}

	// 4. Malformed contract fields: explicit null security, null required, unknown parameter.in.
	badNulls := []string{
		"openapi: '3.0.3'\nsecurity: null\npaths: {}\n",
		"openapi: '3.0.3'\npaths:\n  /x:\n    get:\n      parameters:\n        - name: a\n          in: query\n          required: null\n          schema: { type: string }\n      responses: { '200': { description: ok } }\n",
		"openapi: '3.0.3'\npaths:\n  /x:\n    get:\n      parameters:\n        - name: a\n          in: unknownLoc\n          required: true\n          schema: { type: string }\n      responses: { '200': { description: ok } }\n",
	}
	for i, s := range badNulls {
		if _, err := openapivalidator.NewBuilder().FromYAML(s).Document(); !errors.Is(err, openapivalidator.ErrInvalidSchema) {
			t.Fatalf("badNulls[%d]: expected ErrInvalidSchema, got %v", i, err)
		}
	}

	// 5. Resource limits: shared MaxCombinatorErrors, patternProperties step charging, YAML precheck depth.
	limComb := openapivalidator.DefaultLimits()
	limComb.MaxCombinatorErrors = 2
	svComb := openapivalidator.NewSchemaValidator(openapivalidator.ValidateAsRequest, openapivalidator.WithSchemaLimits(limComb))
	intLeaf := &openapivalidator.Schema{HasType: true, Types: []string{"integer"}}
	nestedAnyOf := &openapivalidator.Schema{
		AnyOf: []*openapivalidator.Schema{
			{AnyOf: []*openapivalidator.Schema{intLeaf, intLeaf, intLeaf}},
			{AnyOf: []*openapivalidator.Schema{intLeaf, intLeaf, intLeaf}},
		},
	}
	err = svComb.Validate("str", nestedAnyOf)
	var se *openapivalidator.SchemaError
	if !errors.As(err, &se) {
		t.Fatalf("expected *SchemaError, got %v", err)
	}
	var countInner func(*openapivalidator.SchemaError) int
	countInner = func(e *openapivalidator.SchemaError) int {
		total := len(e.Inner)
		for _, child := range e.Inner {
			total += countInner(child)
		}
		return total
	}
	if total := countInner(se); total > limComb.MaxCombinatorErrors {
		t.Fatalf("shared MaxCombinatorErrors=%d exceeded: retained %d inner errors", limComb.MaxCombinatorErrors, total)
	}

	limPat := openapivalidator.DefaultLimits()
	limPat.MaxSchemaSteps = 10
	svPat := openapivalidator.NewSchemaValidator(openapivalidator.ValidateAsRequest, openapivalidator.WithSchemaLimits(limPat))
	patSchema := &openapivalidator.Schema{
		HasType: true,
		Types:   []string{"object"},
		PatternProperties: map[string]*openapivalidator.Schema{
			"^match-a-": intLeaf,
			"^match-b-": intLeaf,
			"^match-c-": intLeaf,
		},
	}
	manyKeys := map[string]any{"k1": 1, "k2": 2, "k3": 3, "k4": 4}
	if err := svPat.Validate(manyKeys, patSchema); !errors.Is(err, openapivalidator.ErrLimitExceeded) {
		t.Fatalf("patternProperties non-match scans expected ErrLimitExceeded, got %v", err)
	}

	limYAML := openapivalidator.DefaultLimits()
	limYAML.MaxYAMLDepth = 8
	deepYAML := strings.Repeat("[", 20) + strings.Repeat("]", 20)
	if _, err := openapivalidator.NewBuilder().WithLimits(limYAML).FromYAML(deepYAML).Document(); !errors.Is(err, openapivalidator.ErrLimitExceeded) {
		t.Fatalf("deeply nested flow YAML expected ErrLimitExceeded, got %v", err)
	}
}

func TestSecurityFailClosedAndFormatEdgeCases(t *testing.T) {
	t.Run("unsupported HTTP security scheme rejects every Authorization header", func(t *testing.T) {
		spec := `
openapi: "3.0.3"
components:
  securitySchemes:
    digestAuth:
      type: http
      scheme: digest
paths:
  /protected:
    get:
      security:
        - digestAuth: []
      responses:
        "200": { description: ok }
`
		if _, err := openapivalidator.NewBuilder().FromYAML(spec).ServerRequestValidator(); !errors.Is(err, openapivalidator.ErrInvalidSchema) {
			t.Fatalf("compile-time digest scheme: expected ErrInvalidSchema, got %v", err)
		}

		manualDoc := &openapivalidator.Document{
			OpenAPI: "3.0.3",
			Servers: []openapivalidator.Server{{URL: "/"}},
			Components: openapivalidator.Components{
				SecuritySchemes: map[string]*openapivalidator.SecurityScheme{
					"digestAuth": {Type: "http", Scheme: "digest"},
				},
			},
			PathOrder: []string{"/protected"},
			Paths: map[string]*openapivalidator.PathItem{
				"/protected": {
					Operations: map[string]*openapivalidator.Operation{
						"get": {
							Security: []openapivalidator.SecurityRequirement{{"digestAuth": {}}},
						},
					},
				},
			},
		}
		if _, err := openapivalidator.NewBuilder().FromDocument(manualDoc).ServerRequestValidator(); !errors.Is(err, openapivalidator.ErrInvalidSchema) {
			t.Fatalf("FromDocument digest scheme: expected ErrInvalidSchema, got %v", err)
		}

		v := openapivalidator.NewServerRequestValidator(manualDoc, openapivalidator.DefaultLimits(), nil)
		headers := []string{
			"",
			`Digest username="alice", realm="api", nonce="abc", uri="/protected", response="deadbeef"`,
			"Bearer valid-token",
			"Basic YWxpY2U6c2VjcmV0",
			"Custom anything",
		}
		for _, auth := range headers {
			req := httptest.NewRequest(http.MethodGet, "/protected", nil)
			if auth != "" {
				req.Header.Set("Authorization", auth)
			}
			if _, err := v.Validate(req); !errors.Is(err, openapivalidator.ErrInvalidSchema) {
				t.Fatalf("digest scheme with Authorization %q: expected ErrInvalidSchema, got %v", auth, err)
			}
		}
	})

	t.Run("unsupported oauth2 and openIdConnect fail closed even with anonymous OR branch", func(t *testing.T) {
		for _, schemeType := range []string{"oauth2", "openIdConnect"} {
			for _, anonFirst := range []bool{false, true} {
				orderName := "unsupported-then-anon"
				reqsYAML := "        - auth: []\n        - {}"
				reqs := []openapivalidator.SecurityRequirement{{"auth": {}}, {}}
				if anonFirst {
					orderName = "anon-then-unsupported"
					reqsYAML = "        - {}\n        - auth: []"
					reqs = []openapivalidator.SecurityRequirement{{}, {"auth": {}}}
				}

				t.Run(schemeType+"/"+orderName, func(t *testing.T) {
					spec := `
openapi: "3.0.3"
components:
  securitySchemes:
    auth:
      type: ` + schemeType + `
paths:
  /maybe-public:
    get:
      security:
` + reqsYAML + `
      responses:
        "200": { description: ok }
`
					if _, err := openapivalidator.NewBuilder().FromYAML(spec).ServerRequestValidator(); !errors.Is(err, openapivalidator.ErrInvalidSchema) {
						t.Fatalf("compile-time %s (%s): expected ErrInvalidSchema, got %v", schemeType, orderName, err)
					}

					manualDoc := &openapivalidator.Document{
						OpenAPI: "3.0.3",
						Servers: []openapivalidator.Server{{URL: "/"}},
						Components: openapivalidator.Components{
							SecuritySchemes: map[string]*openapivalidator.SecurityScheme{
								"auth": {Type: schemeType},
							},
						},
						PathOrder: []string{"/maybe-public"},
						Paths: map[string]*openapivalidator.PathItem{
							"/maybe-public": {
								Operations: map[string]*openapivalidator.Operation{
									"get": {Security: reqs},
								},
							},
						},
					}
					v := openapivalidator.NewServerRequestValidator(manualDoc, openapivalidator.DefaultLimits(), nil)
					req := httptest.NewRequest(http.MethodGet, "/maybe-public", nil)
					if _, err := v.Validate(req); !errors.Is(err, openapivalidator.ErrInvalidSchema) {
						t.Fatalf("request-time %s (%s): expected ErrInvalidSchema, got %v", schemeType, orderName, err)
					}
				})
			}
		}
	})

	t.Run("nullable true with enum rejects null unless null is in enum", func(t *testing.T) {
		spec := `
openapi: "3.0.3"
paths:
  /status:
    post:
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              properties:
                without_null:
                  type: string
                  nullable: true
                  enum: ["active", "paused"]
                with_null:
                  type: string
                  nullable: true
                  enum: ["active", "paused", null]
      responses:
        "200": { description: ok }
`
		v, err := openapivalidator.NewBuilder().FromYAML(spec).ServerRequestValidator()
		if err != nil {
			t.Fatalf("build validator: %v", err)
		}

		reqReject := httptest.NewRequest(http.MethodPost, "/status", strings.NewReader(`{"without_null": null}`))
		reqReject.Header.Set("Content-Type", "application/json")
		if _, err := v.Validate(reqReject); !errors.Is(err, openapivalidator.ErrKeywordMismatch) {
			t.Fatalf("nullable enum without null: expected ErrKeywordMismatch, got %v", err)
		} else {
			var se *openapivalidator.SchemaError
			if !errors.As(err, &se) || se.Keyword != "enum" {
				t.Fatalf("nullable enum without null: expected enum keyword mismatch, got %v", err)
			}
		}

		reqAccept := httptest.NewRequest(http.MethodPost, "/status", strings.NewReader(`{"without_null": "active", "with_null": null}`))
		reqAccept.Header.Set("Content-Type", "application/json")
		if _, err := v.Validate(reqAccept); err != nil {
			t.Fatalf("nullable enum with null in enum: expected nil, got %v", err)
		}
	})

	t.Run("format date rejects impossible calendar dates", func(t *testing.T) {
		sv := openapivalidator.NewSchemaValidator(openapivalidator.ValidateAsRequest)
		dateSchema := &openapivalidator.Schema{
			HasType: true,
			Types:   []string{"string"},
			Format:  "date",
		}
		for _, bad := range []string{"2025-02-30", "2025-02-29", "2025-04-31", "2025-13-01"} {
			err := sv.Validate(bad, dateSchema)
			if !errors.Is(err, openapivalidator.ErrFormatMismatch) {
				t.Fatalf("date %q: expected ErrFormatMismatch, got %v", bad, err)
			}
		}
		for _, good := range []string{"2024-02-29", "2025-02-28"} {
			if err := sv.Validate(good, dateSchema); err != nil {
				t.Fatalf("date %q: expected nil, got %v", good, err)
			}
		}

		dateTimeSchema := &openapivalidator.Schema{
			HasType: true,
			Types:   []string{"string"},
			Format:  "date-time",
		}
		if err := sv.Validate("2025-02-30T12:00:00Z", dateTimeSchema); !errors.Is(err, openapivalidator.ErrFormatMismatch) {
			t.Fatalf("date-time 2025-02-30T12:00:00Z: expected ErrFormatMismatch, got %v", err)
		}
	})

	t.Run("format byte rejects invalid base64 without panicking", func(t *testing.T) {
		sv := openapivalidator.NewSchemaValidator(openapivalidator.ValidateAsRequest)
		byteSchema := &openapivalidator.Schema{
			HasType: true,
			Types:   []string{"string"},
			Format:  "byte",
		}
		for _, bad := range []string{"!!!not-base64!!!", "not valid base64", "abc", "a=b=", "aGVsbG8=\n"} {
			err := sv.Validate(bad, byteSchema)
			if !errors.Is(err, openapivalidator.ErrFormatMismatch) {
				t.Fatalf("byte %q: expected ErrFormatMismatch, got %v", bad, err)
			}
		}
		for _, good := range []string{"", "aGVsbG8="} {
			if err := sv.Validate(good, byteSchema); err != nil {
				t.Fatalf("byte %q: expected nil, got %v", good, err)
			}
		}
	})
}
