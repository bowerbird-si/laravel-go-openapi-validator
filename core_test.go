package openapivalidator_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	openapivalidator "github.com/bowerbird-si/laravel-go-openapi-validator"
)

const sampleYAMLSpec = `
openapi: "3.0.3"
info:
  title: Synthetic Pet Store
  version: "1.0.0"
servers:
  - url: https://api.example.test/v1
security:
  - bearerAuth: []
components:
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
    basicAuth:
      type: http
      scheme: basic
    apiKeyHeader:
      type: apiKey
      in: header
      name: X-API-Key
    apiKeyQuery:
      type: apiKey
      in: query
      name: api_key
    apiKeyCookie:
      type: apiKey
      in: cookie
      name: session_key
  schemas:
    Pet:
      type: object
      required:
        - id
        - name
        - secret
      properties:
        id:
          type: integer
          readOnly: true
        name:
          type: string
          minLength: 2
          maxLength: 50
        secret:
          type: string
          writeOnly: true
        tags:
          type: array
          uniqueItems: true
          items:
            type: string
        email:
          type: string
          format: email
          nullable: true
paths:
  /pets:
    get:
      security: []
      parameters:
        - name: limit
          in: query
          required: true
          schema:
            type: integer
            minimum: 1
            maximum: 100
        - name: tags
          in: query
          style: form
          explode: false
          schema:
            type: array
            items:
              type: string
        - name: filter
          in: query
          style: deepObject
          explode: true
          schema:
            type: object
            properties:
              minAge:
                type: integer
              active:
                type: boolean
        - name: X-Request-Trace
          in: header
          required: true
          schema:
            type: string
            format: uuid
        - name: theme
          in: cookie
          required: false
          schema:
            type: string
            enum: [light, dark]
      responses:
        "200":
          description: OK
          headers:
            X-Total-Count:
              required: true
              schema:
                type: integer
          content:
            application/json:
              schema:
                type: array
                items:
                  $ref: "#/components/schemas/Pet"
        "4XX":
          description: Client error
          content:
            application/json:
              schema:
                type: object
                required: [error]
                properties:
                  error:
                    type: string
        default:
          description: Fallback
          content:
            text/plain:
              schema:
                type: string
    post:
      security:
        - bearerAuth: []
        - apiKeyHeader: []
          apiKeyQuery: []
      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: "#/components/schemas/Pet"
      callbacks:
        onPetCreated:
          "{$request.body#/callbackUrl}":
            post:
              parameters:
                - name: X-Hook-Id
                  in: header
                  required: true
                  schema:
                    type: string
              requestBody:
                content:
                  application/json:
                    schema:
                      type: object
                      required: [event]
                      properties:
                        event:
                          type: string
              responses:
                "200":
                  description: Ack
                  content:
                    application/json:
                      schema:
                        type: object
                        required: [ok]
                        properties:
                          ok:
                            type: boolean
      responses:
        "201":
          description: Created
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/Pet"
  /pets/featured:
    get:
      security: []
      responses:
        "200":
          description: Featured
  /pets/{petId}:
    parameters:
      - name: petId
        in: path
        required: true
        schema:
          type: integer
          minimum: 1
    get:
      security:
        - basicAuth: []
      responses:
        "200":
          description: Single pet
  /pets/by-labels/{labels}:
    get:
      security: []
      parameters:
        - name: labels
          in: path
          required: true
          style: label
          explode: false
          schema:
            type: array
            items:
              type: string
      responses:
        "200":
          description: By labels
  /pets/by-matrix/{ids}:
    get:
      security: []
      parameters:
        - name: ids
          in: path
          required: true
          style: matrix
          explode: true
          schema:
            type: array
            items:
              type: integer
      responses:
        "200":
          description: By matrix
  /pets/form:
    post:
      security: []
      requestBody:
        required: true
        content:
          application/x-www-form-urlencoded:
            schema:
              type: object
              required: [name, active]
              properties:
                name:
                  type: string
                count:
                  type: integer
                active:
                  type: boolean
                phones:
                  type: array
                  items:
                    type: string
      responses:
        "204":
          description: No Content
  /pets/upload:
    post:
      security: []
      requestBody:
        required: true
        content:
          multipart/form-data:
            schema:
              type: object
              required: [meta, avatar]
              properties:
                meta:
                  type: object
                  required: [label]
                  properties:
                    label:
                      type: string
                avatar:
                  type: string
                  format: binary
            encoding:
              avatar:
                contentType: image/png, image/jpeg
                headers:
                  X-Checksum:
                    schema:
                      type: string
                      minLength: 4
      responses:
        "200":
          description: Uploaded
`

func TestServerRequestValidationCoreFlows(t *testing.T) {
	v, err := openapivalidator.NewBuilder().FromYAML(sampleYAMLSpec).ServerRequestValidator()
	if err != nil {
		t.Fatalf("build validator: %v", err)
	}

	// Valid GET /v1/pets with query, deepObject, header, cookie.
	req := httptest.NewRequest(http.MethodGet, "https://api.example.test/v1/pets?limit=10&tags=a,b&filter[minAge]=3&filter[active]=true", nil)
	req.Header.Set("X-Request-Trace", "550e8400-e29b-41d4-a716-446655440000")
	req.Header.Set("Cookie", "theme=dark")
	addr, err := v.Validate(req)
	if err != nil {
		t.Fatalf("expected valid GET /v1/pets, got: %v", err)
	}
	if addr.Path != "/pets" || addr.Method != "get" {
		t.Fatalf("unexpected matched address: %+v", addr)
	}

	// Static path prioritization: /v1/pets/featured matches /pets/featured over /pets/{petId}.
	reqFeatured := httptest.NewRequest(http.MethodGet, "/v1/pets/featured", nil)
	addrFeatured, err := v.Validate(reqFeatured)
	if err != nil {
		t.Fatalf("expected valid /v1/pets/featured, got: %v", err)
	}
	if addrFeatured.Path != "/pets/featured" {
		t.Fatalf("expected static path /pets/featured, got %s", addrFeatured.Path)
	}

	// Missing required query param.
	reqMissing := httptest.NewRequest(http.MethodGet, "/v1/pets", nil)
	reqMissing.Header.Set("X-Request-Trace", "550e8400-e29b-41d4-a716-446655440000")
	_, err = v.Validate(reqMissing)
	if !errors.Is(err, openapivalidator.ErrInvalidQueryArgs) {
		t.Fatalf("expected ErrInvalidQueryArgs, got %v", err)
	}

	// Invalid header UUID format.
	reqBadHeader := httptest.NewRequest(http.MethodGet, "/v1/pets?limit=5", nil)
	reqBadHeader.Header.Set("X-Request-Trace", "not-a-uuid")
	_, err = v.Validate(reqBadHeader)
	if !errors.Is(err, openapivalidator.ErrInvalidHeaders) || !errors.Is(err, openapivalidator.ErrFormatMismatch) {
		t.Fatalf("expected ErrInvalidHeaders wrapping ErrFormatMismatch, got %v", err)
	}

	// Invalid cookie enum value.
	reqBadCookie := httptest.NewRequest(http.MethodGet, "/v1/pets?limit=5", nil)
	reqBadCookie.Header.Set("X-Request-Trace", "550e8400-e29b-41d4-a716-446655440000")
	reqBadCookie.Header.Set("Cookie", "theme=neon")
	_, err = v.Validate(reqBadCookie)
	if !errors.Is(err, openapivalidator.ErrInvalidCookies) || !errors.Is(err, openapivalidator.ErrKeywordMismatch) {
		t.Fatalf("expected ErrInvalidCookies, got %v", err)
	}

	// POST with readOnly omitted (valid for request) + writeOnly present + Bearer security + body restoration.
	bodyPayload := `{"name":"Milo","secret":"synthetic-secret","tags":["friendly","calm"],"email":null}`
	reqPost := httptest.NewRequest(http.MethodPost, "/v1/pets", strings.NewReader(bodyPayload))
	reqPost.Header.Set("Content-Type", "application/json; charset=utf-8")
	reqPost.Header.Set("Authorization", "Bearer synthetic-token-123")
	if _, err := v.Validate(reqPost); err != nil {
		t.Fatalf("expected valid POST /v1/pets, got: %v", err)
	}
	restored, err := io.ReadAll(reqPost.Body)
	if err != nil || string(restored) != bodyPayload {
		t.Fatalf("expected request body to be restored, got %q (err=%v)", string(restored), err)
	}

	// AND security alternative: apiKeyHeader + apiKeyQuery.
	reqPostAPIKey := httptest.NewRequest(http.MethodPost, "/v1/pets?api_key=synth-key", strings.NewReader(bodyPayload))
	reqPostAPIKey.Header.Set("Content-Type", "application/json")
	reqPostAPIKey.Header.Set("X-API-Key", "synth-header-key")
	if _, err := v.Validate(reqPostAPIKey); err != nil {
		t.Fatalf("expected valid AND security POST /v1/pets, got: %v", err)
	}

	// Missing second half of AND security fails with ErrInvalidSecurity.
	reqPostHalfAuth := httptest.NewRequest(http.MethodPost, "/v1/pets", strings.NewReader(bodyPayload))
	reqPostHalfAuth.Header.Set("Content-Type", "application/json")
	reqPostHalfAuth.Header.Set("X-API-Key", "synth-header-key")
	if _, err := v.Validate(reqPostHalfAuth); !errors.Is(err, openapivalidator.ErrInvalidSecurity) {
		t.Fatalf("expected ErrInvalidSecurity, got %v", err)
	}

	// Path styles: label and matrix.
	reqLabel := httptest.NewRequest(http.MethodGet, "/v1/pets/by-labels/.a,b,c", nil)
	if _, err := v.Validate(reqLabel); err != nil {
		t.Fatalf("expected valid label path param, got: %v", err)
	}
	reqBadLabel := httptest.NewRequest(http.MethodGet, "/v1/pets/by-labels/a,b", nil)
	if _, err := v.Validate(reqBadLabel); !errors.Is(err, openapivalidator.ErrInvalidPath) {
		t.Fatalf("expected ErrInvalidPath for missing label dot, got: %v", err)
	}

	reqMatrix := httptest.NewRequest(http.MethodGet, "/v1/pets/by-matrix/;ids=1;ids=2", nil)
	if _, err := v.Validate(reqMatrix); err != nil {
		t.Fatalf("expected valid matrix path param, got: %v", err)
	}

	// Unknown route returns ErrNoOperation (and ErrNoPath).
	reqUnknown := httptest.NewRequest(http.MethodDelete, "/v1/unknown", nil)
	_, err = v.Validate(reqUnknown)
	if !errors.Is(err, openapivalidator.ErrNoOperation) || !errors.Is(err, openapivalidator.ErrNoPath) {
		t.Fatalf("expected ErrNoOperation / ErrNoPath, got %v", err)
	}
}

func TestFormAndMultipartValidation(t *testing.T) {
	v, err := openapivalidator.NewBuilder().FromYAML(sampleYAMLSpec).ServerRequestValidator()
	if err != nil {
		t.Fatalf("build validator: %v", err)
	}

	// Form-urlencoded valid.
	formBody := "name=Luna&count=3&active=true&phones%5B0%5D=111&phones%5B%5D=222"
	reqForm := httptest.NewRequest(http.MethodPost, "/v1/pets/form", strings.NewReader(formBody))
	reqForm.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	if _, err := v.Validate(reqForm); err != nil {
		t.Fatalf("expected valid form body, got: %v", err)
	}

	// Form-urlencoded invalid integer (hex rejected like PHP).
	badForm := httptest.NewRequest(http.MethodPost, "/v1/pets/form", strings.NewReader("name=Luna&count=0x10&active=true"))
	badForm.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if _, err := v.Validate(badForm); !errors.Is(err, openapivalidator.ErrInvalidBody) {
		t.Fatalf("expected ErrInvalidBody for hex int, got: %v", err)
	}

	// Multipart valid with JSON part + binary part + encoding contentType + encoding header.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	hMeta := make(textproto.MIMEHeader)
	hMeta.Set("Content-Disposition", `form-data; name="meta"`)
	hMeta.Set("Content-Type", "application/json")
	pw, _ := mw.CreatePart(hMeta)
	_, _ = pw.Write([]byte(`{"label":"portrait"}`))

	hAvatar := make(textproto.MIMEHeader)
	hAvatar.Set("Content-Disposition", `form-data; name="avatar"; filename="pet.png"`)
	hAvatar.Set("Content-Type", "image/png")
	hAvatar.Set("X-Checksum", "abcd1234")
	pw2, _ := mw.CreatePart(hAvatar)
	_, _ = pw2.Write([]byte("PNGDATA"))
	_ = mw.Close()

	reqMP := httptest.NewRequest(http.MethodPost, "/v1/pets/upload", bytes.NewReader(buf.Bytes()))
	reqMP.Header.Set("Content-Type", mw.FormDataContentType())
	if _, err := v.Validate(reqMP); err != nil {
		t.Fatalf("expected valid multipart body, got: %v", err)
	}

	// Multipart invalid part Content-Type (text/plain instead of image/png or image/jpeg).
	var badBuf bytes.Buffer
	mw2 := multipart.NewWriter(&badBuf)
	p1, _ := mw2.CreatePart(hMeta)
	_, _ = p1.Write([]byte(`{"label":"portrait"}`))
	hBadAvatar := make(textproto.MIMEHeader)
	hBadAvatar.Set("Content-Disposition", `form-data; name="avatar"`)
	hBadAvatar.Set("Content-Type", "text/plain")
	hBadAvatar.Set("X-Checksum", "abcd1234")
	p2, _ := mw2.CreatePart(hBadAvatar)
	_, _ = p2.Write([]byte("not-an-image"))
	_ = mw2.Close()

	reqBadMP := httptest.NewRequest(http.MethodPost, "/v1/pets/upload", bytes.NewReader(badBuf.Bytes()))
	reqBadMP.Header.Set("Content-Type", mw2.FormDataContentType())
	if _, err := v.Validate(reqBadMP); !errors.Is(err, openapivalidator.ErrInvalidBody) {
		t.Fatalf("expected ErrInvalidBody for bad multipart contentType, got: %v", err)
	}
}

func TestResponseAndCallbackValidationAndBreadcrumbs(t *testing.T) {
	builder := openapivalidator.NewBuilder().FromYAML(sampleYAMLSpec)
	respVal, err := builder.ResponseValidator()
	if err != nil {
		t.Fatalf("build response validator: %v", err)
	}

	op := openapivalidator.NewOperationAddress("/pets", "get")

	// Valid 200 response (writeOnly "secret" omitted in response, readOnly "id" present).
	respOK := &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type":  []string{"application/json"},
			"X-Total-Count": []string{"1"},
		},
		Body: io.NopCloser(strings.NewReader(`[{"id":1,"name":"Milo","tags":["a","b"]}]`)),
	}
	if err := respVal.Validate(op, respOK); err != nil {
		t.Fatalf("expected valid 200 response, got: %v", err)
	}

	// Nested schema mismatch reports exact JSON Pointer and arrow path.
	respBadItem := &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type":  []string{"application/json"},
			"X-Total-Count": []string{"1"},
		},
		Body: io.NopCloser(strings.NewReader(`[{"id":1,"name":"Milo","email":"not-an-email"}]`)),
	}
	err = respVal.Validate(op, respBadItem)
	if !errors.Is(err, openapivalidator.ErrInvalidBody) || !errors.Is(err, openapivalidator.ErrFormatMismatch) {
		t.Fatalf("expected ErrInvalidBody/ErrFormatMismatch, got: %v", err)
	}
	var ve *openapivalidator.ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("expected *ValidationError, got %T", err)
	}
	if got := ve.Pointer(); got != "/0/email" {
		t.Fatalf("expected pointer /0/email, got %q", got)
	}
	if !strings.Contains(ve.VerboseMessage(), "0->email") {
		t.Fatalf("expected verbose message to contain 0->email, got %q", ve.VerboseMessage())
	}

	// Range status code (4XX -> 422) and default status code (503).
	resp422 := &http.Response{
		StatusCode: http.StatusUnprocessableEntity,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"error":"bad input"}`)),
	}
	if err := respVal.Validate(op, resp422); err != nil {
		t.Fatalf("expected 4XX match for 422, got: %v", err)
	}
	resp503 := &http.Response{
		StatusCode: http.StatusServiceUnavailable,
		Header:     http.Header{"Content-Type": []string{"text/plain"}},
		Body:       io.NopCloser(strings.NewReader("unavailable")),
	}
	if err := respVal.Validate(op, resp503); err != nil {
		t.Fatalf("expected default match for 503, got: %v", err)
	}

	// Callback request & response validation.
	cbReqVal, err := builder.CallbackRequestValidator()
	if err != nil {
		t.Fatalf("callback req validator: %v", err)
	}
	cbRespVal, err := builder.CallbackResponseValidator()
	if err != nil {
		t.Fatalf("callback resp validator: %v", err)
	}
	cbAddr := openapivalidator.NewCallbackAddress("/pets", "post", "onPetCreated", "post")
	cbReq := httptest.NewRequest(http.MethodPost, "https://hook.example.test/cb", strings.NewReader(`{"event":"created"}`))
	cbReq.Header.Set("Content-Type", "application/json")
	cbReq.Header.Set("X-Hook-Id", "hook-1")
	if err := cbReqVal.Validate(cbAddr, cbReq); err != nil {
		t.Fatalf("expected valid callback request, got: %v", err)
	}
	cbResp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
	}
	if err := cbRespVal.Validate(cbAddr, cbResp); err != nil {
		t.Fatalf("expected valid callback response, got: %v", err)
	}
}

func TestOpenAPI31AndSchemaKeywordsAndFormats(t *testing.T) {
	spec := `
openapi: "3.1.0"
info:
  title: OAS 3.1 Test
  version: "1.0.0"
paths:
  /items:
    post:
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              required: [kind, score, website, payload]
              additionalProperties: false
              properties:
                kind:
                  const: "widget"
                score:
                  type: number
                  exclusiveMinimum: 0
                  exclusiveMaximum: 100
                  multipleOf: 0.5
                website:
                  type: ["string", "null"]
                  format: uri
                payload:
                  type: string
                  format: byte
                custom:
                  type: string
                  format: sku
                choice:
                  oneOf:
                    - type: integer
                    - type: string
      responses:
        "200":
          description: OK
`
	v, err := openapivalidator.NewBuilder().
		FromYAML(spec).
		WithFormat("string", "sku", func(val any) bool {
			s, ok := val.(string)
			return ok && strings.HasPrefix(s, "SKU-")
		}).
		ServerRequestValidator()
	if err != nil {
		t.Fatalf("build OAS 3.1 validator: %v", err)
	}

	okReq := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(`{
		"kind": "widget",
		"score": 12.5,
		"website": null,
		"payload": "U3dhZ2dlciByb2Nrcw==",
		"custom": "SKU-001",
		"choice": 7
	}`))
	okReq.Header.Set("Content-Type", "application/json")
	if _, err := v.Validate(okReq); err != nil {
		t.Fatalf("expected valid OAS 3.1 request, got: %v", err)
	}

	// Custom format failure.
	badSKU := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(`{
		"kind": "widget",
		"score": 12.5,
		"website": "https://example.test/p",
		"payload": "U3dhZ2dlciByb2Nrcw==",
		"custom": "BAD-001"
	}`))
	badSKU.Header.Set("Content-Type", "application/json")
	if _, err := v.Validate(badSKU); !errors.Is(err, openapivalidator.ErrFormatMismatch) {
		t.Fatalf("expected ErrFormatMismatch for bad sku, got: %v", err)
	}

	// exclusiveMinimum boundary (0 must fail when exclusiveMinimum: 0).
	badMin := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(`{
		"kind": "widget",
		"score": 0,
		"website": "https://example.test/p",
		"payload": "U3dhZ2dlciByb2Nrcw=="
	}`))
	badMin.Header.Set("Content-Type", "application/json")
	if _, err := v.Validate(badMin); !errors.Is(err, openapivalidator.ErrKeywordMismatch) {
		t.Fatalf("expected ErrKeywordMismatch for exclusiveMinimum, got: %v", err)
	}
}

func TestLocalFileRefAndCacheAndMiddleware(t *testing.T) {
	dir := t.TempDir()
	refFile := filepath.Join(dir, "schemas.yaml")
	mainFile := filepath.Join(dir, "api.yaml")

	if err := os.WriteFile(refFile, []byte(`
Item:
  type: object
  required: [title]
  properties:
    title:
      type: string
`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(mainFile, []byte(`
openapi: "3.0.3"
info:
  title: File Ref API
  version: "1.0.0"
paths:
  /items:
    post:
      requestBody:
        content:
          application/json:
            schema:
              $ref: "./schemas.yaml#/Item"
      responses:
        "200":
          description: OK
          content:
            application/json:
              schema:
                $ref: "./schemas.yaml#/Item"
`), 0o600); err != nil {
		t.Fatal(err)
	}

	cache := openapivalidator.NewMemoryCache()
	b1 := openapivalidator.NewBuilder().
		FromYAMLFile(mainFile).
		WithCache(cache, time.Minute).
		OverrideCacheKey("file-ref-api")
	doc1, err := b1.Document()
	if err != nil {
		t.Fatalf("build first document: %v", err)
	}
	mw, err := openapivalidator.NewBuilder().
		FromYAMLFile(mainFile).
		WithCache(cache, time.Minute).
		OverrideCacheKey("file-ref-api").
		Middleware()
	if err != nil {
		t.Fatalf("build middleware: %v", err)
	}
	doc2, err := openapivalidator.NewBuilder().
		FromYAMLFile(mainFile).
		WithCache(cache, time.Minute).
		OverrideCacheKey("file-ref-api").
		Document()
	if err != nil {
		t.Fatalf("build cached document: %v", err)
	}
	if doc1 != doc2 {
		t.Fatal("expected cache hit reusing identical *Document pointer under matching policy")
	}

	handler := mw.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(body)
	}))

	// Valid request & response.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(`{"title":"Book"}`))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// Invalid request returns 400.
	recBad := httptest.NewRecorder()
	reqBad := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(`{}`))
	reqBad.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", recBad.Code)
	}

	// Invalid response returns 500.
	badRespHandler := mw.Handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"wrong":123}`))
	}))
	recBadResp := httptest.NewRecorder()
	reqOK2 := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(`{"title":"Book"}`))
	reqOK2.Header.Set("Content-Type", "application/json")
	badRespHandler.ServeHTTP(recBadResp, reqOK2)
	if recBadResp.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 for invalid response, got %d", recBadResp.Code)
	}
}

func TestBuilderFromDocumentAndRoutedAndCallbacks(t *testing.T) {
	spec := `
openapi: "3.0.3"
info:
  title: Builder & Callback Test
  version: "1.0.0"
components:
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
paths:
  /orders/{id}:
    post:
      security:
        - bearerAuth: []
      parameters:
        - name: id
          in: path
          required: true
          schema:
            type: integer
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              required: [item]
              properties:
                item:
                  type: string
                  minLength: 2
      responses:
        "201":
          description: Created
          content:
            application/json:
              schema:
                type: object
                required: [orderId]
                properties:
                  orderId:
                    type: integer
      callbacks:
        onCreated:
          "{$request.body#/callbackUrl}":
            post:
              requestBody:
                required: true
                content:
                  application/json:
                    schema:
                      type: object
                      required: [event]
                      properties:
                        event:
                          type: string
                          minLength: 3
              responses:
                "200":
                  description: Ack
                  content:
                    application/json:
                      schema:
                        type: object
                        required: [ack]
                        properties:
                          ack:
                            type: boolean
`
	doc, err := openapivalidator.NewBuilder().FromYAML(spec).Document()
	if err != nil {
		t.Fatalf("load doc: %v", err)
	}

	// FromDocument wires validators without reparsing.
	srvVal, err := openapivalidator.NewBuilder().FromDocument(doc).ServerRequestValidator()
	if err != nil {
		t.Fatalf("FromDocument ServerRequestValidator: %v", err)
	}
	if srvVal.Document() != doc {
		t.Fatal("FromDocument did not preserve *Document")
	}
	reqOK := httptest.NewRequest(http.MethodPost, "/orders/42", strings.NewReader(`{"item":"book"}`))
	reqOK.Header.Set("Content-Type", "application/json")
	reqOK.Header.Set("Authorization", "Bearer tok")
	if _, err := srvVal.Validate(reqOK); err != nil {
		t.Fatalf("FromDocument valid request failed: %v", err)
	}
	reqBad := httptest.NewRequest(http.MethodPost, "/orders/42", strings.NewReader(`{"item":"x"}`))
	reqBad.Header.Set("Content-Type", "application/json")
	reqBad.Header.Set("Authorization", "Bearer tok")
	if _, err := srvVal.Validate(reqBad); !errors.Is(err, openapivalidator.ErrInvalidBody) {
		t.Fatalf("FromDocument expected ErrInvalidBody, got %v", err)
	}

	// RoutedRequestValidator accepts valid and rejects invalid path/body/security.
	routedVal, err := openapivalidator.NewBuilder().FromDocument(doc).RoutedRequestValidator()
	if err != nil {
		t.Fatal(err)
	}
	opAddr := openapivalidator.NewOperationAddress("/orders/{id}", "post")
	if err := routedVal.Validate(opAddr, reqOK); err != nil {
		t.Fatalf("routed valid request failed: %v", err)
	}
	reqBadPath := httptest.NewRequest(http.MethodPost, "/orders/not-an-int", strings.NewReader(`{"item":"book"}`))
	reqBadPath.Header.Set("Content-Type", "application/json")
	reqBadPath.Header.Set("Authorization", "Bearer tok")
	if err := routedVal.Validate(opAddr, reqBadPath); !errors.Is(err, openapivalidator.ErrInvalidPath) {
		t.Fatalf("routed invalid path expected ErrInvalidPath, got %v", err)
	}
	reqNoAuth := httptest.NewRequest(http.MethodPost, "/orders/42", strings.NewReader(`{"item":"book"}`))
	reqNoAuth.Header.Set("Content-Type", "application/json")
	if err := routedVal.Validate(opAddr, reqNoAuth); !errors.Is(err, openapivalidator.ErrInvalidSecurity) {
		t.Fatalf("routed missing auth expected ErrInvalidSecurity, got %v", err)
	}

	// CallbackRequestValidator and CallbackResponseValidator reject invalid bodies/statuses.
	cbReqVal, err := openapivalidator.NewBuilder().FromDocument(doc).CallbackRequestValidator()
	if err != nil {
		t.Fatal(err)
	}
	cbRespVal, err := openapivalidator.NewBuilder().FromDocument(doc).CallbackResponseValidator()
	if err != nil {
		t.Fatal(err)
	}
	cbAddr := openapivalidator.NewCallbackAddress("/orders/{id}", "post", "onCreated", "post")

	cbReqOK := httptest.NewRequest(http.MethodPost, "https://cb.example.test/hook", strings.NewReader(`{"event":"created"}`))
	cbReqOK.Header.Set("Content-Type", "application/json")
	if err := cbReqVal.Validate(cbAddr, cbReqOK); err != nil {
		t.Fatalf("valid callback request failed: %v", err)
	}
	cbReqBad := httptest.NewRequest(http.MethodPost, "https://cb.example.test/hook", strings.NewReader(`{"event":"no"}`))
	cbReqBad.Header.Set("Content-Type", "application/json")
	if err := cbReqVal.Validate(cbAddr, cbReqBad); !errors.Is(err, openapivalidator.ErrInvalidBody) {
		t.Fatalf("invalid callback request body expected ErrInvalidBody, got %v", err)
	}

	cbRespOK := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"ack":true}`)),
	}
	if err := cbRespVal.Validate(cbAddr, cbRespOK); err != nil {
		t.Fatalf("valid callback response failed: %v", err)
	}
	cbRespBadBody := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"ack":"yes"}`)),
	}
	if err := cbRespVal.Validate(cbAddr, cbRespBadBody); !errors.Is(err, openapivalidator.ErrInvalidBody) {
		t.Fatalf("invalid callback response body expected ErrInvalidBody, got %v", err)
	}
	cbRespBadStatus := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader("")),
	}
	if err := cbRespVal.Validate(cbAddr, cbRespBadStatus); !errors.Is(err, openapivalidator.ErrNoResponseCode) {
		t.Fatalf("unexpected callback response status expected ErrNoResponseCode, got %v", err)
	}
}

func TestRequestBodyRequiredOptionalAndMultipartEdgeCases(t *testing.T) {
	spec := `
openapi: "3.0.3"
paths:
  /optional:
    post:
      requestBody:
        required: false
        content:
          application/json:
            schema:
              type: object
              required: [name]
              properties:
                name:
                  type: string
      responses:
        "200":
          description: ok
  /required:
    post:
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
      responses:
        "200":
          description: ok
  /upload:
    post:
      requestBody:
        required: false
        content:
          multipart/form-data:
            schema:
              type: object
              required: [title, count]
              properties:
                title:
                  type: string
                  minLength: 2
                count:
                  type: integer
            encoding:
              title:
                contentType: text/plain
                headers:
                  X-Tag:
                    schema:
                      type: string
      responses:
        "200":
          description: ok
`
	v, err := openapivalidator.NewBuilder().FromYAML(spec).ServerRequestValidator()
	if err != nil {
		t.Fatal(err)
	}

	// Absent optional body with no Content-Type passes.
	reqOptAbsent := httptest.NewRequest(http.MethodPost, "/optional", nil)
	if _, err := v.Validate(reqOptAbsent); err != nil {
		t.Fatalf("optional absent body should pass, got %v", err)
	}
	// Non-empty optional body without Content-Type fails.
	reqOptNoCT := httptest.NewRequest(http.MethodPost, "/optional", strings.NewReader(`{"name":"Ada"}`))
	if _, err := v.Validate(reqOptNoCT); !errors.Is(err, openapivalidator.ErrInvalidHeaders) {
		t.Fatalf("non-empty optional body without Content-Type expected ErrInvalidHeaders, got %v", err)
	}

	// Absent required body fails with missing Content-Type.
	reqReqAbsent := httptest.NewRequest(http.MethodPost, "/required", nil)
	if _, err := v.Validate(reqReqAbsent); !errors.Is(err, openapivalidator.ErrInvalidHeaders) {
		t.Fatalf("required absent body expected ErrInvalidHeaders, got %v", err)
	}

	// Empty raw multipart body with boundary and no parsed form fails required schema check.
	reqEmptyMP := httptest.NewRequest(http.MethodPost, "/upload", nil)
	reqEmptyMP.Header.Set("Content-Type", "multipart/form-data; boundary=abc")
	if _, err := v.Validate(reqEmptyMP); !errors.Is(err, openapivalidator.ErrInvalidBody) {
		t.Fatalf("empty multipart body with required properties expected ErrInvalidBody, got %v", err)
	}

	// Empty raw multipart body without boundary fails.
	reqEmptyMPNoBoundary := httptest.NewRequest(http.MethodPost, "/upload", nil)
	reqEmptyMPNoBoundary.Header.Set("Content-Type", "multipart/form-data")
	if _, err := v.Validate(reqEmptyMPNoBoundary); !errors.Is(err, openapivalidator.ErrInvalidBody) {
		t.Fatalf("empty multipart without boundary expected ErrInvalidBody, got %v", err)
	}

	// Pre-parsed multipart form with encoding rules on Value part fails closed.
	reqParsedEnc := httptest.NewRequest(http.MethodPost, "/upload", nil)
	reqParsedEnc.Header.Set("Content-Type", "multipart/form-data; boundary=abc")
	reqParsedEnc.MultipartForm = &multipart.Form{
		Value: map[string][]string{"title": {"ok"}, "count": {"3"}},
	}
	if _, err := v.Validate(reqParsedEnc); !errors.Is(err, openapivalidator.ErrInvalidBody) {
		t.Fatalf("pre-parsed multipart with uncheckable Value encoding expected ErrInvalidBody, got %v", err)
	}

	// Pre-parsed multipart form without encoding rules rejects invalid schema values.
	simpleUploadSpec := `
openapi: "3.0.3"
paths:
  /simple-upload:
    post:
      requestBody:
        content:
          multipart/form-data:
            schema:
              type: object
              required: [title, count]
              properties:
                title:
                  type: string
                  minLength: 3
                count:
                  type: integer
      responses:
        "200":
          description: ok
`
	vSimple, err := openapivalidator.NewBuilder().FromYAML(simpleUploadSpec).ServerRequestValidator()
	if err != nil {
		t.Fatal(err)
	}
	reqParsedInvalid := httptest.NewRequest(http.MethodPost, "/simple-upload", nil)
	reqParsedInvalid.Header.Set("Content-Type", "multipart/form-data; boundary=abc")
	reqParsedInvalid.MultipartForm = &multipart.Form{
		Value: map[string][]string{"title": {"a"}, "count": {"not-int"}},
	}
	if _, err := vSimple.Validate(reqParsedInvalid); !errors.Is(err, openapivalidator.ErrInvalidBody) {
		t.Fatalf("invalid pre-parsed multipart expected ErrInvalidBody, got %v", err)
	}
}

func TestSchemaKeywordsMinMaxAdditionalPropertiesAndOAS31NullAndRefSiblings(t *testing.T) {
	sv := openapivalidator.NewSchemaValidator(openapivalidator.ValidateAsRequest)

	// minLength, minItems, maxItems, minProperties all reject invalid values.
	cases := []struct {
		name    string
		schema  string
		data    any
		wantErr error
		wantKW  string
	}{
		{
			name:    "minLength",
			schema:  `{"type":"string","minLength":3}`,
			data:    "ab",
			wantErr: openapivalidator.ErrKeywordMismatch,
			wantKW:  "minLength",
		},
		{
			name:    "minItems",
			schema:  `{"type":"array","minItems":2}`,
			data:    []any{"a"},
			wantErr: openapivalidator.ErrKeywordMismatch,
			wantKW:  "minItems",
		},
		{
			name:    "maxItems",
			schema:  `{"type":"array","maxItems":2}`,
			data:    []any{"a", "b", "c"},
			wantErr: openapivalidator.ErrKeywordMismatch,
			wantKW:  "maxItems",
		},
		{
			name:    "minProperties",
			schema:  `{"type":"object","minProperties":2}`,
			data:    map[string]any{"a": 1},
			wantErr: openapivalidator.ErrKeywordMismatch,
			wantKW:  "minProperties",
		},
		{
			name:    "additionalProperties-only-without-type",
			schema:  `{"additionalProperties":false}`,
			data:    map[string]any{"extra": 1},
			wantErr: openapivalidator.ErrKeywordMismatch,
			wantKW:  "additionalProperties",
		},
		{
			name:    "null-checked-against-enum",
			schema:  `{"type":["string","null"],"enum":["a","b"]}`,
			data:    nil,
			wantErr: openapivalidator.ErrKeywordMismatch,
			wantKW:  "enum",
		},
		{
			name:    "null-checked-against-const",
			schema:  `{"const":"only-this"}`,
			data:    nil,
			wantErr: openapivalidator.ErrKeywordMismatch,
			wantKW:  "const",
		},
		{
			name:    "null-checked-against-not",
			schema:  `{"not":{"type":"null"}}`,
			data:    nil,
			wantErr: openapivalidator.ErrKeywordMismatch,
			wantKW:  "not",
		},
		{
			name:    "null-checked-against-allOf",
			schema:  `{"allOf":[{"type":"string"}]}`,
			data:    nil,
			wantErr: openapivalidator.ErrKeywordMismatch,
			wantKW:  "nullable",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, err := openapivalidator.ParseSchemaFromJSON([]byte(tc.schema))
			if err != nil {
				t.Fatalf("parse schema: %v", err)
			}
			err = sv.Validate(tc.data, s)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("expected %v, got %v", tc.wantErr, err)
			}
			var se *openapivalidator.SchemaError
			if !errors.As(err, &se) || se.Keyword != tc.wantKW {
				t.Fatalf("expected keyword %q, got %+v", tc.wantKW, se)
			}
		})
	}

	// OpenAPI 3.1 $ref siblings are evaluated conjunctively (sibling cannot weaken target).
	oas31Spec := `
openapi: "3.1.0"
components:
  schemas:
    StrictCode:
      type: string
      minLength: 5
paths:
  /code:
    post:
      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: "#/components/schemas/StrictCode"
              minLength: 1
              maxLength: 8
      responses:
        "200":
          description: ok
`
	v31, err := openapivalidator.NewBuilder().FromYAML(oas31Spec).ServerRequestValidator()
	if err != nil {
		t.Fatalf("build OAS 3.1 validator: %v", err)
	}
	// Too short for referenced minLength=5 (sibling minLength=1 must NOT relax it).
	reqShort := httptest.NewRequest(http.MethodPost, "/code", strings.NewReader(`"abc"`))
	reqShort.Header.Set("Content-Type", "application/json")
	if _, err := v31.Validate(reqShort); !errors.Is(err, openapivalidator.ErrInvalidBody) {
		t.Fatalf("expected $ref target minLength=5 to reject 'abc', got %v", err)
	}
	// Too long for sibling maxLength=8.
	reqLong := httptest.NewRequest(http.MethodPost, "/code", strings.NewReader(`"123456789"`))
	reqLong.Header.Set("Content-Type", "application/json")
	if _, err := v31.Validate(reqLong); !errors.Is(err, openapivalidator.ErrInvalidBody) {
		t.Fatalf("expected sibling maxLength=8 to reject 9-char string, got %v", err)
	}
	// Satisfies both minLength=5 and maxLength=8.
	reqValid := httptest.NewRequest(http.MethodPost, "/code", strings.NewReader(`"abcdef"`))
	reqValid.Header.Set("Content-Type", "application/json")
	if _, err := v31.Validate(reqValid); err != nil {
		t.Fatalf("expected 'abcdef' to pass conjunctive $ref+sibling, got %v", err)
	}

	// OpenAPI 3.1 union type [object, string] with additionalProperties: false
	// accepts valid strings while still rejecting objects with unexpected keys.
	unionSchema, err := openapivalidator.ParseSchemaFromJSON([]byte(`{"type":["object","string"],"additionalProperties":false,"properties":{"a":{"type":"integer"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := sv.Validate("hello", unionSchema); err != nil {
		t.Fatalf("string value against type:[object,string] + additionalProperties:false should pass, got %v", err)
	}
	if err := sv.Validate(map[string]any{"a": 1}, unionSchema); err != nil {
		t.Fatalf("valid object against type:[object,string] should pass, got %v", err)
	}
	if err := sv.Validate(map[string]any{"extra": 1}, unionSchema); !errors.Is(err, openapivalidator.ErrKeywordMismatch) {
		t.Fatalf("object with extra key against type:[object,string] + additionalProperties:false should fail, got %v", err)
	}

	// Form-urlencoded body referencing an object schema alongside a description
	// sibling (and alongside a validation sibling) decodes and validates properly.
	formRefSpec := `
openapi: "3.1.0"
components:
  schemas:
    FormInput:
      type: object
      required: [name, count]
      properties:
        name: { type: string }
        count: { type: integer }
paths:
  /form-desc:
    post:
      requestBody:
        required: true
        content:
          application/x-www-form-urlencoded:
            schema:
              $ref: "#/components/schemas/FormInput"
              description: "Annotation sibling on form body ref"
      responses: { "200": { description: ok } }
  /form-constraint:
    post:
      requestBody:
        required: true
        content:
          application/x-www-form-urlencoded:
            schema:
              $ref: "#/components/schemas/FormInput"
              maxProperties: 2
      responses: { "200": { description: ok } }
`
	vFormRef, err := openapivalidator.NewBuilder().FromYAML(formRefSpec).ServerRequestValidator()
	if err != nil {
		t.Fatal(err)
	}
	reqFormDesc := httptest.NewRequest(http.MethodPost, "/form-desc", strings.NewReader("name=Ada&count=3"))
	reqFormDesc.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if _, err := vFormRef.Validate(reqFormDesc); err != nil {
		t.Fatalf("form-urlencoded with $ref + description sibling failed: %v", err)
	}
	reqFormConst := httptest.NewRequest(http.MethodPost, "/form-constraint", strings.NewReader("name=Ada&count=3"))
	reqFormConst.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if _, err := vFormRef.Validate(reqFormConst); err != nil {
		t.Fatalf("form-urlencoded with $ref + maxProperties sibling failed: %v", err)
	}
	reqFormTooMany := httptest.NewRequest(http.MethodPost, "/form-constraint", strings.NewReader("name=Ada&count=3&extra=1"))
	reqFormTooMany.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if _, err := vFormRef.Validate(reqFormTooMany); !errors.Is(err, openapivalidator.ErrInvalidBody) {
		t.Fatalf("form-urlencoded exceeding sibling maxProperties=2 expected ErrInvalidBody, got %v", err)
	}
}

func TestLabelExplodeAndRepeatedQueryExplodeAndDiscriminatorNoOp(t *testing.T) {
	spec := `
openapi: "3.0.3"
paths:
  /labels/{ids}:
    get:
      parameters:
        - name: ids
          in: path
          required: true
          style: label
          explode: true
          schema:
            type: array
            minItems: 2
            items:
              type: integer
      responses:
        "200":
          description: ok
  /search:
    get:
      parameters:
        - name: id
          in: query
          style: form
          explode: true
          schema:
            type: array
            minItems: 2
            items:
              type: integer
      responses:
        "200":
          description: ok
  /pet:
    post:
      requestBody:
        required: true
        content:
          application/json:
            schema:
              oneOf:
                - type: object
                  required: [petType, bark]
                  properties:
                    petType: { type: string }
                    bark: { type: boolean }
                - type: object
                  required: [petType, meow]
                  properties:
                    petType: { type: string }
                    meow: { type: boolean }
              discriminator:
                propertyName: petType
      responses:
        "200":
          description: ok
`
	v, err := openapivalidator.NewBuilder().FromYAML(spec).ServerRequestValidator()
	if err != nil {
		t.Fatal(err)
	}

	// Label explode uses '.' separator, NOT ','.
	if _, err := v.Validate(httptest.NewRequest(http.MethodGet, "/labels/.1.2.3", nil)); err != nil {
		t.Fatalf("label explode .1.2.3 should pass, got %v", err)
	}
	if _, err := v.Validate(httptest.NewRequest(http.MethodGet, "/labels/.1,2,3", nil)); !errors.Is(err, openapivalidator.ErrInvalidPath) {
		t.Fatalf("label explode with comma .1,2,3 should fail, got %v", err)
	}

	// Repeated query keys (?id=1&id=2) with style=form explode=true.
	if _, err := v.Validate(httptest.NewRequest(http.MethodGet, "/search?id=1&id=2", nil)); err != nil {
		t.Fatalf("repeated query ?id=1&id=2 should pass, got %v", err)
	}
	if _, err := v.Validate(httptest.NewRequest(http.MethodGet, "/search?id=1&id=bad", nil)); !errors.Is(err, openapivalidator.ErrInvalidQueryArgs) {
		t.Fatalf("repeated query with invalid item ?id=1&id=bad should fail, got %v", err)
	}

	// Discriminator is parsed and follows upstream 0.24 no-op behavior (oneOf validates directly).
	reqDog := httptest.NewRequest(http.MethodPost, "/pet", strings.NewReader(`{"petType":"dog","bark":true}`))
	reqDog.Header.Set("Content-Type", "application/json")
	if _, err := v.Validate(reqDog); err != nil {
		t.Fatalf("discriminator oneOf dog should pass, got %v", err)
	}
	reqNeither := httptest.NewRequest(http.MethodPost, "/pet", strings.NewReader(`{"petType":"dog"}`))
	reqNeither.Header.Set("Content-Type", "application/json")
	if _, err := v.Validate(reqNeither); !errors.Is(err, openapivalidator.ErrInvalidBody) {
		t.Fatalf("discriminator oneOf missing variant field should fail, got %v", err)
	}
}

func TestMemoryCacheExpiryAndConcurrentRefresh(t *testing.T) {
	cache := openapivalidator.NewMemoryCache()
	doc1 := &openapivalidator.Document{OpenAPI: "3.0.3"}
	doc2 := &openapivalidator.Document{OpenAPI: "3.1.0"}

	cache.Set("expiring", doc1, 20*time.Millisecond)
	if got, ok := cache.Get("expiring"); !ok || got != doc1 {
		t.Fatalf("expected immediate cache hit, got (%v, %v)", got, ok)
	}
	time.Sleep(35 * time.Millisecond)
	if got, ok := cache.Get("expiring"); ok || got != nil {
		t.Fatalf("expected expired cache miss, got (%v, %v)", got, ok)
	}

	// Refreshing with a fresh TTL persists cleanly.
	cache.Set("expiring", doc2, time.Minute)
	if got, ok := cache.Get("expiring"); !ok || got != doc2 {
		t.Fatalf("expected refreshed cache hit, got (%v, %v)", got, ok)
	}
}
