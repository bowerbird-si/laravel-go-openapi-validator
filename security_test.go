package openapivalidator_test

import (
	"bytes"
	"errors"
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
