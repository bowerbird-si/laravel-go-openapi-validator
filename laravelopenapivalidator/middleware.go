package laravelopenapivalidator

import (
	"bytes"
	"fmt"
	"io"
	"net/http"

	"go.laravel.com/web"

	openapivalidator "github.com/bowerbird-si/laravel-go-openapi-validator"
)

// MiddlewareOption configures [Middleware].
type MiddlewareOption func(*middlewareConfig)

type middlewareConfig struct {
	service           *Service
	validateRequests  *bool
	validateResponses *bool
	errorHandler      func(r *web.Request, err error) *web.Response
}

// WithService binds [Middleware] to a specific [*Service] instead of looking up
// the service registered on the Laravel application context.
func WithService(svc *Service) MiddlewareOption {
	return func(c *middlewareConfig) {
		c.service = svc
	}
}

// WithValidateRequests overrides request validation for a single [Middleware]
// instance.
func WithValidateRequests(enabled bool) MiddlewareOption {
	return func(c *middlewareConfig) {
		c.validateRequests = &enabled
	}
}

// WithValidateResponses overrides response validation for a single [Middleware]
// instance.
func WithValidateResponses(enabled bool) MiddlewareOption {
	return func(c *middlewareConfig) {
		c.validateResponses = &enabled
	}
}

// WithErrorHandler overrides the HTTP response returned when OpenAPI request or
// response validation fails in [Middleware].
func WithErrorHandler(fn func(r *web.Request, err error) *web.Response) MiddlewareOption {
	return func(c *middlewareConfig) {
		c.errorHandler = fn
	}
}

// Middleware returns a Laravel for Go [web.Middleware] that validates incoming
// requests and (when enabled) outgoing responses against the application's
// OpenAPI document.
//
// PHP equivalent: League\OpenAPIValidation\PSR15\ValidationMiddleware.
func Middleware(opts ...MiddlewareOption) web.Middleware {
	mc := middlewareConfig{}
	for _, opt := range opts {
		if opt != nil {
			opt(&mc)
		}
	}

	return web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
		svc := mc.service
		if svc == nil {
			svc = From(r.Context())
		}
		if svc == nil || svc.config.SkipValidation {
			return next(r)
		}

		valReqs := svc.config.ValidateRequests
		if mc.validateRequests != nil {
			valReqs = *mc.validateRequests
		}
		valResps := svc.config.ValidateResponses
		if mc.validateResponses != nil {
			valResps = *mc.validateResponses
		}
		errHandler := mc.errorHandler
		if errHandler == nil {
			errHandler = svc.config.ErrorHandler
		}
		if errHandler == nil {
			errHandler = defaultLaravelErrorHandler
		}

		var (
			matched openapivalidator.OperationAddress
			hasOp   bool
		)

		if valReqs && svc.reqVal != nil {
			addr, err := svc.reqVal.Validate(r.Request)
			if err != nil {
				return errHandler(r, &openapivalidator.ValidationError{
					Sentinel: openapivalidator.ErrInvalidRequestMessage,
					Part:     openapivalidator.PartRequest,
					Address:  addr,
					Message:  "Request message failed validation",
					Cause:    err,
				})
			}
			matched = addr
			hasOp = true
		} else if valResps && svc.doc != nil {
			matches := openapivalidator.NewPathFinder(svc.doc, r.URL.String(), r.Method).Search()
			if len(matches) == 0 {
				return errHandler(r, &openapivalidator.ValidationError{
					Sentinel: openapivalidator.ErrInvalidRequestMessage,
					Part:     openapivalidator.PartRequest,
					Address:  openapivalidator.NewOperationAddress(r.URL.Path, r.Method),
					Message:  "Request message failed validation",
					Cause: &openapivalidator.ValidationError{
						Sentinel: openapivalidator.ErrNoOperation,
						Part:     openapivalidator.PartRouting,
						Address:  openapivalidator.NewOperationAddress(r.URL.Path, r.Method),
						Message:  fmt.Sprintf("OpenAPI spec contains no such operation [%s,%s]", r.URL.Path, r.Method),
					},
				})
			}
			matched = matches[0]
			hasOp = true
		}

		res := next(r)
		if !valResps || !hasOp || svc.respVal == nil || res == nil {
			return res
		}

		if int64(len(res.Body)) > svc.config.Limits.MaxBodyBytes {
			return errHandler(r, &openapivalidator.ValidationError{
				Sentinel: openapivalidator.ErrInvalidResponseMessage,
				Part:     openapivalidator.PartResponse,
				Address:  matched,
				Message:  "Response message failed validation",
				Cause:    fmt.Errorf("%w: response body exceeds MaxBodyBytes (%d)", openapivalidator.ErrLimitExceeded, svc.config.Limits.MaxBodyBytes),
			})
		}

		httpResp := webResponseToHTTP(res)
		if err := svc.respVal.Validate(matched, httpResp); err != nil {
			return errHandler(r, &openapivalidator.ValidationError{
				Sentinel: openapivalidator.ErrInvalidResponseMessage,
				Part:     openapivalidator.PartResponse,
				Address:  matched,
				Message:  "Response message failed validation",
				Cause:    err,
			})
		}
		return res
	})
}

func webResponseToHTTP(res *web.Response) *http.Response {
	status := res.Status
	if status == 0 {
		status = http.StatusOK
	}
	hdr := make(http.Header)
	if res.Header != nil {
		hdr = res.Header.Clone()
	}
	for _, c := range res.Cookies() {
		if c != nil {
			hdr.Add("Set-Cookie", c.String())
		}
	}
	return &http.Response{
		StatusCode: status,
		Header:     hdr,
		Body:       io.NopCloser(bytes.NewReader(res.Body)),
	}
}

func defaultLaravelErrorHandler(_ *web.Request, err error) *web.Response {
	return web.JSON(map[string]string{
		"message": openapivalidator.PublicMessageForError(err),
	}).WithStatus(openapivalidator.HTTPStatusForError(err))
}
