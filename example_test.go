package openapivalidator_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"

	openapivalidator "github.com/bowerbird-si/laravel-go-openapi-validator"
)

func ExampleServerRequestValidator_Validate() {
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

	fmt.Println(matched.String())
	// Output:
	// Request [get /pets/{id}]
}

func ExampleResponseValidator_Validate() {
	const spec = `
openapi: "3.0.3"
info:
  title: Example API
  version: "1.0.0"
paths:
  /pets:
    post:
      responses:
        "201":
          description: Created
          content:
            application/json:
              schema:
                type: object
                required: [id, name]
                properties:
                  id:
                    type: integer
                  name:
                    type: string
`

	validator, err := openapivalidator.NewBuilder().
		FromYAML(spec).
		ResponseValidator()
	if err != nil {
		panic(err)
	}

	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Type", "application/json")
	rec.WriteHeader(http.StatusCreated)
	_, _ = rec.WriteString(`{"id":1,"name":"Milo"}`)

	addr := openapivalidator.NewOperationAddress("/pets", http.MethodPost)
	if err := validator.Validate(addr, rec.Result()); err != nil {
		panic(err)
	}

	fmt.Println("valid")
	// Output:
	// valid
}

func ExampleSchemaValidator_Validate() {
	schema, err := openapivalidator.ParseSchemaFromYAML([]byte(`
type: string
enum:
  - open
  - closed
`))
	if err != nil {
		panic(err)
	}

	sv := openapivalidator.NewSchemaValidator(openapivalidator.ValidateAsRequest)
	err = sv.Validate("pending", schema)
	fmt.Println(strings.Contains(err.Error(), "enum"))
	// Output:
	// true
}
