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
					Address:  openapivalidator.NewOperationAddress("", r.Method),
					Message:  "Request message failed validation",
					Cause: &openapivalidator.ValidationError{
						Sentinel: openapivalidator.ErrNoOperation,
						Part:     openapivalidator.PartRouting,
						Address:  openapivalidator.NewOperationAddress("", r.Method),
						Message:  fmt.Sprintf("OpenAPI spec contains no matching operation for method %s", r.Method),
					},
				})
			}
			if len(matches) > 1 {
				return errHandler(r, &openapivalidator.ValidationError{
					Sentinel: openapivalidator.ErrInvalidRequestMessage,
					Part:     openapivalidator.PartRequest,
					Address:  openapivalidator.NewOperationAddress(r.URL.Path, r.Method),
					Message:  "Request message failed validation",
					Cause: &openapivalidator.ValidationError{
						Sentinel:         openapivalidator.ErrMultipleOperationsMismatch,
						Part:             openapivalidator.PartRouting,
						MatchedAddresses: matches,
						Message:          "Request ambiguously matched multiple OpenAPI operations",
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

		// An unrendered framework error has Cause() != nil without a rendered
		// status or body. Already-rendered error responses (such as web.Abort(404)
		// or validation error responses) carry a concrete status and body and
		// are validated against the documented OpenAPI response for that status.
		if res.Cause() != nil && res.Status == 0 && res.Body == nil {
			return errHandler(r, wrapLaravelResponseError(matched, fmt.Errorf("response carries an unrendered framework error")))
		}

		status := res.Status
		if status == 0 {
			status = http.StatusOK
		}

		respSpec, err := openapivalidator.NewSpecFinder(svc.doc).FindResponseSpec(
			openapivalidator.NewResponseAddress(matched.Path, matched.Method, status),
		)
		if err != nil {
			return errHandler(r, wrapLaravelResponseError(matched, err))
		}

		// In Laravel for Go, web.File, web.Download, web.Stream, web.StreamJSON,
		// web.StreamEvents, and proxies leave res.Body == nil and write directly
		// to the connection later. Fail closed rather than validating an empty
		// stand-in.
		if res.Body == nil && (len(respSpec.Content) > 0 || !isBodilessStatus(status) || hasUnbufferedResponseHeaders(res.Header)) {
			return errHandler(r, wrapLaravelResponseError(
				matched,
				fmt.Errorf("unbuffered file, download, or streaming response cannot be validated when ValidateResponses is enabled"),
			))
		}

		if int64(len(res.Body)) > svc.config.Limits.MaxBodyBytes {
			return errHandler(r, wrapLaravelResponseError(
				matched,
				fmt.Errorf("%w: response body exceeds MaxBodyBytes (%d)", openapivalidator.ErrLimitExceeded, svc.config.Limits.MaxBodyBytes),
			))
		}

		// Snapshot status, headers, body, and cookies before validation and
		// return the materialized buffered snapshot so deferred Then hooks or
		// streams cannot alter the response after it has been validated.
		validated := snapshotBufferedResponse(status, res)
		httpResp := webResponseToHTTP(validated)
		if err := svc.respVal.Validate(matched, httpResp); err != nil {
			return errHandler(r, wrapLaravelResponseError(matched, err))
		}
		return validated
	})
}

func wrapLaravelResponseError(addr openapivalidator.OperationAddress, cause error) error {
	return &openapivalidator.ValidationError{
		Sentinel: openapivalidator.ErrInvalidResponseMessage,
		Part:     openapivalidator.PartResponse,
		Address:  addr,
		Message:  "Response message failed validation",
		Cause:    cause,
	}
}

func isBodilessStatus(status int) bool {
	if status >= 100 && status < 200 {
		return true
	}
	switch status {
	case http.StatusNoContent, http.StatusResetContent, http.StatusNotModified,
		http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	default:
		return false
	}
}

func hasUnbufferedResponseHeaders(hdr http.Header) bool {
	if hdr == nil {
		return false
	}
	return hdr.Get("Content-Type") != "" ||
		hdr.Get("Content-Disposition") != "" ||
		hdr.Get("X-Accel-Buffering") != ""
}

func snapshotBufferedResponse(status int, res *web.Response) *web.Response {
	hdr := make(http.Header)
	if res.Header != nil {
		hdr = res.Header.Clone()
	}
	var body []byte
	if res.Body != nil {
		body = bytes.Clone(res.Body)
	}
	out := &web.Response{
		Status: status,
		Header: hdr,
		Body:   body,
	}
	for _, c := range res.Cookies() {
		if c != nil {
			cp := *c
			out.WithCookie(&cp)
		}
	}
	return out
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
