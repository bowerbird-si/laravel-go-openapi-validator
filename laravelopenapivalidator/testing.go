package laravelopenapivalidator

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"go.laravel.com/webtest"

	openapibuilder "github.com/bowerbird-si/laravel-go-openapi-builder"
	openapivalidator "github.com/bowerbird-si/laravel-go-openapi-validator"
)

// AssertResponse asserts that a [*webtest.Response] returned by a Laravel for
// Go test client matches doc. It resolves the OpenAPI operation from
// res.Request's method and URL via [openapivalidator.NewPathFinder].
func AssertResponse(t testing.TB, doc *openapivalidator.Document, res *webtest.Response) {
	t.Helper()
	if doc == nil {
		t.Fatalf("laravelopenapivalidator.AssertResponse: document is nil")
	}
	if res == nil {
		t.Fatalf("laravelopenapivalidator.AssertResponse: response is nil")
	}
	if res.Request == nil || res.Request.URL == nil {
		t.Fatalf("laravelopenapivalidator.AssertResponse: response has no captured Request; use AssertOperationResponse to pass OperationAddress explicitly")
	}
	matches := openapivalidator.NewPathFinder(doc, res.Request.URL.String(), res.Request.Method).Search()
	if len(matches) == 0 {
		t.Fatalf("laravelopenapivalidator.AssertResponse: OpenAPI document has no operation matching %s %s", res.Request.Method, res.Request.URL.Path)
	}
	AssertOperationResponse(t, doc, matches[0], res)
}

// AssertOperationResponse asserts that res matches the OpenAPI response
// definition for addr in doc.
func AssertOperationResponse(t testing.TB, doc *openapivalidator.Document, addr openapivalidator.OperationAddress, res *webtest.Response) {
	t.Helper()
	if doc == nil {
		t.Fatalf("laravelopenapivalidator.AssertOperationResponse: document is nil")
	}
	if res == nil {
		t.Fatalf("laravelopenapivalidator.AssertOperationResponse: response is nil")
	}
	httpResp := &http.Response{
		StatusCode: res.Status,
		Header:     res.Header.Clone(),
		Body:       io.NopCloser(strings.NewReader(res.Body)),
	}
	AssertHTTPResponse(t, doc, addr, httpResp)
}

// AssertHTTPResponse asserts that resp matches the OpenAPI response definition
// for addr in doc.
func AssertHTTPResponse(t testing.TB, doc *openapivalidator.Document, addr openapivalidator.OperationAddress, resp *http.Response) {
	t.Helper()
	if doc == nil {
		t.Fatalf("laravelopenapivalidator.AssertHTTPResponse: document is nil")
	}
	if resp == nil {
		t.Fatalf("laravelopenapivalidator.AssertHTTPResponse: response is nil")
	}
	v := openapivalidator.NewResponseValidator(doc, openapivalidator.DefaultLimits(), nil)
	if err := v.Validate(addr, resp); err != nil {
		var ve *openapivalidator.ValidationError
		if errors.As(err, &ve) {
			t.Fatalf("OpenAPI response validation failed for %s (status %d): %s", addr, resp.StatusCode, ve.VerboseMessage())
		}
		t.Fatalf("OpenAPI response validation failed for %s (status %d): %v", addr, resp.StatusCode, err)
	}
}

// AssertBuilderResponse compiles doc (a [*openapibuilder.Document] from
// laravel-go-openapi-builder) and asserts that res matches the generated
// OpenAPI specification.
func AssertBuilderResponse(t testing.TB, doc *openapibuilder.Document, res *webtest.Response) {
	t.Helper()
	compiled, err := FromBuilderDocument(doc)
	if err != nil {
		t.Fatalf("laravelopenapivalidator.AssertBuilderResponse: compile builder document: %v", err)
	}
	AssertResponse(t, compiled, res)
}

// AssertBuilderOperationResponse compiles doc and asserts that res matches the
// explicit OpenAPI operation addr.
func AssertBuilderOperationResponse(t testing.TB, doc *openapibuilder.Document, addr openapivalidator.OperationAddress, res *webtest.Response) {
	t.Helper()
	compiled, err := FromBuilderDocument(doc)
	if err != nil {
		t.Fatalf("laravelopenapivalidator.AssertBuilderOperationResponse: compile builder document: %v", err)
	}
	AssertOperationResponse(t, compiled, addr, res)
}
