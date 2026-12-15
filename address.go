package openapivalidator

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

var pathPlaceholderRe = regexp.MustCompile(`\{[^}]+\}`)

// OperationAddress identifies an OpenAPI operation by its path template and
// HTTP method (lowercase, such as "get" or "post").
//
// PHP equivalent: League\OpenAPIValidation\PSR7\OperationAddress.
type OperationAddress struct {
	Path   string
	Method string
}

// NewOperationAddress creates an [OperationAddress] with method normalized to
// lowercase.
//
// PHP equivalent: new League\OpenAPIValidation\PSR7\OperationAddress($path, $method).
func NewOperationAddress(path, method string) OperationAddress {
	return OperationAddress{
		Path:   path,
		Method: strings.ToLower(method),
	}
}

// String formats the address as "Request [method path]".
//
// PHP equivalent: OperationAddress::__toString.
func (a OperationAddress) String() string {
	return fmt.Sprintf("Request [%s %s]", strings.ToLower(a.Method), a.Path)
}

// HasPlaceholders reports whether the path contains at least one `{param}`
// placeholder.
//
// PHP equivalent: OperationAddress::hasPlaceholders.
func (a OperationAddress) HasPlaceholders() bool {
	return a.CountPlaceholders() > 0
}

// CountPlaceholders returns the number of `{param}` placeholders in the path.
//
// PHP equivalent: OperationAddress::countPlaceholders.
func (a OperationAddress) CountPlaceholders() int {
	return len(pathPlaceholderRe.FindAllStringIndex(a.Path, -1))
}

// CountExactMatchParts returns how many slash-separated segments match
// comparisonPath verbatim.
//
// PHP equivalent: OperationAddress::countExactMatchParts.
func (a OperationAddress) CountExactMatchParts(comparisonPath string) int {
	cmpParts := strings.Split(strings.Trim(comparisonPath, "/"), "/")
	pathParts := strings.Split(strings.Trim(a.Path, "/"), "/")
	exact := 0
	for i, part := range cmpParts {
		if i < len(pathParts) && part == pathParts[i] {
			exact++
		}
	}
	return exact
}

// IsPathMatchesSpec reports whether concrete request path matches OpenAPI
// template specPath (with an optional trailing slash).
//
// PHP equivalent: OperationAddress::isPathMatchesSpec.
func IsPathMatchesSpec(specPath, path string) bool {
	pattern, err := buildMatchPattern(specPath, true)
	if err != nil {
		return false
	}
	return pattern.MatchString(path)
}

// ParseParams extracts `{param}` values from a concrete URL or path according to
// a's template using a full-path anchored match. Returns [ErrInvalidSchema] if
// braces in a.Path are unbalanced, or [ErrInvalidPath] if rawURL does not match
// the template.
//
// PHP equivalent: OperationAddress::parseParams.
func (a OperationAddress) ParseParams(rawURL string) (map[string]string, error) {
	return a.parseParamsWithServerPrefix(rawURL, "")
}

// parseParamsWithServerPrefix extracts operation `{param}` values from rawURL
// while matching an optional server base path prefix (which may itself contain
// server variables like `{version}`) in a single full-path anchored match.
func (a OperationAddress) parseParamsWithServerPrefix(rawURL, serverBasePath string) (map[string]string, error) {
	targetPath := extractURIPath(rawURL)

	re, paramNames, err := buildAnchoredParamPattern(serverBasePath, a.Path)
	if err != nil {
		return nil, err
	}

	matches := re.FindStringSubmatch(targetPath)
	if matches == nil {
		return nil, &ValidationError{
			Sentinel: ErrInvalidPath,
			Part:     PartPath,
			Address:  a,
			Message:  fmt.Sprintf("Unable to parse path against the pattern '%s' for %s", a.Path, a),
		}
	}

	parsed := make(map[string]string, len(paramNames))
	for i, name := range paramNames {
		if i+1 < len(matches) {
			unescaped, err := url.PathUnescape(matches[i+1])
			if err != nil {
				return nil, &ValidationError{
					Sentinel:  ErrInvalidPath,
					Part:      PartPath,
					Address:   a,
					Parameter: name,
					Message:   fmt.Sprintf(`Malformed percent-encoding for path parameter "%s" for %s`, name, a),
				}
			}
			parsed[name] = unescaped
		}
	}
	return parsed, nil
}

func buildMatchPattern(specPath string, anchorStart bool) (*regexp.Regexp, error) {
	var sb strings.Builder
	if anchorStart {
		sb.WriteByte('^')
	}
	last := 0
	for _, loc := range pathPlaceholderRe.FindAllStringIndex(specPath, -1) {
		sb.WriteString(regexp.QuoteMeta(specPath[last:loc[0]]))
		sb.WriteString(`[^/]+`)
		last = loc[1]
	}
	sb.WriteString(regexp.QuoteMeta(specPath[last:]))
	sb.WriteString(`/?$`)
	return regexp.Compile(sb.String())
}

func buildAnchoredParamPattern(serverBasePath, tmpl string) (*regexp.Regexp, []string, error) {
	var (
		sb         strings.Builder
		paramNames []string
		inParam    bool
		paramStart int
	)

	sb.WriteByte('^')

	// Emit optional server base prefix (non-capturing for server template vars).
	base := strings.TrimRight(serverBasePath, "/")
	if base != "" {
		last := 0
		for _, loc := range pathPlaceholderRe.FindAllStringIndex(base, -1) {
			sb.WriteString(regexp.QuoteMeta(base[last:loc[0]]))
			sb.WriteString(`[^/]+`)
			last = loc[1]
		}
		sb.WriteString(regexp.QuoteMeta(base[last:]))
	}

	// Ensure leading slash before relative operation path when server base is present.
	opTmpl := tmpl
	if base != "" && !strings.HasPrefix(opTmpl, "/") {
		sb.WriteByte('/')
	}

	for i := 0; i < len(opTmpl); i++ {
		switch opTmpl[i] {
		case '{':
			if inParam {
				return nil, nil, newInvalidSchemaError(fmt.Sprintf("Braces in path '%s' are not balanced.", tmpl), nil)
			}
			inParam = true
			paramStart = i + 1
		case '}':
			if !inParam {
				return nil, nil, newInvalidSchemaError(fmt.Sprintf("Braces in path '%s' are not balanced.", tmpl), nil)
			}
			name := opTmpl[paramStart:i]
			if name == "" {
				return nil, nil, newInvalidSchemaError(fmt.Sprintf("Braces in path '%s' are not balanced.", tmpl), nil)
			}
			sb.WriteString(`([^/]+)`)
			paramNames = append(paramNames, name)
			inParam = false
		default:
			if !inParam {
				sb.WriteString(regexp.QuoteMeta(opTmpl[i : i+1]))
			}
		}
	}

	if inParam {
		return nil, nil, newInvalidSchemaError(fmt.Sprintf("Braces in path '%s' are not balanced.", tmpl), nil)
	}

	sb.WriteString(`/?$`)

	re, err := regexp.Compile(sb.String())
	if err != nil {
		return nil, nil, newInvalidSchemaError(fmt.Sprintf("Invalid path pattern '%s': %v", tmpl, err), err)
	}
	return re, paramNames, nil
}

// ResponseAddress identifies a specific operation response by path, method, and
// HTTP status code.
//
// PHP equivalent: League\OpenAPIValidation\PSR7\ResponseAddress.
type ResponseAddress struct {
	OperationAddress
	ResponseCode int
}

// NewResponseAddress creates a [ResponseAddress].
//
// PHP equivalent: new League\OpenAPIValidation\PSR7\ResponseAddress($path, $method, $code).
func NewResponseAddress(path, method string, statusCode int) ResponseAddress {
	return ResponseAddress{
		OperationAddress: NewOperationAddress(path, method),
		ResponseCode:     statusCode,
	}
}

// String formats the address as "Response [method path status]".
//
// PHP equivalent: ResponseAddress::__toString.
func (a ResponseAddress) String() string {
	return fmt.Sprintf("Response [%s %s %d]", strings.ToLower(a.Method), a.Path, a.ResponseCode)
}

// CallbackAddress identifies an OpenAPI callback operation.
//
// PHP equivalent: League\OpenAPIValidation\PSR7\CallbackAddress.
type CallbackAddress struct {
	OperationAddress
	CallbackName   string
	CallbackMethod string
}

// NewCallbackAddress creates a [CallbackAddress].
//
// PHP equivalent: new League\OpenAPIValidation\PSR7\CallbackAddress($path, $method, $name, $cbMethod).
func NewCallbackAddress(path, method, callbackName, callbackMethod string) CallbackAddress {
	return CallbackAddress{
		OperationAddress: NewOperationAddress(path, method),
		CallbackName:     callbackName,
		CallbackMethod:   strings.ToLower(callbackMethod),
	}
}

// String formats the callback address.
func (a CallbackAddress) String() string {
	return fmt.Sprintf("Callback [%s %s %s %s]", strings.ToLower(a.Method), a.Path, a.CallbackName, strings.ToLower(a.CallbackMethod))
}

// CallbackResponseAddress identifies a response to an OpenAPI callback.
//
// PHP equivalent: League\OpenAPIValidation\PSR7\CallbackResponseAddress.
type CallbackResponseAddress struct {
	CallbackAddress
	ResponseCode int
}

// NewCallbackResponseAddress creates a [CallbackResponseAddress].
func NewCallbackResponseAddress(path, method, callbackName, callbackMethod string, statusCode int) CallbackResponseAddress {
	return CallbackResponseAddress{
		CallbackAddress: NewCallbackAddress(path, method, callbackName, callbackMethod),
		ResponseCode:    statusCode,
	}
}

// String formats the callback response address.
func (a CallbackResponseAddress) String() string {
	return fmt.Sprintf("Callback Response [%s %s %s %s %d]", strings.ToLower(a.Method), a.Path, a.CallbackName, strings.ToLower(a.CallbackMethod), a.ResponseCode)
}
