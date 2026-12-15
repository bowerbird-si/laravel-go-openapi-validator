package openapivalidator

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// ValidationMiddleware wraps a standard net/http [http.Handler] to validate
// incoming requests and outgoing responses against an OpenAPI specification.
//
// PHP equivalent: League\OpenAPIValidation\PSR15\ValidationMiddleware.
type ValidationMiddleware struct {
	requestValidator  *ServerRequestValidator
	responseValidator *ResponseValidator
	validateRequests  bool
	validateResponses bool
	onError           func(w http.ResponseWriter, r *http.Request, err error)
}

// MiddlewareOption configures [ValidationMiddleware].
type MiddlewareOption func(*ValidationMiddleware)

// WithValidateRequests enables or disables incoming request validation
// (default: true).
func WithValidateRequests(enabled bool) MiddlewareOption {
	return func(m *ValidationMiddleware) {
		m.validateRequests = enabled
	}
}

// WithValidateResponses enables or disables outgoing response validation
// (default: true).
func WithValidateResponses(enabled bool) MiddlewareOption {
	return func(m *ValidationMiddleware) {
		m.validateResponses = enabled
	}
}

// WithErrorHandler sets a custom HTTP error handler invoked when request or
// response validation fails. The error wraps [ErrInvalidRequestMessage] or
// [ErrInvalidResponseMessage] along with the underlying validation error.
func WithErrorHandler(fn func(w http.ResponseWriter, r *http.Request, err error)) MiddlewareOption {
	return func(m *ValidationMiddleware) {
		m.onError = fn
	}
}

// NewValidationMiddleware constructs a [*ValidationMiddleware] from request and
// response validators.
//
// PHP equivalent: new League\OpenAPIValidation\PSR15\ValidationMiddleware($reqVal, $respVal).
func NewValidationMiddleware(reqVal *ServerRequestValidator, respVal *ResponseValidator, opts ...MiddlewareOption) *ValidationMiddleware {
	m := &ValidationMiddleware{
		requestValidator:  reqVal,
		responseValidator: respVal,
		validateRequests:  true,
		validateResponses: true,
		onError:           defaultMiddlewareErrorHandler,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

// Handler wraps next with OpenAPI request and response validation.
//
// PHP equivalent: ValidationMiddleware::process.
func (m *ValidationMiddleware) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var (
			matched OperationAddress
			hasOp   bool
		)

		if m.validateRequests && m.requestValidator != nil {
			addr, err := m.requestValidator.Validate(r)
			if err != nil {
				m.onError(w, r, wrapRequestMiddlewareError(addr, err))
				return
			}
			matched = addr
			hasOp = true
		} else if m.validateResponses && m.responseValidator != nil {
			matches := NewPathFinder(m.responseValidator.Document(), r.URL.String(), r.Method).searchDetailed()
			if len(matches) == 0 {
				m.onError(w, r, wrapRequestMiddlewareError(OperationAddress{Path: r.URL.Path, Method: r.Method}, &ValidationError{
					Sentinel: ErrNoOperation,
					Part:     PartRouting,
					Address:  NewOperationAddress(r.URL.Path, r.Method),
					Message:  fmt.Sprintf("OpenAPI spec contains no such operation [%s,%s]", r.URL.Path, r.Method),
				}))
				return
			}
			var resolved matchedOperation
			if len(matches) == 1 {
				resolved = matches[0]
			} else {
				sv := m.requestValidator
				if sv == nil {
					sv = NewServerRequestValidator(m.responseValidator.Document(), m.responseValidator.limits, m.responseValidator.formats)
				}
				var err error
				resolved, err = sv.resolveUniqueOperation(matches, r.URL.String())
				if err != nil {
					m.onError(w, r, wrapRequestMiddlewareError(OperationAddress{Path: r.URL.Path, Method: r.Method}, err))
					return
				}
			}
			matched = resolved.addr
			hasOp = true
		}

		if !m.validateResponses || m.responseValidator == nil || !hasOp {
			next.ServeHTTP(w, r)
			return
		}

		maxBytes := m.responseValidator.limits.MaxBodyBytes
		rec := newBoundedResponseRecorder(maxBytes)
		next.ServeHTTP(rec, r)

		if rec.overflowed {
			m.onError(w, r, wrapResponseMiddlewareError(matched, fmt.Errorf("%w: response body exceeds MaxBodyBytes (%d)", ErrLimitExceeded, maxBytes)))
			return
		}

		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		resp := &http.Response{
			StatusCode: status,
			Header:     rec.header.Clone(),
			Body:       io.NopCloser(bytes.NewReader(rec.buf.Bytes())),
		}
		if err := m.responseValidator.Validate(matched, resp); err != nil {
			m.onError(w, r, wrapResponseMiddlewareError(matched, err))
			return
		}

		copyHeaders(w.Header(), rec.header)
		w.WriteHeader(status)
		_, _ = w.Write(rec.buf.Bytes())
	})
}

func wrapRequestMiddlewareError(addr OperationAddress, err error) error {
	return &ValidationError{
		Sentinel: ErrInvalidRequestMessage,
		Part:     PartRequest,
		Address:  addr,
		Message:  "Request message failed validation",
		Cause:    err,
	}
}

func wrapResponseMiddlewareError(addr OperationAddress, err error) error {
	return &ValidationError{
		Sentinel: ErrInvalidResponseMessage,
		Part:     PartResponse,
		Address:  addr,
		Message:  "Response message failed validation",
		Cause:    err,
	}
}

func defaultMiddlewareErrorHandler(w http.ResponseWriter, _ *http.Request, err error) {
	status := HTTPStatusForError(err)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"message": PublicMessageForError(err),
	})
}

// HTTPStatusForError maps a validation error to a safe HTTP status code.
func HTTPStatusForError(err error) int {
	switch {
	case errors.Is(err, ErrInvalidResponseMessage):
		return http.StatusInternalServerError
	case errors.Is(err, ErrLimitExceeded):
		return http.StatusRequestEntityTooLarge
	case errors.Is(err, ErrInvalidSecurity):
		return http.StatusUnauthorized
	case errors.Is(err, ErrNoPath), errors.Is(err, ErrNoOperation):
		return http.StatusNotFound
	case errors.Is(err, ErrInvalidSchema):
		return http.StatusInternalServerError
	default:
		return http.StatusBadRequest
	}
}

// PublicMessageForError returns a generic, safe client-facing error message
// that never leaks secrets, raw request values, or internal filesystem paths.
func PublicMessageForError(err error) string {
	switch {
	case errors.Is(err, ErrInvalidResponseMessage):
		return "Response failed OpenAPI schema validation."
	case errors.Is(err, ErrLimitExceeded):
		return "Request exceeds configured validation size limits."
	case errors.Is(err, ErrInvalidSecurity):
		return "Authentication required."
	case errors.Is(err, ErrNoPath), errors.Is(err, ErrNoOperation):
		return "Endpoint not defined in OpenAPI specification."
	case errors.Is(err, ErrInvalidSchema):
		return "OpenAPI specification error."
	default:
		return "Request failed OpenAPI validation."
	}
}

type boundedResponseRecorder struct {
	header     http.Header
	status     int
	buf        bytes.Buffer
	maxBytes   int64
	overflowed bool
}

func newBoundedResponseRecorder(maxBytes int64) *boundedResponseRecorder {
	return &boundedResponseRecorder{
		header:   make(http.Header),
		maxBytes: maxBytes,
	}
}

func (r *boundedResponseRecorder) Header() http.Header {
	return r.header
}

func (r *boundedResponseRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
}

func (r *boundedResponseRecorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	if int64(r.buf.Len())+int64(len(p)) > r.maxBytes {
		r.overflowed = true
		return len(p), nil
	}
	return r.buf.Write(p)
}

func copyHeaders(dst, src http.Header) {
	for k, vals := range src {
		cp := make([]string, len(vals))
		copy(cp, vals)
		dst[k] = cp
	}
}
