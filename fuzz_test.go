package openapivalidator_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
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

	f.Fuzz(func(_ *testing.T, data []byte) {
		_, _ = openapivalidator.NewBuilder().WithLimits(lim).FromYAMLBytes(data).Document()
	})
}

func FuzzLoadJSONDocument(f *testing.F) {
	f.Add([]byte(`{"openapi":"3.0.3","paths":{"/ping":{"get":{"responses":{"200":{"description":"ok"}}}}}}`))
	f.Add([]byte(`{"openapi":"3.1.0","paths":{}}`))
	f.Add([]byte(`[[[[[[[[[[[[[[[[`))

	lim := openapivalidator.DefaultLimits()
	lim.MaxDocumentBytes = 64 << 10

	f.Fuzz(func(_ *testing.T, data []byte) {
		_, _ = openapivalidator.NewBuilder().WithLimits(lim).FromJSONBytes(data).Document()
	})
}

func FuzzValidateJSONRequest(f *testing.F) {
	f.Add([]byte(`{"name":"Ada","count":1}`), "limit=10&filter[minAge]=2")
	f.Add([]byte(`{"name":123}`), "tags=a,b,c")
	f.Add([]byte(`not-json`), "a[b][c][d]=1")
	f.Add([]byte(`null`), "")

	v, err := openapivalidator.NewBuilder().FromYAML(sampleYAMLSpec).ServerRequestValidator()
	if err != nil {
		f.Fatal(err)
	}

	f.Fuzz(func(_ *testing.T, body []byte, rawQuery string) {
		req := httptest.NewRequest(http.MethodPost, "/v1/pets", bytes.NewReader(body))
		req.URL.RawQuery = rawQuery
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer fuzz-token")
		_, _ = v.Validate(req)
	})
}

func FuzzValidateMultipartRequest(f *testing.F) {
	f.Add("multipart/form-data; boundary=abc", []byte("--abc\r\nContent-Disposition: form-data; name=\"meta\"\r\nContent-Type: application/json\r\n\r\n{\"label\":\"x\"}\r\n--abc--\r\n"))
	f.Add("multipart/form-data; boundary=xyz", []byte("corrupt"))

	lim := openapivalidator.DefaultLimits()
	lim.MaxBodyBytes = 64 << 10
	lim.MaxMultipartParts = 16
	v, err := openapivalidator.NewBuilder().FromYAML(sampleYAMLSpec).WithLimits(lim).ServerRequestValidator()
	if err != nil {
		f.Fatal(err)
	}

	f.Fuzz(func(_ *testing.T, contentType string, body []byte) {
		req := httptest.NewRequest(http.MethodPost, "/v1/pets/upload", bytes.NewReader(body))
		req.Header.Set("Content-Type", contentType)
		_, _ = v.Validate(req)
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
