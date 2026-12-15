package openapivalidator

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Sentinel errors for matching validation and specification failures with
// [errors.Is].
var (
	// ErrValidationFailed is the root sentinel for HTTP request/response
	// validation failures. PHP equivalent: League\OpenAPIValidation\PSR7\Exception\ValidationFailed.
	ErrValidationFailed = errors.New("openapi validation failed")

	// ErrNoPath reports that no path in the OpenAPI document matched the request.
	// PHP equivalent: League\OpenAPIValidation\PSR7\Exception\NoPath.
	ErrNoPath = errors.New("openapi spec contains no matching path")

	// ErrNoOperation reports that no operation (path + HTTP method) matched.
	// PHP equivalent: League\OpenAPIValidation\PSR7\Exception\NoOperation.
	ErrNoOperation = errors.New("openapi spec contains no matching operation")

	// ErrNoResponseCode reports that no response definition matched the status code.
	// PHP equivalent: League\OpenAPIValidation\PSR7\Exception\NoResponseCode.
	ErrNoResponseCode = errors.New("openapi spec contains no matching response code")

	// ErrNoCallback reports that no callback definition matched the callback address.
	// PHP equivalent: League\OpenAPIValidation\PSR7\Exception\NoCallback.
	ErrNoCallback = errors.New("openapi spec contains no matching callback")

	// ErrNoContentType reports a missing Content-Type header on a message body.
	// PHP equivalent: League\OpenAPIValidation\PSR7\Exception\NoContentType.
	ErrNoContentType = errors.New("message body contains no Content-Type header")

	// ErrMultipleOperationsMismatch reports that a request matched multiple
	// candidate operations and failed validation against every one of them.
	// PHP equivalent: League\OpenAPIValidation\PSR7\Exception\MultipleOperationsMismatchForRequest.
	ErrMultipleOperationsMismatch = errors.New("request matched multiple operations and failed all of them")

	// ErrInvalidPath reports path template or path parameter validation failure.
	// PHP equivalent: League\OpenAPIValidation\PSR7\Exception\Validation\InvalidPath.
	ErrInvalidPath = errors.New("invalid path parameters")

	// ErrInvalidQueryArgs reports missing or invalid query parameters.
	// PHP equivalent: League\OpenAPIValidation\PSR7\Exception\Validation\InvalidQueryArgs.
	ErrInvalidQueryArgs = errors.New("invalid query arguments")

	// ErrInvalidHeaders reports missing, unexpected Content-Type, or invalid headers.
	// PHP equivalent: League\OpenAPIValidation\PSR7\Exception\Validation\InvalidHeaders.
	ErrInvalidHeaders = errors.New("invalid headers")

	// ErrInvalidCookies reports missing or invalid cookies.
	// PHP equivalent: League\OpenAPIValidation\PSR7\Exception\Validation\InvalidCookies.
	ErrInvalidCookies = errors.New("invalid cookies")

	// ErrInvalidBody reports invalid or schema-mismatched request/response body.
	// PHP equivalent: League\OpenAPIValidation\PSR7\Exception\Validation\InvalidBody.
	ErrInvalidBody = errors.New("invalid body")

	// ErrInvalidSecurity reports that the request failed security requirements.
	// PHP equivalent: League\OpenAPIValidation\PSR7\Exception\Validation\InvalidSecurity.
	ErrInvalidSecurity = errors.New("invalid security")

	// ErrInvalidRequestMessage wraps request validation failures in middleware.
	// PHP equivalent: League\OpenAPIValidation\PSR15\Exception\InvalidServerRequestMessage.
	ErrInvalidRequestMessage = errors.New("request message failed validation")

	// ErrInvalidResponseMessage wraps response validation failures in middleware.
	// PHP equivalent: League\OpenAPIValidation\PSR15\Exception\InvalidResponseMessage.
	ErrInvalidResponseMessage = errors.New("response message failed validation")

	// ErrSchemaMismatch is the root sentinel for schema validation failures.
	// PHP equivalent: League\OpenAPIValidation\Schema\Exception\SchemaMismatch.
	ErrSchemaMismatch = errors.New("schema mismatch")

	// ErrKeywordMismatch reports that a value failed a schema keyword.
	// PHP equivalent: League\OpenAPIValidation\Schema\Exception\KeywordMismatch.
	ErrKeywordMismatch = errors.New("keyword mismatch")

	// ErrTypeMismatch reports that a value failed the type keyword.
	// PHP equivalent: League\OpenAPIValidation\Schema\Exception\TypeMismatch.
	ErrTypeMismatch = errors.New("type mismatch")

	// ErrFormatMismatch reports that a value failed a type format check.
	// PHP equivalent: League\OpenAPIValidation\Schema\Exception\FormatMismatch.
	ErrFormatMismatch = errors.New("format mismatch")

	// ErrContentTypeMismatch reports that a serialized parameter value did not
	// parse according to its declared content media type.
	// PHP equivalent: League\OpenAPIValidation\Schema\Exception\ContentTypeMismatch.
	ErrContentTypeMismatch = errors.New("content-type mismatch")

	// ErrNotEnoughValidSchemas reports that data matched too few subschemas in
	// anyOf or oneOf.
	// PHP equivalent: League\OpenAPIValidation\Schema\Exception\NotEnoughValidSchemas.
	ErrNotEnoughValidSchemas = errors.New("not enough valid schemas")

	// ErrTooManyValidSchemas reports that data matched more than one subschema
	// in oneOf.
	// PHP equivalent: League\OpenAPIValidation\Schema\Exception\TooManyValidSchemas.
	ErrTooManyValidSchemas = errors.New("too many valid schemas")

	// ErrInvalidSchema reports a malformed or unsupported OpenAPI document,
	// unresolved/remote/cyclic $ref, invalid regex, or schema definition error.
	// PHP equivalent: League\OpenAPIValidation\Schema\Exception\InvalidSchema.
	ErrInvalidSchema = errors.New("invalid openapi schema")

	// ErrLimitExceeded reports that a configured resource limit was exceeded.
	ErrLimitExceeded = errors.New("openapi validator limit exceeded")
)

// ValidationPart identifies which part of an HTTP message failed validation.
type ValidationPart string

const (
	// PartRouting indicates path, operation, callback, or response code lookup failed.
	PartRouting ValidationPart = "routing"
	// PartPath indicates path template or path parameter validation failed.
	PartPath ValidationPart = "path"
	// PartQuery indicates query parameter validation failed.
	PartQuery ValidationPart = "query"
	// PartHeaders indicates header or Content-Type validation failed.
	PartHeaders ValidationPart = "headers"
	// PartCookies indicates cookie validation failed.
	PartCookies ValidationPart = "cookies"
	// PartBody indicates request or response body validation failed.
	PartBody ValidationPart = "body"
	// PartSecurity indicates security requirement validation failed.
	PartSecurity ValidationPart = "security"
	// PartRequest indicates middleware request validation failed.
	PartRequest ValidationPart = "request"
	// PartResponse indicates middleware response validation failed.
	PartResponse ValidationPart = "response"
)

// BreadCrumb addresses a nested value inside a validated object, array, or
// parameter.
//
// PHP equivalent: League\OpenAPIValidation\Schema\BreadCrumb.
type BreadCrumb struct {
	index any
	prev  *BreadCrumb
}

// NewBreadCrumb creates a root breadcrumb with an optional initial key or
// index (nil, string, or int).
//
// PHP equivalent: new League\OpenAPIValidation\Schema\BreadCrumb($index).
func NewBreadCrumb(index ...any) *BreadCrumb {
	if len(index) == 0 || index[0] == nil {
		return &BreadCrumb{}
	}
	return &BreadCrumb{index: index[0]}
}

// AddCrumb returns a new child breadcrumb pointing to key or index under b.
//
// PHP equivalent: League\OpenAPIValidation\Schema\BreadCrumb::addCrumb.
func (b *BreadCrumb) AddCrumb(index any) *BreadCrumb {
	return &BreadCrumb{
		index: index,
		prev:  b,
	}
}

// BuildChain returns the path of keys/indices from root to leaf.
//
// PHP equivalent: League\OpenAPIValidation\Schema\BreadCrumb::buildChain.
func (b *BreadCrumb) BuildChain() []any {
	if b == nil {
		return nil
	}
	var rev []any
	for cur := b; cur != nil; cur = cur.prev {
		if cur.index != nil {
			rev = append(rev, cur.index)
		} else if cur.prev == nil && len(rev) == 0 {
			return nil
		}
	}
	chain := make([]any, len(rev))
	for i := range rev {
		chain[i] = rev[len(rev)-1-i]
	}
	return chain
}

// ArrowPath formats the breadcrumb chain joined by "->", matching PHP's
// AddressValidationFailed::getVerboseMessage format.
func (b *BreadCrumb) ArrowPath() string {
	chain := b.BuildChain()
	if len(chain) == 0 {
		return ""
	}
	parts := make([]string, len(chain))
	for i, seg := range chain {
		parts[i] = formatCrumbSegment(seg)
	}
	return strings.Join(parts, "->")
}

// Pointer formats the breadcrumb chain as an RFC 6901 JSON Pointer (for
// example, "/items/0/name"), or "" for the root value.
func (b *BreadCrumb) Pointer() string {
	chain := b.BuildChain()
	if len(chain) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, seg := range chain {
		s := formatCrumbSegment(seg)
		s = strings.ReplaceAll(s, "~", "~0")
		s = strings.ReplaceAll(s, "/", "~1")
		sb.WriteByte('/')
		sb.WriteString(s)
	}
	return sb.String()
}

func formatCrumbSegment(seg any) string {
	switch v := seg.(type) {
	case string:
		return v
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	default:
		return fmt.Sprint(v)
	}
}

// SchemaErrorKind classifies a [SchemaError].
type SchemaErrorKind string

const (
	// SchemaErrorGeneral matches [ErrSchemaMismatch].
	SchemaErrorGeneral SchemaErrorKind = "schema"
	// SchemaErrorKeyword matches [ErrKeywordMismatch].
	SchemaErrorKeyword SchemaErrorKind = "keyword"
	// SchemaErrorType matches [ErrTypeMismatch].
	SchemaErrorType SchemaErrorKind = "type"
	// SchemaErrorFormat matches [ErrFormatMismatch].
	SchemaErrorFormat SchemaErrorKind = "format"
	// SchemaErrorContentType matches [ErrContentTypeMismatch].
	SchemaErrorContentType SchemaErrorKind = "contentType"
	// SchemaErrorNotEnough matches [ErrNotEnoughValidSchemas].
	SchemaErrorNotEnough SchemaErrorKind = "notEnoughValidSchemas"
	// SchemaErrorTooMany matches [ErrTooManyValidSchemas].
	SchemaErrorTooMany SchemaErrorKind = "tooManyValidSchemas"
)

// SchemaError reports a structured OpenAPI schema validation failure, including
// the failing keyword, expected type or format, offending data, breadcrumb
// chain, and any inner subschema failures (for anyOf / oneOf).
//
// PHP equivalent: League\OpenAPIValidation\Schema\Exception\SchemaMismatch and
// its subclasses (KeywordMismatch, TypeMismatch, FormatMismatch,
// ContentTypeMismatch, NotEnoughValidSchemas, TooManyValidSchemas).
type SchemaError struct {
	Kind          SchemaErrorKind
	Keyword       string
	Format        string
	ExpectedTypes []string
	Data          any
	BreadCrumb    *BreadCrumb
	Inner         []*SchemaError
	ValidCount    int
	Message       string
	Cause         error
}

// Error implements error.
func (e *SchemaError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// Unwrap returns the underlying cause, if any.
func (e *SchemaError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// Is supports [errors.Is] matching against the PHP-equivalent exception
// hierarchy (for example, a FormatMismatch matches ErrFormatMismatch,
// ErrTypeMismatch, ErrKeywordMismatch, and ErrSchemaMismatch).
func (e *SchemaError) Is(target error) bool {
	if e == nil {
		return false
	}
	if target == ErrSchemaMismatch {
		return true
	}
	switch e.Kind {
	case SchemaErrorContentType:
		return target == ErrContentTypeMismatch
	case SchemaErrorKeyword:
		return target == ErrKeywordMismatch
	case SchemaErrorType:
		return target == ErrTypeMismatch || target == ErrKeywordMismatch
	case SchemaErrorFormat:
		return target == ErrFormatMismatch || target == ErrTypeMismatch || target == ErrKeywordMismatch
	case SchemaErrorNotEnough:
		return target == ErrNotEnoughValidSchemas || target == ErrKeywordMismatch
	case SchemaErrorTooMany:
		return target == ErrTooManyValidSchemas || target == ErrKeywordMismatch
	default:
		return false
	}
}

// Pointer returns the RFC 6901 JSON Pointer where the schema mismatch occurred.
func (e *SchemaError) Pointer() string {
	if e == nil || e.BreadCrumb == nil {
		return ""
	}
	return e.BreadCrumb.Pointer()
}

func (e *SchemaError) hydrateBreadCrumb(bc *BreadCrumb) {
	if e == nil || e.BreadCrumb != nil {
		return
	}
	e.BreadCrumb = bc
}

func newKeywordMismatch(keyword string, data any, message string) *SchemaError {
	return &SchemaError{
		Kind:    SchemaErrorKeyword,
		Keyword: keyword,
		Data:    data,
		Message: "Keyword validation failed: " + message,
	}
}

func newTypeMismatch(expected []string, data any) *SchemaError {
	return &SchemaError{
		Kind:          SchemaErrorType,
		Keyword:       "type",
		ExpectedTypes: append([]string(nil), expected...),
		Data:          data,
		Message:       fmt.Sprintf("Value expected to be '%s', but '%s' given.", strings.Join(expected, ", "), phpTypeName(data)),
	}
}

func newFormatMismatch(format string, data any, matchedType string) *SchemaError {
	return &SchemaError{
		Kind:    SchemaErrorFormat,
		Keyword: "type",
		Format:  format,
		Data:    data,
		Message: fmt.Sprintf("Value '%v' does not match format %s of type %s", data, format, matchedType),
	}
}

func newContentTypeMismatch(contentType string, value string) *SchemaError {
	return &SchemaError{
		Kind:    SchemaErrorContentType,
		Data:    value,
		Message: fmt.Sprintf("Value '%s' does not match content-type %s", value, contentType),
	}
}

func newNotEnoughValidSchemas(keyword string, data any, inner []*SchemaError, message string) *SchemaError {
	return &SchemaError{
		Kind:    SchemaErrorNotEnough,
		Keyword: keyword,
		Data:    data,
		Inner:   inner,
		Message: "Keyword validation failed: " + message,
	}
}

func newTooManyValidSchemas(keyword string, data any, validCount int, message string) *SchemaError {
	return &SchemaError{
		Kind:       SchemaErrorTooMany,
		Keyword:    keyword,
		Data:       data,
		ValidCount: validCount,
		Message:    "Keyword validation failed: " + message,
	}
}

// ValidationError reports a structured HTTP request or response validation
// failure, identifying which part failed, the matched operation address, the
// parameter/header/cookie/security scheme name, and any underlying
// [*SchemaError].
//
// PHP equivalent: League\OpenAPIValidation\PSR7\Exception\ValidationFailed and
// its subclasses (InvalidPath, InvalidQueryArgs, InvalidHeaders,
// InvalidCookies, InvalidBody, InvalidSecurity, NoPath, NoOperation,
// NoResponseCode, NoCallback, MultipleOperationsMismatchForRequest).
type ValidationError struct {
	Sentinel         error
	Part             ValidationPart
	Address          OperationAddress
	ResponseCode     int
	CallbackName     string
	CallbackMethod   string
	Parameter        string
	Header           string
	Cookie           string
	ContentType      string
	PartName         string
	SecurityScheme   string
	MatchedAddresses []OperationAddress
	Message          string
	Cause            error
}

// Error implements error.
func (e *ValidationError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// Unwrap returns the underlying cause (for example, a [*SchemaError]).
func (e *ValidationError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// Is supports [errors.Is] matching against [ErrValidationFailed] and the
// specific part/routing sentinel (respecting PHP's inheritance hierarchy such
// as NoResponseCode -> NoOperation -> NoPath -> ValidationFailed).
func (e *ValidationError) Is(target error) bool {
	if e == nil {
		return false
	}
	if target == ErrValidationFailed || target == e.Sentinel {
		return true
	}
	switch e.Sentinel {
	case ErrNoOperation:
		return target == ErrNoPath
	case ErrNoResponseCode, ErrNoCallback:
		return target == ErrNoOperation || target == ErrNoPath
	default:
		return false
	}
}

// SchemaError returns the underlying [*SchemaError] if one caused this failure.
func (e *ValidationError) SchemaError() *SchemaError {
	if e == nil {
		return nil
	}
	var se *SchemaError
	if errors.As(e.Cause, &se) {
		return se
	}
	return nil
}

// BreadCrumb returns the nested breadcrumb from the underlying [*SchemaError],
// if present.
func (e *ValidationError) BreadCrumb() *BreadCrumb {
	if se := e.SchemaError(); se != nil {
		return se.BreadCrumb
	}
	return nil
}

// Pointer returns the RFC 6901 JSON Pointer from the underlying [*SchemaError],
// if present.
func (e *ValidationError) Pointer() string {
	if se := e.SchemaError(); se != nil {
		return se.Pointer()
	}
	return ""
}

// VerboseMessage formats the validation error together with the inner schema
// mismatch message and arrow breadcrumb chain.
//
// PHP equivalent: League\OpenAPIValidation\PSR7\Exception\Validation\AddressValidationFailed::getVerboseMessage.
func (e *ValidationError) VerboseMessage() string {
	if e == nil {
		return ""
	}
	se := e.SchemaError()
	if se == nil {
		return e.Message
	}
	return fmt.Sprintf("%s. [%s in %s]", e.Message, strings.TrimRight(se.Message, "."), se.BreadCrumb.ArrowPath())
}

// InvalidSchemaError reports a specification or configuration error.
//
// PHP equivalent: League\OpenAPIValidation\Schema\Exception\InvalidSchema.
type InvalidSchemaError struct {
	Message string
	Cause   error
}

// Error implements error.
func (e *InvalidSchemaError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// Unwrap returns the underlying cause, if any.
func (e *InvalidSchemaError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// Is matches [ErrInvalidSchema].
func (e *InvalidSchemaError) Is(target error) bool {
	return target == ErrInvalidSchema
}

func newInvalidSchemaError(msg string, cause error) error {
	return &InvalidSchemaError{Message: msg, Cause: cause}
}

func phpTypeName(v any) string {
	switch val := v.(type) {
	case nil:
		return "NULL"
	case bool:
		return "boolean"
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return "integer"
	case float32, float64:
		return "double"
	case string:
		return "string"
	case []any, map[string]any:
		return "array"
	default:
		return fmt.Sprintf("%T", val)
	}
}
