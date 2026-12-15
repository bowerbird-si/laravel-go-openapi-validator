package openapivalidator

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

// validateSecurity validates OpenAPI security requirements (OR across array
// items, AND across scheme names within each requirement) for a server request.
//
// Only wire-format syntax and unambiguous presence are verified for supported
// schemes (http basic/bearer and apiKey in header/query/cookie); cryptographic
// verification and authorization belong to the application. Security error
// messages never include raw Authorization, API key, or cookie credential
// values.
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

	// Validate every declared scheme reference across all OR alternatives before
	// evaluating any branch so an earlier matching branch cannot mask an
	// undefined or unsupported scheme declaration.
	for _, requirement := range securitySpecs {
		names := make([]string, 0, len(requirement))
		for name := range requirement {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, schemeName := range names {
			scheme, ok := schemes[schemeName]
			if !ok || scheme == nil {
				return newInvalidSchemaError(fmt.Sprintf("Mentioned security scheme '%s' not found in the given spec", schemeName), nil)
			}
			if err := validateSecuritySchemeDefinition(schemeName, scheme); err != nil {
				return err
			}
		}
	}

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
		if err := validateSecuritySchemeDefinition(schemeName, scheme); err != nil {
			return err
		}
		var err error
		switch scheme.Type {
		case "http":
			err = validateHTTPSecurityScheme(addr, req, scheme)
		case "apiKey":
			err = validateAPIKeySecurityScheme(addr, req, scheme, limits)
		default:
			return newInvalidSchemaError(fmt.Sprintf("unsupported security scheme type %q for %q", scheme.Type, schemeName), nil)
		}
		if err != nil {
			if errors.Is(err, ErrInvalidSchema) || errors.Is(err, ErrLimitExceeded) {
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
	if len(vals) > 1 {
		return &ValidationError{
			Sentinel: ErrInvalidSecurity,
			Part:     PartSecurity,
			Address:  addr,
			Header:   "Authorization",
			Message:  fmt.Sprintf(`Ambiguous multiple "Authorization" headers for %s`, addr),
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
		encoded := headerVal[len("Basic "):]
		if !isValidBasicCredentials(encoded) {
			return &ValidationError{
				Sentinel: ErrInvalidSecurity,
				Part:     PartSecurity,
				Address:  addr,
				Header:   "Authorization",
				Message:  fmt.Sprintf(`Header "Authorization" contains malformed Basic credentials for %s`, addr),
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
		token := headerVal[len("Bearer "):]
		if !isValidBearerToken(token) {
			return &ValidationError{
				Sentinel: ErrInvalidSecurity,
				Part:     PartSecurity,
				Address:  addr,
				Header:   "Authorization",
				Message:  fmt.Sprintf(`Header "Authorization" contains malformed Bearer token for %s`, addr),
			}
		}
	default:
		return newInvalidSchemaError(fmt.Sprintf("unsupported HTTP security scheme %q", scheme.Scheme), nil)
	}
	return nil
}

func isValidBasicCredentials(encoded string) bool {
	if encoded == "" {
		return false
	}
	for i := 0; i < len(encoded); i++ {
		c := encoded[i]
		if c <= 0x20 || c >= 0x7f {
			return false
		}
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return false
	}
	return bytes.IndexByte(decoded, ':') >= 0
}

func isValidBearerToken(token string) bool {
	if token == "" {
		return false
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		// Visible ASCII without whitespace or control characters (RFC 6750 / 9110).
		if c <= 0x20 || c >= 0x7f {
			return false
		}
	}
	return true
}

func validateAPIKeySecurityScheme(addr OperationAddress, req *http.Request, scheme *SecurityScheme, limits Limits) error {
	switch scheme.In {
	case "query":
		var rawQuery string
		if req.URL != nil {
			rawQuery = req.URL.RawQuery
		}
		val, found, ambiguous, err := findSingleQueryAPIKey(rawQuery, scheme.Name, limits)
		if err != nil {
			return err
		}
		if !found {
			return &ValidationError{
				Sentinel:  ErrInvalidQueryArgs,
				Part:      PartQuery,
				Address:   addr,
				Parameter: scheme.Name,
				Message:   fmt.Sprintf(`Missing required argument "%s" for %s`, scheme.Name, addr),
			}
		}
		if ambiguous || strings.TrimSpace(val) == "" {
			return &ValidationError{
				Sentinel:  ErrInvalidSecurity,
				Part:      PartSecurity,
				Address:   addr,
				Parameter: scheme.Name,
				Message:   fmt.Sprintf(`API key query parameter "%s" is empty or ambiguous for %s`, scheme.Name, addr),
			}
		}
	case "header":
		vals := req.Header.Values(scheme.Name)
		if len(vals) == 0 {
			return &ValidationError{
				Sentinel: ErrInvalidHeaders,
				Part:     PartHeaders,
				Address:  addr,
				Header:   scheme.Name,
				Message:  fmt.Sprintf(`Missing required header "%s" for %s`, scheme.Name, addr),
			}
		}
		if len(vals) > 1 || strings.TrimSpace(vals[0]) == "" {
			return &ValidationError{
				Sentinel: ErrInvalidSecurity,
				Part:     PartSecurity,
				Address:  addr,
				Header:   scheme.Name,
				Message:  fmt.Sprintf(`API key header "%s" is empty or ambiguous for %s`, scheme.Name, addr),
			}
		}
	case "cookie":
		val, found, ambiguous, err := findSingleCookieAPIKey(req.Header, scheme.Name, limits)
		if err != nil {
			return err
		}
		if !found {
			return &ValidationError{
				Sentinel: ErrInvalidCookies,
				Part:     PartCookies,
				Address:  addr,
				Cookie:   scheme.Name,
				Message:  fmt.Sprintf(`Missing required cookie "%s" for %s`, scheme.Name, addr),
			}
		}
		if ambiguous || strings.TrimSpace(val) == "" {
			return &ValidationError{
				Sentinel: ErrInvalidSecurity,
				Part:     PartSecurity,
				Address:  addr,
				Cookie:   scheme.Name,
				Message:  fmt.Sprintf(`API key cookie "%s" is empty or ambiguous for %s`, scheme.Name, addr),
			}
		}
	default:
		return newInvalidSchemaError(fmt.Sprintf("unsupported apiKey location %q", scheme.In), nil)
	}
	return nil
}
