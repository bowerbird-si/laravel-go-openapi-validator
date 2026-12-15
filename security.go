package openapivalidator

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

// validateSecurity validates OpenAPI security requirements (OR across array
// items, AND across scheme names within each requirement) for a server request.
//
// Security error messages never include raw Authorization, API key, or cookie
// credential values.
//
// PHP equivalent: League\OpenAPIValidation\PSR7\Validators\SecurityValidator.
func validateSecurity(finder *SpecFinder, addr OperationAddress, req *http.Request, limits Limits) error {
	securitySpecs, err := finder.FindSecuritySpecs(addr)
	if err != nil {
		return err
	}
	if len(securitySpecs) == 0 {
		return nil
	}

	schemes := finder.FindSecuritySchemes()

	// OR-union across requirement entries.
	for _, requirement := range securitySpecs {
		if len(requirement) == 0 {
			// Empty security object `{}` explicitly allows anonymous access.
			return nil
		}
		err := validateSecurityRequirement(addr, req, requirement, schemes, limits)
		if err == nil {
			return nil
		}
		if errors.Is(err, ErrInvalidSchema) || errors.Is(err, ErrLimitExceeded) {
			return err
		}
	}

	return &ValidationError{
		Sentinel: ErrInvalidSecurity,
		Part:     PartSecurity,
		Address:  addr,
		Message:  fmt.Sprintf("None of security schemas did match for %s", addr),
	}
}

func validateSecurityRequirement(
	addr OperationAddress,
	req *http.Request,
	requirement SecurityRequirement,
	schemes map[string]*SecurityScheme,
	limits Limits,
) error {
	names := make([]string, 0, len(requirement))
	for name := range requirement {
		names = append(names, name)
	}
	sort.Strings(names)

	// AND-union across all scheme names in one requirement object.
	for _, schemeName := range names {
		scheme, ok := schemes[schemeName]
		if !ok || scheme == nil {
			return newInvalidSchemaError(fmt.Sprintf("Mentioned security scheme '%s' not found in the given spec", schemeName), nil)
		}
		var err error
		switch scheme.Type {
		case "http":
			err = validateHTTPSecurityScheme(addr, req, scheme)
		case "apiKey":
			err = validateAPIKeySecurityScheme(addr, req, scheme, limits)
		}
		if err != nil {
			if errors.Is(err, ErrLimitExceeded) {
				return err
			}
			return &ValidationError{
				Sentinel:       ErrInvalidSecurity,
				Part:           PartSecurity,
				Address:        addr,
				SecurityScheme: schemeName,
				Message:        fmt.Sprintf(`Security schema "%s" did not match for %s`, schemeName, addr),
				Cause:          err,
			}
		}
	}

	return nil
}

func validateHTTPSecurityScheme(addr OperationAddress, req *http.Request, scheme *SecurityScheme) error {
	vals := req.Header.Values("Authorization")
	if len(vals) == 0 {
		return &ValidationError{
			Sentinel: ErrInvalidHeaders,
			Part:     PartHeaders,
			Address:  addr,
			Header:   "Authorization",
			Message:  fmt.Sprintf(`Missing required header "Authorization" for %s`, addr),
		}
	}
	headerVal := vals[0]
	switch strings.ToLower(scheme.Scheme) {
	case "basic":
		if !strings.HasPrefix(headerVal, "Basic ") {
			return &ValidationError{
				Sentinel: ErrInvalidSecurity,
				Part:     PartSecurity,
				Address:  addr,
				Header:   "Authorization",
				Message:  fmt.Sprintf(`Header "Authorization" does not match expected Basic auth scheme for %s`, addr),
			}
		}
	case "bearer":
		if !strings.HasPrefix(headerVal, "Bearer ") {
			return &ValidationError{
				Sentinel: ErrInvalidSecurity,
				Part:     PartSecurity,
				Address:  addr,
				Header:   "Authorization",
				Message:  fmt.Sprintf(`Header "Authorization" does not match expected Bearer auth scheme for %s`, addr),
			}
		}
	}
	return nil
}

func validateAPIKeySecurityScheme(addr OperationAddress, req *http.Request, scheme *SecurityScheme, limits Limits) error {
	switch scheme.In {
	case "query":
		var rawQuery string
		if req.URL != nil {
			rawQuery = req.URL.RawQuery
		}
		params, err := parsePHPQuery(rawQuery, limits)
		if err != nil {
			return err
		}
		if _, exists := params[scheme.Name]; !exists {
			return &ValidationError{
				Sentinel:  ErrInvalidQueryArgs,
				Part:      PartQuery,
				Address:   addr,
				Parameter: scheme.Name,
				Message:   fmt.Sprintf(`Missing required argument "%s" for %s`, scheme.Name, addr),
			}
		}
	case "header":
		if len(req.Header.Values(scheme.Name)) == 0 {
			return &ValidationError{
				Sentinel: ErrInvalidHeaders,
				Part:     PartHeaders,
				Address:  addr,
				Header:   scheme.Name,
				Message:  fmt.Sprintf(`Missing required header "%s" for %s`, scheme.Name, addr),
			}
		}
	case "cookie":
		cookies := parseCookieHeader(req.Header)
		if _, exists := cookies[scheme.Name]; !exists {
			return &ValidationError{
				Sentinel: ErrInvalidCookies,
				Part:     PartCookies,
				Address:  addr,
				Cookie:   scheme.Name,
				Message:  fmt.Sprintf(`Missing required cookie "%s" for %s`, scheme.Name, addr),
			}
		}
	}
	return nil
}
