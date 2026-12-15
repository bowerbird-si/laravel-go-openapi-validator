package openapivalidator_test

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	openapivalidator "github.com/bowerbird-si/laravel-go-openapi-validator"
)

func FuzzLoadYAMLDocument(f *testing.F) {
	f.Add([]byte("openapi: '3.0.3'\npaths:\n  /ping:\n    get:\n      responses:\n        '200':\n          description: ok\n"))
	f.Add([]byte("openapi: '3.1.0'\ncomponents:\n  schemas:\n    A:\n      $ref: '#/components/schemas/A'\npaths: {}\n"))
	f.Add([]byte("x: &a [1, 2]\ny: [*a, *a]\n"))
	f.Add([]byte("{"))

	lim := openapivalidator.DefaultLimits()
	lim.MaxDocumentBytes = 64 << 10
	lim.MaxYAMLNodes = 5000

	f.Fuzz(func(t *testing.T, data []byte) {
		_, err := openapivalidator.NewBuilder().WithLimits(lim).FromYAMLBytes(data).Document()
		if int64(len(data)) > lim.MaxDocumentBytes && !errors.Is(err, openapivalidator.ErrLimitExceeded) {
			t.Fatalf("oversized YAML (%d > %d) must fail with ErrLimitExceeded, got %v", len(data), lim.MaxDocumentBytes, err)
		}
	})
}

func FuzzLoadJSONDocument(f *testing.F) {
	f.Add([]byte(`{"openapi":"3.0.3","paths":{"/ping":{"get":{"responses":{"200":{"description":"ok"}}}}}}`))
	f.Add([]byte(`{"openapi":"3.1.0","paths":{}}`))
	f.Add([]byte(`[[[[[[[[[[[[[[[[`))

	lim := openapivalidator.DefaultLimits()
	lim.MaxDocumentBytes = 64 << 10

	f.Fuzz(func(t *testing.T, data []byte) {
		_, err := openapivalidator.NewBuilder().WithLimits(lim).FromJSONBytes(data).Document()
		if int64(len(data)) > lim.MaxDocumentBytes && !errors.Is(err, openapivalidator.ErrLimitExceeded) {
			t.Fatalf("oversized JSON (%d > %d) must fail with ErrLimitExceeded, got %v", len(data), lim.MaxDocumentBytes, err)
		}
	})
}

func FuzzValidateJSONRequest(f *testing.F) {
	f.Add([]byte(`{"name":"Ada","count":1}`), "limit=10&filter[minAge]=2")
	f.Add([]byte(`{"name":123}`), "tags=a,b,c")
	f.Add([]byte(`not-json`), "a[b][c][d]=1")
	f.Add([]byte(`null`), "")

	lim := openapivalidator.DefaultLimits()
	lim.MaxBodyBytes = 64 << 10
	v, err := openapivalidator.NewBuilder().FromYAML(sampleYAMLSpec).WithLimits(lim).ServerRequestValidator()
	if err != nil {
		f.Fatal(err)
	}

	f.Fuzz(func(t *testing.T, body []byte, rawQuery string) {
		// Exercise query validation independently on GET (no body gate).
		getReq := httptest.NewRequest(http.MethodGet, "/v1/pets", nil)
		getReq.URL.RawQuery = rawQuery
		_, _ = v.Validate(getReq)

		// Exercise JSON body validation on POST.
		postReq := httptest.NewRequest(http.MethodPost, "/v1/pets", bytes.NewReader(body))
		postReq.URL.RawQuery = rawQuery
		postReq.Header.Set("Content-Type", "application/json")
		postReq.Header.Set("Authorization", "Bearer fuzz-token")
		_, err := v.Validate(postReq)
		if int64(len(body)) > lim.MaxBodyBytes && !errors.Is(err, openapivalidator.ErrLimitExceeded) {
			t.Fatalf("oversized JSON body must fail with ErrLimitExceeded, got %v", err)
		}
	})
}

func FuzzValidateSecurityCookiesAndAPIKeys(f *testing.F) {
	f.Add("Bearer valid-token", "k-1", "session=abc", "api_key=k-1")
	f.Add("Basic dGVzdDpzZWNyZXQ=", "", "session", "api_key[0]=x")
	f.Add("Bearer ", " ", "session=", "api_key=a&api_key=b")
	f.Add("Basic notbase64", "SYNTHETIC_FUZZ_SECRET", "session=SYNTHETIC_FUZZ_SECRET", "api_key=%ZZ")

	spec := `
openapi: "3.0.3"
components:
  securitySchemes:
    bearerAuth: { type: http, scheme: bearer }
    basicAuth:  { type: http, scheme: basic }
    hdrKey:     { type: apiKey, in: header, name: X-Api-Key }
    ckKey:      { type: apiKey, in: cookie, name: session }
    qryKey:     { type: apiKey, in: query, name: api_key }
paths:
  /bearer:
    get:
      security: [{ bearerAuth: [] }]
      responses: { "200": { description: ok } }
  /basic:
    get:
      security: [{ basicAuth: [] }]
      responses: { "200": { description: ok } }
  /hdr:
    get:
      security: [{ hdrKey: [] }]
      parameters:
        - name: X-Api-Key
          in: header
          schema: { type: integer }
      responses: { "200": { description: ok } }
  /ck:
    get:
      security: [{ ckKey: [] }]
      parameters:
        - name: session
          in: cookie
          schema: { type: integer }
      responses: { "200": { description: ok } }
  /qry:
    get:
      security: [{ qryKey: [] }]
      responses: { "200": { description: ok } }
`
	v, err := openapivalidator.NewBuilder().FromYAML(spec).ServerRequestValidator()
	if err != nil {
		f.Fatal(err)
	}
	const secretMarker = "SYNTHETIC_FUZZ_SECRET"

	f.Fuzz(func(t *testing.T, authHdr, apiKeyHdr, cookieHdr, rawQuery string) {
		checkNoSecret := func(err error) {
			if err != nil && strings.Contains(err.Error(), secretMarker) {
				t.Fatalf("error leaked secret marker: %s", err.Error())
			}
		}

		r1 := httptest.NewRequest(http.MethodGet, "/bearer", nil)
		if authHdr != "" {
			r1.Header.Set("Authorization", authHdr)
		}
		_, err1 := v.Validate(r1)
		if !strings.HasPrefix(authHdr, "Bearer ") || len(authHdr) == len("Bearer ") {
			if err1 == nil {
				t.Fatalf("invalid Bearer header %q must not validate", authHdr)
			}
		}
		checkNoSecret(err1)

		r2 := httptest.NewRequest(http.MethodGet, "/basic", nil)
		if authHdr != "" {
			r2.Header.Set("Authorization", authHdr)
		}
		_, err2 := v.Validate(r2)
		if !strings.HasPrefix(authHdr, "Basic ") || len(authHdr) == len("Basic ") {
			if err2 == nil {
				t.Fatalf("invalid Basic header %q must not validate", authHdr)
			}
		}
		checkNoSecret(err2)

		r3 := httptest.NewRequest(http.MethodGet, "/hdr", nil)
		if apiKeyHdr != "" {
			r3.Header.Set("X-Api-Key", apiKeyHdr)
		}
		_, err3 := v.Validate(r3)
		checkNoSecret(err3)

		r4 := httptest.NewRequest(http.MethodGet, "/ck", nil)
		if cookieHdr != "" {
			r4.Header.Set("Cookie", cookieHdr)
		}
		_, err4 := v.Validate(r4)
		checkNoSecret(err4)

		r5 := httptest.NewRequest(http.MethodGet, "/qry", nil)
		r5.URL.RawQuery = rawQuery
		_, err5 := v.Validate(r5)
		if rawQuery == "" && err5 == nil {
			t.Fatal("missing query api_key must not validate")
		}
		checkNoSecret(err5)
	})
}

func FuzzValidateFormUrlencodedBody(f *testing.F) {
	f.Add("name=Ada&count=3")
	f.Add("name=Ada&tags[0]=a&tags[1]=b")
	f.Add("bad=%ZZ")
	f.Add(strings.Repeat("a=1&", 200))

	spec := `
openapi: "3.0.3"
paths:
  /form:
    post:
      requestBody:
        required: true
        content:
          application/x-www-form-urlencoded:
            schema:
              type: object
              required: [name]
              properties:
                name: { type: string, minLength: 1 }
                count: { type: integer }
                tags:
                  type: array
                  items: { type: string }
      responses: { "200": { description: ok } }
`
	lim := openapivalidator.DefaultLimits()
	lim.MaxBodyBytes = 16 << 10
	lim.MaxQueryParams = 64
	v, err := openapivalidator.NewBuilder().FromYAML(spec).WithLimits(lim).ServerRequestValidator()
	if err != nil {
		f.Fatal(err)
	}

	f.Fuzz(func(t *testing.T, body string) {
		req := httptest.NewRequest(http.MethodPost, "/form", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		_, err := v.Validate(req)
		if int64(len(body)) > lim.MaxBodyBytes && !errors.Is(err, openapivalidator.ErrLimitExceeded) {
			t.Fatalf("oversized form body must return ErrLimitExceeded, got %v", err)
		}
	})
}

func FuzzValidateMultipartRequest(f *testing.F) {
	f.Add("multipart/form-data; boundary=abc", []byte("--abc\r\nContent-Disposition: form-data; name=\"meta\"\r\nContent-Type: application/json\r\n\r\n{\"label\":\"x\"}\r\n--abc--\r\n"))
	f.Add("multipart/form-data; boundary=xyz", []byte("corrupt"))
	f.Add("multipart/form-data; boundary=abc", []byte(""))

	lim := openapivalidator.DefaultLimits()
	lim.MaxBodyBytes = 64 << 10
	lim.MaxMultipartParts = 16
	v, err := openapivalidator.NewBuilder().FromYAML(sampleYAMLSpec).WithLimits(lim).ServerRequestValidator()
	if err != nil {
		f.Fatal(err)
	}

	f.Fuzz(func(t *testing.T, contentType string, body []byte) {
		req := httptest.NewRequest(http.MethodPost, "/v1/pets/upload", bytes.NewReader(body))
		req.Header.Set("Content-Type", contentType)
		_, err := v.Validate(req)
		if int64(len(body)) > lim.MaxBodyBytes && !errors.Is(err, openapivalidator.ErrLimitExceeded) {
			t.Fatalf("oversized multipart body must return ErrLimitExceeded, got %v", err)
		}
	})
}

func FuzzValidateParsedMultipartForm(f *testing.F) {
	f.Add("title", "hello", int64(16))
	f.Add("count", "not-an-int", int64(1024*1024))
	f.Add("", "", int64(-1))

	spec := `
openapi: "3.0.3"
paths:
  /upload:
    post:
      requestBody:
        required: true
        content:
          multipart/form-data:
            schema:
              type: object
              required: [title]
              properties:
                title: { type: string, minLength: 1 }
                count: { type: integer }
                avatar: { type: string, format: binary }
      responses: { "200": { description: ok } }
`
	lim := openapivalidator.DefaultLimits()
	lim.MaxBodyBytes = 4096
	v, err := openapivalidator.NewBuilder().FromYAML(spec).WithLimits(lim).ServerRequestValidator()
	if err != nil {
		f.Fatal(err)
	}

	f.Fuzz(func(t *testing.T, fieldName, fieldVal string, fileSize int64) {
		req := httptest.NewRequest(http.MethodPost, "/upload", nil)
		req.Header.Set("Content-Type", "multipart/form-data; boundary=abc")
		req.MultipartForm = &multipart.Form{
			Value: map[string][]string{fieldName: {fieldVal}},
			File: map[string][]*multipart.FileHeader{
				"avatar": {{Filename: "f.bin", Size: fileSize}},
			},
		}
		_, err := v.Validate(req)
		if (fileSize < 0 || fileSize > lim.MaxBodyBytes) && !errors.Is(err, openapivalidator.ErrLimitExceeded) {
			t.Fatalf("invalid/oversized fileSize=%d must return ErrLimitExceeded, got %v", fileSize, err)
		}
	})
}

func FuzzValidateResponse(f *testing.F) {
	f.Add(200, "application/json", "10", []byte(`[{"id":1,"name":"Fido"}]`))
	f.Add(404, "application/json", "", []byte(`{"error":"missing"}`))
	f.Add(500, "text/plain", "bad", []byte(`oops`))

	v, err := openapivalidator.NewBuilder().FromYAML(sampleYAMLSpec).ResponseValidator()
	if err != nil {
		f.Fatal(err)
	}
	addr := openapivalidator.NewOperationAddress("/pets", "get")

	f.Fuzz(func(_ *testing.T, status int, ct, headerVal string, body []byte) {
		hdr := make(http.Header)
		if ct != "" {
			hdr.Set("Content-Type", ct)
		}
		if headerVal != "" {
			hdr.Set("X-Total-Count", headerVal)
		}
		resp := &http.Response{
			StatusCode: status,
			Header:     hdr,
			Body:       io.NopCloser(bytes.NewReader(body)),
		}
		_ = v.Validate(addr, resp)
	})
}

func FuzzFormatValidators(f *testing.F) {
	f.Add("2026-12-15T12:00:00Z")
	f.Add("user@example.test")
	f.Add("550e8400-e29b-41d4-a716-446655440000")
	f.Add("dGVzdA==")
	f.Add("https://example.test/a/b?c=1")
	f.Add("192.0.2.1")
	f.Add("2001:db8::1")

	reg := openapivalidator.NewFormatRegistry()
	formats := []string{"byte", "date", "date-time", "email", "hostname", "uri", "uuid", "ipv4", "ipv6"}

	f.Fuzz(func(_ *testing.T, s string) {
		for _, format := range formats {
			if fn := reg.Get("string", format); fn != nil {
				_ = fn(s)
			}
		}
	})
}

func FuzzFileRefPolicy(f *testing.F) {
	f.Add("http://example.test/evil.yaml#/A")
	f.Add("https://example.test/evil.yaml#/A")
	f.Add("file:///etc/passwd")
	f.Add("../secret.yaml#/A")
	f.Add("//example.test/a.yaml")
	f.Add("./local.yaml#/A")

	dir := f.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "local.yaml"), []byte("A:\n  type: string\n"), 0o600); err != nil {
		f.Fatal(err)
	}

	f.Fuzz(func(t *testing.T, ref string) {
		if strings.ContainsAny(ref, "\r\n'\"") {
			return
		}
		spec := "openapi: '3.0.3'\npaths:\n  /x:\n    get:\n      responses:\n        '200':\n          description: ok\n          content:\n            application/json:\n              schema:\n                $ref: '" + ref + "'\n"
		_, err := openapivalidator.NewBuilder().WithAllowedRefDir(dir).FromYAML(spec).Document()
		if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") || strings.HasPrefix(ref, "file://") || strings.HasPrefix(ref, "//") || strings.HasPrefix(ref, "../") {
			if !errors.Is(err, openapivalidator.ErrInvalidSchema) {
				t.Fatalf("disallowed ref %q must fail with ErrInvalidSchema, got %v", ref, err)
			}
		}
		if err != nil && strings.Contains(err.Error(), dir) {
			t.Fatalf("ref policy error leaked AllowedRefDir %q: %s", dir, err.Error())
		}
	})
}

func FuzzParsePathParams(f *testing.F) {
	f.Add("/users/{id}/posts/{postId}", "/users/42/posts/hello")
	f.Add("/users/{id", "/users/42")
	f.Add("/users/{}/x", "/users/1/x")

	f.Fuzz(func(_ *testing.T, tmpl, concrete string) {
		addr := openapivalidator.NewOperationAddress(tmpl, "get")
		_, _ = addr.ParseParams(concrete)
		_ = openapivalidator.IsPathMatchesSpec(tmpl, concrete)
	})
}
