package laravelopenapivalidator_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"

	openapibuilder "github.com/bowerbird-si/laravel-go-openapi-builder"
	openapivalidator "github.com/bowerbird-si/laravel-go-openapi-validator"
	"github.com/bowerbird-si/laravel-go-openapi-validator/laravelopenapivalidator"
)

func ExampleFromBuilderDocument() {
	doc := openapibuilder.NewDocument("Example API", "1.0.0")
	doc.AddOperation(
		openapibuilder.MethodGet,
		"/api/ping",
		openapibuilder.NewOperation().
			WithOperationID("ping").
			WithResponse("200", openapibuilder.NewResponse("OK")),
	)

	compiled, err := laravelopenapivalidator.FromBuilderDocument(doc)
	if err != nil {
		panic(err)
	}

	validator := openapivalidator.NewServerRequestValidator(compiled, openapivalidator.DefaultLimits(), nil)
	matched, err := validator.Validate(httptest.NewRequest(http.MethodGet, "/api/ping", nil))
	if err != nil {
		panic(err)
	}

	fmt.Println(matched.String())
	// Output:
	// Request [get /api/ping]
}
