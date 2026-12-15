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
// comparisonPath verbatim (decoding percent-encoded path segments so matching
// aligns with Go's net/http ServeMux).
//
// PHP equivalent: OperationAddress::countExactMatchParts.
func (a OperationAddress) CountExactMatchParts(comparisonPath string) int {
	cmpParts := splitPathSegments(comparisonPath)
	pathParts := splitPathSegments(a.Path)
	exact := 0
	for i, rawPart := range cmpParts {
		decPart, err := url.PathUnescape(rawPart)
		if err != nil {
			continue
		}
		if i < len(pathParts) && decPart == pathParts[i] {
			exact++
		}
	}
	return exact
}

// IsPathMatchesSpec reports whether concrete request path matches OpenAPI
// template specPath (with an optional trailing slash), matching segment
// boundaries on the escaped path and comparing decoded segment values
// consistently with Go's net/http ServeMux.
//
// PHP equivalent: OperationAddress::isPathMatchesSpec.
func IsPathMatchesSpec(specPath, path string) bool {
	return matchPathSegments(specPath, path, true)
}

// ParseParams extracts `{param}` values from a concrete URL or path according to
// a's template using a full-path anchored segment match. Returns
// [ErrInvalidSchema] if braces in a.Path are unbalanced, or [ErrInvalidPath] if
// rawURL does not match the template.
//
// PHP equivalent: OperationAddress::parseParams.
func (a OperationAddress) ParseParams(rawURL string) (map[string]string, error) {
	return a.parseParamsWithServerPrefix(rawURL, "")
}

// parseParamsWithServerPrefix extracts operation `{param}` values from rawURL
// while matching an optional server base path prefix (which may itself contain
// server variables like `{version}`) in a single full-path anchored segment
// match.
func (a OperationAddress) parseParamsWithServerPrefix(rawURL, serverBasePath string) (map[string]string, error) {
	if err := validateBalancedBraces(a.Path); err != nil {
		return nil, err
	}
	targetPath := extractURIPath(rawURL)

	baseSegs := splitPathSegments(strings.TrimRight(serverBasePath, "/"))
	opSegs := splitPathSegments(a.Path)
	reqSegs := splitPathSegments(targetPath)

	if len(reqSegs) != len(baseSegs)+len(opSegs) {
		return nil, &ValidationError{
			Sentinel: ErrInvalidPath,
			Part:     PartPath,
			Address:  a,
			Message:  fmt.Sprintf("Unable to parse path against the pattern '%s' for %s", a.Path, a),
		}
	}

	// Verify server base path segments first (non-capturing).
	for i, baseSeg := range baseSegs {
		decReq, err := url.PathUnescape(reqSegs[i])
		if err != nil || !matchSingleSegment(baseSeg, decReq) {
			return nil, &ValidationError{
				Sentinel: ErrInvalidPath,
				Part:     PartPath,
				Address:  a,
				Message:  fmt.Sprintf("Unable to parse path against the pattern '%s' for %s", a.Path, a),
			}
		}
	}

	parsed := make(map[string]string)
	for i, opSeg := range opSegs {
		decReq, err := url.PathUnescape(reqSegs[len(baseSegs)+i])
		if err != nil {
			return nil, &ValidationError{
				Sentinel: ErrInvalidPath,
				Part:     PartPath,
				Address:  a,
				Message:  fmt.Sprintf("Malformed percent-encoding in path for %s", a),
			}
		}
		segRe, paramNames, err := buildSegmentParamPattern(opSeg, a.Path)
		if err != nil {
			return nil, err
		}
		matches := segRe.FindStringSubmatch(decReq)
		if matches == nil {
			return nil, &ValidationError{
				Sentinel: ErrInvalidPath,
				Part:     PartPath,
				Address:  a,
				Message:  fmt.Sprintf("Unable to parse path against the pattern '%s' for %s", a.Path, a),
			}
		}
		for j, name := range paramNames {
			if j+1 < len(matches) {
				parsed[name] = matches[j+1]
			}
		}
	}

	return parsed, nil
}

func splitPathSegments(p string) []string {
	trimmed := strings.TrimSuffix(p, "/")
	if trimmed == "" {
		return nil
	}
	trimmed = strings.TrimPrefix(trimmed, "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

func matchPathSegments(specPath, rawPath string, anchorStart bool) bool {
	specSegs := splitPathSegments(specPath)
	reqSegs := splitPathSegments(rawPath)
	if anchorStart {
		if len(specSegs) != len(reqSegs) {
			return false
		}
	} else {
		if len(reqSegs) < len(specSegs) {
			return false
		}
		reqSegs = reqSegs[len(reqSegs)-len(specSegs):]
	}
	for i, specSeg := range specSegs {
		decReq, err := url.PathUnescape(reqSegs[i])
		if err != nil {
			return false
		}
		if !matchSingleSegment(specSeg, decReq) {
			return false
		}
	}
	return true
}

func matchSingleSegment(specSeg, decReqSeg string) bool {
	if decReqSeg == "" {
		return specSeg == ""
	}
	if !strings.ContainsRune(specSeg, '{') {
		return specSeg == decReqSeg
	}
	var sb strings.Builder
	sb.WriteByte('^')
	last := 0
	for _, loc := range pathPlaceholderRe.FindAllStringIndex(specSeg, -1) {
		sb.WriteString(regexp.QuoteMeta(specSeg[last:loc[0]]))
		sb.WriteString(`.+`)
		last = loc[1]
	}
	sb.WriteString(regexp.QuoteMeta(specSeg[last:]))
	sb.WriteByte('$')
	re, err := regexp.Compile(sb.String())
	if err != nil {
		return false
	}
	return re.MatchString(decReqSeg)
}

func validateBalancedBraces(tmpl string) error {
	inParam := false
	paramStart := 0
	for i := 0; i < len(tmpl); i++ {
		switch tmpl[i] {
		case '{':
			if inParam {
				return newInvalidSchemaError(fmt.Sprintf("Braces in path '%s' are not balanced.", tmpl), nil)
			}
			inParam = true
			paramStart = i + 1
		case '}':
			if !inParam {
				return newInvalidSchemaError(fmt.Sprintf("Braces in path '%s' are not balanced.", tmpl), nil)
			}
			if i == paramStart {
				return newInvalidSchemaError(fmt.Sprintf("Braces in path '%s' are not balanced.", tmpl), nil)
			}
			inParam = false
		}
	}
	if inParam {
		return newInvalidSchemaError(fmt.Sprintf("Braces in path '%s' are not balanced.", tmpl), nil)
	}
	return nil
}

func buildSegmentParamPattern(seg, fullTmpl string) (*regexp.Regexp, []string, error) {
	var (
		sb         strings.Builder
		paramNames []string
		inParam    bool
		paramStart int
	)

	sb.WriteByte('^')
	for i := 0; i < len(seg); i++ {
		switch seg[i] {
		case '{':
			if inParam {
				return nil, nil, newInvalidSchemaError(fmt.Sprintf("Braces in path '%s' are not balanced.", fullTmpl), nil)
			}
			inParam = true
			paramStart = i + 1
		case '}':
			if !inParam {
				return nil, nil, newInvalidSchemaError(fmt.Sprintf("Braces in path '%s' are not balanced.", fullTmpl), nil)
			}
			name := seg[paramStart:i]
			if name == "" {
				return nil, nil, newInvalidSchemaError(fmt.Sprintf("Braces in path '%s' are not balanced.", fullTmpl), nil)
			}
			sb.WriteString(`(.+)`)
			paramNames = append(paramNames, name)
			inParam = false
		default:
			if !inParam {
				sb.WriteString(regexp.QuoteMeta(seg[i : i+1]))
			}
		}
	}
	if inParam {
		return nil, nil, newInvalidSchemaError(fmt.Sprintf("Braces in path '%s' are not balanced.", fullTmpl), nil)
	}
	sb.WriteByte('$')
	re, err := regexp.Compile(sb.String())
	if err != nil {
		return nil, nil, newInvalidSchemaError(fmt.Sprintf("Invalid path pattern '%s': %v", fullTmpl, err), err)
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
