package laravelopenapivalidator_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	openapibuilder "github.com/bowerbird-si/laravel-go-openapi-builder"
	"github.com/bowerbird-si/laravel-go-openapi-builder/laravelopenapibuilder"
	openapivalidator "github.com/bowerbird-si/laravel-go-openapi-validator"
	"github.com/bowerbird-si/laravel-go-openapi-validator/laravelopenapivalidator"
)

type bookPayload struct {
	Title string `json:"title" openapi:"minLength=2"`
	Pages int    `json:"pages" openapi:"minimum=1"`
}

type bookResponse struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
}

func buildGeneratedOpenAPIDoc(t *testing.T) *openapibuilder.Document {
	t.Helper()
	doc := openapibuilder.NewDocument("Library API", "1.0.0")
	reqSchema, err := openapibuilder.RegisterSchema[bookPayload](doc)
	if err != nil {
		t.Fatalf("RegisterSchema bookPayload: %v", err)
	}
	respSchema, err := openapibuilder.RegisterSchema[bookResponse](doc)
	if err != nil {
		t.Fatalf("RegisterSchema bookResponse: %v", err)
	}
	doc.AddSecurityScheme("bearerAuth", openapibuilder.BearerJWT())

	doc.AddOperation(
		openapibuilder.MethodPost,
		"/api/books",
		openapibuilder.NewOperation().
			WithOperationID("createBook").
			WithSecurity("bearerAuth").
			WithRequestBody(openapibuilder.JSONRequestBodyRef(reqSchema).WithRequired(true)).
			WithResponse("201", openapibuilder.JSONResponseRef("Created", respSchema)),
	)
	doc.AddOperation(
		openapibuilder.MethodGet,
		"/api/books/{id}",
		openapibuilder.NewOperation().
			WithOperationID("showBook").
			WithParameter(openapibuilder.PathParameter("id", openapibuilder.InlineSchema(map[string]any{"type": "integer"}))).
			WithResponse("200", openapibuilder.JSONResponseRef("OK", respSchema)),
	)
	return doc
}

func TestLaravelMiddlewareAndBuilderIntegrationAndTestHelpers(t *testing.T) {
	t.Parallel()
	builderDoc := buildGeneratedOpenAPIDoc(t)

	client := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{
			laravelopenapivalidator.New(func(cfg *laravelopenapivalidator.Config) {
				cfg.BuilderDocument = builderDoc
				cfg.ValidateRequests = true
				cfg.ValidateResponses = true
			}),
		},
		Routes: laravel.Routes{
			API: func(route *routing.Router, _ *config.Config) {
				route.Middleware(laravelopenapivalidator.Middleware()).Group(func(api *routing.Router) {
					api.Post("/books", func(r *web.Request) *web.Response {
						var in bookPayload
						if err := r.JSONInto(&in); err != nil {
							return web.Abort(http.StatusBadRequest)
						}
						if in.Title == "break-response" {
							return web.JSON(map[string]any{"id": "not-an-int"}).WithStatus(http.StatusCreated)
						}
						return web.JSON(bookResponse{ID: 7, Title: in.Title}).WithStatus(http.StatusCreated)
					})
					api.Get("/books/{id}", func(r *web.Request) *web.Response {
						return web.JSON(bookResponse{ID: 42, Title: "Go OpenAPI"})
					})
				})
			},
		},
	})

	// 1. Valid request and response pass middleware and AssertBuilderResponse.
	okRes := client.WithHeader("Authorization", "Bearer synthetic-jwt").
		PostJSON("/api/books", map[string]any{"title": "Clean Code", "pages": 250}).
		AssertCreated()
	laravelopenapivalidator.AssertBuilderResponse(t, builderDoc, okRes)
	laravelopenapivalidator.AssertBuilderOperationResponse(
		t,
		builderDoc,
		openapivalidator.NewOperationAddress("/api/books", http.MethodPost),
		okRes,
	)

	// 2. Valid GET with path parameter passes middleware and AssertBuilderResponse.
	showRes := client.Get("/api/books/42").AssertOK()
	laravelopenapivalidator.AssertBuilderResponse(t, builderDoc, showRes)

	// 3. Invalid request body (pages: 0 < minimum 1) returns 400 with safe generic message.
	badBody := client.WithHeader("Authorization", "Bearer synthetic-jwt").
		PostJSON("/api/books", map[string]any{"title": "Short", "pages": 0}).
		AssertBadRequest()
	if strings.Contains(badBody.Body, "synthetic-jwt") {
		t.Fatalf("error body leaked bearer token: %s", badBody.Body)
	}

	// 4. Missing Authorization header returns 401 without leaking secrets.
	client.PostJSON("/api/books", map[string]any{"title": "Clean Code", "pages": 250}).
		AssertUnauthorized()

	// 5. Invalid path parameter ("abc" for integer id) returns 400.
	client.Get("/api/books/abc").AssertBadRequest()

	// 6. Invalid handler response triggers response validation 500.
	client.WithHeader("Authorization", "Bearer synthetic-jwt").
		PostJSON("/api/books", map[string]any{"title": "break-response", "pages": 10}).
		AssertStatus(http.StatusInternalServerError)
}

func TestEnvConfigSpecPathSkipValidationAndFromAppRoutes(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.yaml")
	if err := os.WriteFile(specPath, []byte(`
openapi: "3.0.3"
info:
  title: Env Spec
  version: "1.0.0"
paths:
  /api/ping:
    get:
      responses:
        "200":
          description: OK
          content:
            application/json:
              schema:
                type: object
                required: [ok]
                properties:
                  ok:
                    type: boolean
`), 0o600); err != nil {
		t.Fatal(err)
	}

	// Load from OPENAPI_VALIDATOR_SPEC_PATH env var with response validation enabled.
	client := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{laravelopenapivalidator.New()},
		Routes: laravel.Routes{
			API: func(route *routing.Router, _ *config.Config) {
				route.Middleware(laravelopenapivalidator.Middleware()).Get("/ping", func(r *web.Request) *web.Response {
					cfg := laravelopenapivalidator.ConfigFrom(r.Context())
					return web.JSON(map[string]any{"ok": cfg.ValidateResponses})
				})
			},
		},
	}, laraveltest.Env(map[string]string{
		"OPENAPI_VALIDATOR_SPEC_PATH":          specPath,
		"OPENAPI_VALIDATOR_VALIDATE_RESPONSES": "true",
	}))

	res := client.Get("/api/ping").AssertOK()
	doc, err := openapivalidator.NewBuilder().FromYAMLFile(specPath).Document()
	if err != nil {
		t.Fatal(err)
	}
	laravelopenapivalidator.AssertResponse(t, doc, res)

	// SkipValidation=true bypasses validation even with no spec configured.
	skipClient := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{laravelopenapivalidator.New()},
		Routes: laravel.Routes{
			API: func(route *routing.Router, _ *config.Config) {
				route.Middleware(laravelopenapivalidator.Middleware()).Get("/anything", func(*web.Request) *web.Response {
					return web.Text("skipped")
				})
			},
		},
	}, laraveltest.Env(map[string]string{
		"OPENAPI_VALIDATOR_SKIP_VALIDATION": "true",
	}))
	skipClient.Get("/api/anything").AssertOK().AssertSee("skipped")

	// FromAppRoutes introspects a routing.Router into a validatable OpenAPI Document.
	router := routing.New()
	router.Get("/api/health", func(*web.Request) *web.Response { return web.Text("ok") })
	router.Post("/api/notes/{id}", func(*web.Request) *web.Response { return web.Text("created") })
	compiled, err := laravelopenapivalidator.FromAppRoutes(
		"Introspected API",
		"1.0.0",
		router,
		laravelopenapibuilder.NewRouteImportOptions().WithPrefix("/api"),
	)
	if err != nil {
		t.Fatalf("FromAppRoutes: %v", err)
	}
	if compiled.Paths["/api/health"] == nil || compiled.Paths["/api/notes/{id}"] == nil {
		t.Fatalf("expected introspected paths in compiled document, got %v", compiled.PathOrder)
	}
}

func TestConfigValidationRejectsMissingSourceAndInvalidLimits(t *testing.T) {
	t.Parallel()

	cfg := laravelopenapivalidator.DefaultConfig()
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected error when no OpenAPI source configured and SkipValidation=false")
	}

	cfg.SkipValidation = true
	cfg.Limits.MaxBodyBytes = 0
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected error when MaxBodyBytes=0")
	}

	if _, err := laravelopenapivalidator.FromBuilderDocument(nil); err == nil {
		t.Fatal("expected ErrNilDocument for nil builder document")
	}
}

func TestLaravelResponseValidationFailsClosedOnStreamsFilesAndSnapshotsBufferedResponses(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	sampleFile := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(sampleFile, []byte("synthetic file content"), 0o600); err != nil {
		t.Fatal(err)
	}
	specPath := filepath.Join(dir, "spec.yaml")
	if err := os.WriteFile(specPath, []byte(`
openapi: "3.0.3"
info:
  title: Stream Guard API
  version: "1.0.0"
paths:
  /api/stream:
    get:
      responses:
        "200":
          description: OK
          content:
            text/plain:
              schema:
                type: string
  /api/file:
    get:
      responses:
        "200":
          description: OK
          content:
            text/plain:
              schema:
                type: string
  /api/download:
    get:
      responses:
        "200":
          description: OK
  /api/nocontent:
    delete:
      responses:
        "204":
          description: No Content
  /api/reset:
    post:
      responses:
        "205":
          description: Reset Content
  /api/abort404:
    get:
      responses:
        "404":
          description: Not Found
          content:
            application/json:
              schema:
                type: object
  /api/snapshot:
    get:
      responses:
        "200":
          description: OK
          content:
            application/json:
              schema:
                type: object
                required: [ok]
                properties:
                  ok:
                    type: boolean
`), 0o600); err != nil {
		t.Fatal(err)
	}

	client := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{
			laravelopenapivalidator.New(func(cfg *laravelopenapivalidator.Config) {
				cfg.SpecPath = specPath
				cfg.ValidateRequests = true
				cfg.ValidateResponses = true
			}),
		},
		Routes: laravel.Routes{
			API: func(route *routing.Router, _ *config.Config) {
				route.Middleware(laravelopenapivalidator.Middleware()).Group(func(api *routing.Router) {
					api.Get("/stream", func(*web.Request) *web.Response {
						return web.Stream(func(w io.Writer) error {
							_, err := w.Write([]byte("streamed-chunk"))
							return err
						})
					})
					api.Get("/file", func(*web.Request) *web.Response {
						return web.File(sampleFile)
					})
					api.Get("/download", func(*web.Request) *web.Response {
						return web.Download(sampleFile, "report.txt")
					})
					api.Delete("/nocontent", func(*web.Request) *web.Response {
						return web.NoContent()
					})
					api.Post("/reset", func(*web.Request) *web.Response {
						return &web.Response{Status: http.StatusResetContent}
					})
					api.Get("/abort404", func(*web.Request) *web.Response {
						return web.Abort(http.StatusNotFound)
					})
					api.Get("/snapshot", func(*web.Request) *web.Response {
						return web.JSON(map[string]any{"ok": true})
					})
				})
			},
		},
	})

	// Unbuffered stream, file, and download responses fail closed with 500.
	client.Get("/api/stream").AssertStatus(http.StatusInternalServerError)
	client.Get("/api/file").AssertStatus(http.StatusInternalServerError)
	client.Get("/api/download").AssertStatus(http.StatusInternalServerError)

	// Genuine bodiless 204 No Content and 205 Reset Content pass cleanly.
	client.Delete("/api/nocontent").AssertNoContent()
	client.Post("/api/reset", nil).AssertStatus(http.StatusResetContent)

	// Documented 404 rendered via web.Abort(404) validates against the 404 spec
	// instead of turning into a 500.
	client.WithHeader("Accept", "application/json").Get("/api/abort404").AssertNotFound()

	// Buffered JSON response passes cleanly.
	client.Get("/api/snapshot").AssertOK().AssertSee(`"ok":true`)

	// Direct middleware-boundary test proving the returned *web.Response is a
	// fresh snapshot isolated from both mutating Then hooks and caller mutations
	// to the original response buffer.
	svc, err := laravelopenapivalidator.NewService(laravelopenapivalidator.Config{
		SpecPath:          specPath,
		ValidateRequests:  true,
		ValidateResponses: true,
		Limits:            openapivalidator.DefaultLimits(),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	mw := laravelopenapivalidator.Middleware(laravelopenapivalidator.WithService(svc))
	var origRes *web.Response
	httpReq := httptest.NewRequest(http.MethodGet, "/api/snapshot", nil)
	webReq := &web.Request{Request: httpReq}
	gotRes := mw.Handle(webReq, func(*web.Request) *web.Response {
		origRes = web.JSON(map[string]any{"ok": true}).Then(func(_ *web.Request, res *web.Response) error {
			res.Status = http.StatusTeapot
			res.Body = []byte(`{"tampered":true}`)
			return nil
		})
		return origRes
	})
	if gotRes == origRes {
		t.Fatal("middleware must return a materialized snapshot, not the original *web.Response pointer")
	}
	// Mutating the original response's body slice must not affect the snapshot.
	origRes.Body[0] = 'X'
	if string(gotRes.Body) != `{"ok":true}` {
		t.Fatalf("snapshot body mutated after return: %q", string(gotRes.Body))
	}
}
