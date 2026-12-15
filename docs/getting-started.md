# Getting started

Install `laravel-go-openapi-validator`, validate a `net/http` request and response against an OpenAPI YAML or JSON document, and wire the Laravel for Go middleware.

## Prerequisites

- Go 1.27 or newer.
- Optional: Laravel for Go `v0.3.0` (`go.laravel.com`) when importing `laravelopenapivalidator`.

## Install

```shellscript
go get github.com/bowerbird-si/laravel-go-openapi-validator
```

Import the framework-free core package directly in any Go service or test:

```go
import openapivalidator "github.com/bowerbird-si/laravel-go-openapi-validator"
```

Import the adapter subpackage when integrating with Laravel for Go:

```go
import "github.com/bowerbird-si/laravel-go-openapi-validator/laravelopenapivalidator"
```

## Validate a request

Build a `ServerRequestValidator` from a YAML or JSON string or file, then call `Validate`:

```go
const spec = `
openapi: "3.0.3"
info:
  title: Example API
  version: "1.0.0"
paths:
  /pets/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema:
            type: integer
            minimum: 1
      responses:
        "200":
          description: OK
`

validator, err := openapivalidator.NewBuilder().
	FromYAML(spec).
	ServerRequestValidator()
if err != nil {
	panic(err)
}

req := httptest.NewRequest(http.MethodGet, "/pets/42", nil)
matched, err := validator.Validate(req)
if err != nil {
	panic(err)
}
fmt.Println(matched.String()) // Request [get /pets/{id}]
```

## Validate a response

Pass the matched `OperationAddress` and the `*http.Response` to `ResponseValidator.Validate`:

```go
respVal, err := openapivalidator.NewBuilder().
	FromYAML(spec).
	ResponseValidator()
if err != nil {
	panic(err)
}

addr := openapivalidator.NewOperationAddress("/pets", http.MethodPost)
if err := respVal.Validate(addr, resp); err != nil {
	panic(err)
}
```

## Wire into Laravel for Go

Register `laravelopenapivalidator.New()` in `laravel.Options.Packages` and attach `laravelopenapivalidator.Middleware()` to your API routes:

```go
opts := laravel.Options{
	Packages: []laravel.Package{
		laravelopenapivalidator.New(func(cfg *laravelopenapivalidator.Config) {
			cfg.SpecPath = "openapi.yaml"
			cfg.ValidateRequests = true
			cfg.ValidateResponses = true
		}),
	},
	Routes: laravel.Routes{
		API: func(route *routing.Router, _ *config.Config) {
			route.Middleware(laravelopenapivalidator.Middleware()).Group(func(api *routing.Router) {
				api.Get("/pets/{id}", showPet)
			})
		},
	},
}
```

## Next

- Configure limits, environment variables, and `laravel-go-openapi-builder` in [Configuration](configuration.md).
- Explore full recipes in the [Cookbook](cookbook.md).
- Review `$ref` confinement and resource bounds in [Security](security.md).
