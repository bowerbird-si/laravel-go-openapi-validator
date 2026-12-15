package openapivalidator

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	jsonMediaTypeRe = regexp.MustCompile(`(?i)^application/.*json$`)
	boolWordRe      = regexp.MustCompile(`(?i)^(true|false)$`)
	intStringRe     = regexp.MustCompile(`^[-+]?[0-9]+$`)
	phpNumberRe     = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)
)

// SerializedParameter deserializes raw string/map/slice parameter values
// according to an OpenAPI Parameter or Header specification (content media
// type, schema type casting, and style/explode serialization).
//
// PHP equivalent: League\OpenAPIValidation\PSR7\Validators\SerializedParameter.
type SerializedParameter struct {
	schema      *Schema
	contentType string
	style       string
	explode     *bool
	in          string
	limits      Limits
}

// NewSerializedParameter creates a [SerializedParameter] directly from a
// schema and optional serialization settings.
func NewSerializedParameter(schema *Schema, contentType, style string, explode *bool, in string, limits Limits) *SerializedParameter {
	return &SerializedParameter{
		schema:      schema,
		contentType: contentType,
		style:       style,
		explode:     explode,
		in:          in,
		limits:      limits,
	}
}

// SerializedParameterFromSpec validates parameter's mutual exclusivity between
// `schema` and single-entry `content`, returning a [SerializedParameter].
//
// PHP equivalent: SerializedParameter::fromSpec.
func SerializedParameterFromSpec(p *Parameter, limits Limits) (*SerializedParameter, error) {
	if p == nil {
		return nil, newInvalidSchemaError("parameter specification is nil", nil)
	}
	if p.Schema != nil {
		if len(p.Content) != 0 {
			return nil, newInvalidSchemaError("parameter cannot define both schema and content", nil)
		}
		return &SerializedParameter{
			schema:  p.Schema,
			style:   p.Style,
			explode: p.Explode,
			in:      p.In,
			limits:  limits,
		}, nil
	}
	if len(p.Content) != 1 {
		return nil, newInvalidSchemaError("parameter without schema must define content with exactly 1 media type", nil)
	}
	for ct, mt := range p.Content {
		var s *Schema
		if mt != nil {
			s = mt.Schema
		}
		return &SerializedParameter{
			schema:      s,
			contentType: ct,
			style:       p.Style,
			explode:     p.Explode,
			in:          p.In,
			limits:      limits,
		}, nil
	}
	return nil, newInvalidSchemaError("parameter has empty content", nil)
}

func serializedParameterFromHeader(h *Header, limits Limits) (*SerializedParameter, error) {
	if h == nil {
		return nil, newInvalidSchemaError("header specification is nil", nil)
	}
	return SerializedParameterFromSpec(&Parameter{
		In:      "header",
		Style:   h.Style,
		Explode: h.Explode,
		Schema:  h.Schema,
		Content: h.Content,
	}, limits)
}

// Schema returns the target [*Schema] for this parameter.
func (sp *SerializedParameter) Schema() *Schema {
	if sp == nil {
		return nil
	}
	return sp.schema
}

// Deserialize converts raw HTTP parameter value into a typed Go value matching
// the parameter's content media type or schema type and serialization style.
//
// PHP equivalent: SerializedParameter::deserialize.
func (sp *SerializedParameter) Deserialize(value any) (any, error) {
	if sp.isJSONContentType() {
		s, ok := value.(string)
		if !ok {
			return nil, newTypeMismatch([]string{"string"}, value)
		}
		decoded, err := decodeJSONData([]byte(s), sp.limits.MaxYAMLDepth)
		if err != nil {
			if errors.Is(err, ErrLimitExceeded) {
				return nil, err
			}
			return nil, newContentTypeMismatch(sp.contentType, s)
		}
		return decoded, nil
	}

	var targetType string
	if sp.schema != nil && len(sp.schema.Types) == 1 {
		targetType = sp.schema.Types[0]
	} else if sp.schema != nil && len(sp.schema.Types) > 1 {
		// OAS 3.1 nullable type array like ["integer", "null"]: pick the non-null type.
		for _, t := range sp.schema.Types {
			if t != "null" {
				targetType = t
				break
			}
		}
	}
	return sp.castToSchemaType(value, targetType, sp.schema, 0)
}

func (sp *SerializedParameter) isJSONContentType() bool {
	return sp.contentType != "" && jsonMediaTypeRe.MatchString(sp.contentType)
}

func (sp *SerializedParameter) castToSchemaType(value any, typ string, schema *Schema, depth int) (any, error) {
	if depth > sp.limits.MaxSchemaDepth {
		return nil, fmt.Errorf("%w: parameter deserialization depth exceeded MaxSchemaDepth (%d)", ErrLimitExceeded, sp.limits.MaxSchemaDepth)
	}
	if typ == "" {
		return value, nil
	}

	switch typ {
	case "boolean":
		if b, ok := value.(bool); ok {
			return b, nil
		}
		if s, ok := scalarToString(value); ok {
			if boolWordRe.MatchString(s) {
				return strings.EqualFold(s, "true"), nil
			}
			if s == "0" || s == "1" {
				return s == "1", nil
			}
		}
	case "number":
		if _, ok := value.(bool); !ok {
			if i, ok := value.(int); ok {
				return int64(i), nil
			}
			if i, ok := value.(int64); ok {
				return i, nil
			}
			if f, ok := value.(float64); ok {
				return f, nil
			}
			if s, ok := value.(string); ok {
				trimmed := strings.TrimSpace(s)
				if phpNumberRe.MatchString(trimmed) {
					if f, err := strconv.ParseFloat(trimmed, 64); err == nil {
						return f, nil
					}
				}
			}
		}
	case "integer":
		if _, ok := value.(bool); !ok {
			if i, ok := value.(int); ok {
				return int64(i), nil
			}
			if i, ok := value.(int64); ok {
				return i, nil
			}
			if s, ok := value.(string); ok {
				if intStringRe.MatchString(s) {
					if i, err := strconv.ParseInt(s, 10, 64); err == nil {
						return i, nil
					}
				}
			}
		}
	case "array":
		switch value.(type) {
		case string, []any, map[string]any:
			return sp.convertToSerializationStyle(value, schema, depth)
		}
	case "object":
		switch value.(type) {
		case map[string]any, []any:
			return sp.convertToSerializationStyle(value, schema, depth)
		}
	}

	return value, nil
}

func (sp *SerializedParameter) convertToSerializationStyle(value any, schema *Schema, depth int) (any, error) {
	if sp.in == "path" {
		return sp.convertForPath(value, schema, depth)
	}
	return sp.convertForQuery(value, schema, depth)
}

func splitBounded(s, sep string, maxItems int) ([]string, error) {
	if maxItems <= 0 {
		maxItems = DefaultLimits().MaxQueryParams
	}
	parts := strings.SplitN(s, sep, maxItems+1)
	if len(parts) > maxItems {
		return nil, fmt.Errorf("%w: delimited parameter exceeded MaxQueryParams (%d)", ErrLimitExceeded, maxItems)
	}
	return parts, nil
}

func (sp *SerializedParameter) convertForPath(value any, schema *Schema, depth int) (any, error) {
	s, ok := value.(string)
	if !ok {
		return nil, newTypeMismatch([]string{"iterable"}, value)
	}
	explode := sp.explode != nil && *sp.explode

	var (
		parts []string
		err   error
	)
	switch sp.style {
	case "", "simple":
		parts, err = splitBounded(s, ",", sp.limits.MaxQueryParams)
	case "label":
		if !strings.HasPrefix(s, ".") {
			return nil, newTypeMismatch([]string{"label-array"}, value)
		}
		rest := s[1:]
		if explode {
			parts, err = splitBounded(rest, ".", sp.limits.MaxQueryParams)
		} else {
			parts, err = splitBounded(rest, ",", sp.limits.MaxQueryParams)
		}
	case "matrix":
		if !strings.HasPrefix(s, ";") {
			return nil, newTypeMismatch([]string{"matrix-array"}, value)
		}
		rest := s[1:]
		if explode {
			var rawParts []string
			rawParts, err = splitBounded(rest, ";", sp.limits.MaxQueryParams)
			if err != nil {
				return nil, err
			}
			parts = make([]string, len(rawParts))
			for i, rp := range rawParts {
				eq := strings.IndexByte(rp, '=')
				if eq < 0 {
					return nil, newTypeMismatch([]string{"matrix-array"}, rawParts)
				}
				parts[i] = rp[eq+1:]
			}
		} else {
			eq := strings.IndexByte(rest, '=')
			if eq < 0 {
				return nil, newTypeMismatch([]string{"matrix-array"}, rest)
			}
			parts, err = splitBounded(rest[eq+1:], ",", sp.limits.MaxQueryParams)
		}
	default:
		return nil, newTypeMismatch([]string{"iterable"}, value)
	}
	if err != nil {
		return nil, err
	}

	var itemType string
	var itemSchema *Schema
	if schema != nil && schema.Items != nil {
		itemSchema = schema.Items
		if len(itemSchema.Types) > 0 {
			itemType = itemSchema.Types[0]
		}
	}
	out := make([]any, len(parts))
	for i, part := range parts {
		casted, err := sp.castToSchemaType(part, itemType, itemSchema, depth+1)
		if err != nil {
			return nil, err
		}
		out[i] = casted
	}
	return out, nil
}

func (sp *SerializedParameter) convertForQuery(value any, schema *Schema, depth int) (any, error) {
	style := sp.style
	explode := sp.explode != nil && *sp.explode

	if style == "form" || style == "spaceDelimited" || style == "pipeDelimited" {
		var items []any
		if !explode {
			if s, ok := value.(string); ok {
				delim := ","
				switch style {
				case "spaceDelimited":
					delim = " "
				case "pipeDelimited":
					delim = "|"
				}
				rawParts, err := splitBounded(s, delim, sp.limits.MaxQueryParams)
				if err != nil {
					return nil, err
				}
				items = make([]any, len(rawParts))
				for i, p := range rawParts {
					items[i] = p
				}
			} else if arr, ok := value.([]any); ok {
				items = arr
			} else {
				return nil, newTypeMismatch([]string{"iterable"}, value)
			}
		} else {
			switch v := value.(type) {
			case []any:
				items = v
			case map[string]any:
				// Associative map treated as iterable in PHP; preserve values in key order.
				keys := sortedMapKeys(v)
				items = make([]any, len(keys))
				for i, k := range keys {
					items[i] = v[k]
				}
			default:
				return nil, newTypeMismatch([]string{"iterable"}, value)
			}
		}

		var itemType string
		var itemSchema *Schema
		if schema != nil && schema.Items != nil {
			itemSchema = schema.Items
			if len(itemSchema.Types) > 0 {
				itemType = itemSchema.Types[0]
			}
		}
		out := make([]any, len(items))
		for i, elem := range items {
			casted, err := sp.castToSchemaType(elem, itemType, itemSchema, depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = casted
		}
		return out, nil
	}

	if schema != nil && style == "deepObject" {
		switch v := value.(type) {
		case map[string]any:
			out := make(map[string]any, len(v))
			for k, elem := range v {
				child := childSchemaFor(schema, k)
				casted, err := sp.castDeepObjectElement(elem, child, depth+1)
				if err != nil {
					return nil, err
				}
				out[k] = casted
			}
			return out, nil
		case []any:
			out := make([]any, len(v))
			for i, elem := range v {
				child := childSchemaFor(schema, strconv.Itoa(i))
				casted, err := sp.castDeepObjectElement(elem, child, depth+1)
				if err != nil {
					return nil, err
				}
				out[i] = casted
			}
			return out, nil
		}
	}

	return value, nil
}

func (sp *SerializedParameter) castDeepObjectElement(elem any, child *Schema, depth int) (any, error) {
	if depth > sp.limits.MaxSchemaDepth {
		return nil, fmt.Errorf("%w: deepObject nesting exceeded MaxSchemaDepth (%d)", ErrLimitExceeded, sp.limits.MaxSchemaDepth)
	}
	switch elem.(type) {
	case map[string]any, []any:
		return sp.convertToSerializationStyle(elem, child, depth)
	default:
		var childType string
		if child != nil && len(child.Types) > 0 {
			childType = child.Types[0]
		}
		return sp.castToSchemaType(elem, childType, child, depth)
	}
}

func childSchemaFor(schema *Schema, key string) *Schema {
	if schema == nil {
		return nil
	}
	if schemaHasType(schema, "object") {
		if prop := schema.Properties[key]; prop != nil {
			return prop
		}
		if schema.AdditionalPropertiesRef != nil {
			return schema.AdditionalPropertiesRef
		}
	}
	if schemaHasType(schema, "array") && schema.Items != nil {
		return schema.Items
	}
	return nil
}

func scalarToString(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case int:
		return strconv.Itoa(x), true
	case int64:
		return strconv.FormatInt(x, 10), true
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), true
	case bool:
		return strconv.FormatBool(x), true
	default:
		return "", false
	}
}

// validateParamMap validates a map of named parameters (query, path, or
// cookies) against their specs, matching PHP ArrayValidator.
func validateParamMap(
	specs map[string]*Parameter,
	values map[string]any,
	sv *SchemaValidator,
	limits Limits,
	onMissing func(name string) error,
	onInvalid func(name string, raw any, cause error) error,
) error {
	specNames := make([]string, 0, len(specs))
	for name := range specs {
		specNames = append(specNames, name)
	}
	sort.Strings(specNames)

	for _, name := range specNames {
		spec := specs[name]
		if spec != nil && spec.Required {
			if _, exists := values[name]; !exists {
				return onMissing(name)
			}
		}
	}

	valNames := make([]string, 0, len(values))
	for name := range values {
		valNames = append(valNames, name)
	}
	sort.Strings(valNames)

	for _, name := range valNames {
		spec, ok := specs[name]
		if !ok || spec == nil {
			continue
		}
		sp, err := SerializedParameterFromSpec(spec, limits)
		if err != nil {
			return err
		}
		rawVal := values[name]
		deser, err := sp.Deserialize(rawVal)
		if err != nil {
			var se *SchemaError
			if errors.As(err, &se) {
				se.hydrateBreadCrumb(NewBreadCrumb(name))
				return onInvalid(name, rawVal, se)
			}
			return err
		}
		if err := sv.Validate(deser, sp.Schema(), NewBreadCrumb(name)); err != nil {
			var se *SchemaError
			if errors.As(err, &se) {
				return onInvalid(name, rawVal, se)
			}
			return err
		}
	}

	return nil
}

var errMalformedPercentEncoding = errors.New("malformed percent-encoding")

// parsePHPQuery parses a URL query string or application/x-www-form-urlencoded
// body into a map[string]any, supporting PHP bracket notation (`a[b][c]=1`,
// `items[]=x&items[]=y`, `items[0]=x`) as well as repeated OpenAPI form keys
// (`id=1&id=2` when style=form explode=true), bounded incrementally by limits.
func parsePHPQuery(raw string, limits Limits) (map[string]any, error) {
	parsed, _, err := parsePHPQueryWithMulti(raw, limits)
	return parsed, err
}

func parsePHPQueryWithMulti(raw string, limits Limits) (map[string]any, map[string][]any, error) {
	result := make(map[string]any)
	rawMulti := make(map[string][]any)
	if raw == "" {
		return result, rawMulti, nil
	}

	maxParams := limits.MaxQueryParams
	if maxParams <= 0 {
		maxParams = DefaultLimits().MaxQueryParams
	}

	count := 0
	rest := raw
	for {
		var pair string
		idx := strings.IndexByte(rest, '&')
		if idx >= 0 {
			pair = rest[:idx]
			rest = rest[idx+1:]
		} else {
			pair = rest
			rest = ""
		}

		count++
		if count > maxParams {
			return nil, nil, fmt.Errorf("%w: query/form parameters exceeded MaxQueryParams (%d)", ErrLimitExceeded, maxParams)
		}

		if pair != "" {
			rawKey, rawVal, _ := strings.Cut(pair, "=")
			key, err := url.QueryUnescape(rawKey)
			if err != nil {
				return nil, nil, errMalformedPercentEncoding
			}
			val, err := url.QueryUnescape(rawVal)
			if err != nil {
				return nil, nil, errMalformedPercentEncoding
			}
			if key != "" {
				if !strings.ContainsRune(key, '[') {
					rawMulti[key] = append(rawMulti[key], val)
				}
				if err := insertBracketKey(result, key, val, limits.MaxSchemaDepth); err != nil {
					return nil, nil, err
				}
			}
		}

		if idx < 0 {
			break
		}
	}

	return normalizePHPContainers(result, 0, limits.MaxSchemaDepth), rawMulti, nil
}

// findSingleQueryAPIKey scans rawQuery incrementally for an unambiguous scalar
// API key parameter without allocating proportional to unbounded separators.
func findSingleQueryAPIKey(rawQuery, targetName string, limits Limits) (val string, found bool, ambiguous bool, err error) {
	if rawQuery == "" {
		return "", false, false, nil
	}
	maxParams := limits.MaxQueryParams
	if maxParams <= 0 {
		maxParams = DefaultLimits().MaxQueryParams
	}

	count := 0
	rest := rawQuery
	bracketPrefix := targetName + "["
	for {
		var pair string
		idx := strings.IndexByte(rest, '&')
		if idx >= 0 {
			pair = rest[:idx]
			rest = rest[idx+1:]
		} else {
			pair = rest
			rest = ""
		}

		count++
		if count > maxParams {
			return "", false, false, fmt.Errorf("%w: query parameters exceeded MaxQueryParams (%d)", ErrLimitExceeded, maxParams)
		}

		if pair != "" {
			rawKey, rawVal, hasEq := strings.Cut(pair, "=")
			key, kErr := url.QueryUnescape(rawKey)
			if kErr != nil {
				return "", false, false, &ValidationError{
					Sentinel: ErrInvalidSecurity,
					Part:     PartSecurity,
					Message:  "Malformed percent-encoding in query parameters",
				}
			}
			v, vErr := url.QueryUnescape(rawVal)
			if vErr != nil {
				return "", false, false, &ValidationError{
					Sentinel: ErrInvalidSecurity,
					Part:     PartSecurity,
					Message:  "Malformed percent-encoding in query parameters",
				}
			}
			switch {
			case key == targetName:
				if found || !hasEq {
					ambiguous = true
				}
				found = true
				val = v
			case strings.HasPrefix(key, bracketPrefix):
				found = true
				ambiguous = true
			}
		}

		if idx < 0 {
			break
		}
	}
	return val, found, ambiguous, nil
}

// phpContainer tracks indexed vs associative entries during PHP-style bracket
// query parsing before converting sequential 0..N-1 containers into []any.
type phpContainer struct {
	entries map[string]any
	nextIdx int
}

func newPHPContainer() *phpContainer {
	return &phpContainer{entries: make(map[string]any)}
}

func insertBracketKey(root map[string]any, key, val string, maxDepth int) error {
	openIdx := strings.IndexByte(key, '[')
	if openIdx < 0 {
		// Plain key without brackets.
		root[key] = val
		return nil
	}

	base := key[:openIdx]
	if base == "" {
		root[key] = val
		return nil
	}

	segments, ok, err := parseBracketSegments(key[openIdx:], maxDepth)
	if err != nil {
		return err
	}
	if !ok {
		root[key] = val
		return nil
	}

	var cur *phpContainer
	if existing, exists := root[base]; exists {
		if c, ok := existing.(*phpContainer); ok {
			cur = c
		} else {
			cur = newPHPContainer()
			root[base] = cur
		}
	} else {
		cur = newPHPContainer()
		root[base] = cur
	}

	for i := 0; i < len(segments); i++ {
		seg := segments[i]
		isLast := i == len(segments)-1
		if seg == "" {
			seg = strconv.Itoa(cur.nextIdx)
			cur.nextIdx++
		} else if n, err := strconv.Atoi(seg); err == nil && n >= cur.nextIdx {
			cur.nextIdx = n + 1
		}

		if isLast {
			cur.entries[seg] = val
			return nil
		}

		next, exists := cur.entries[seg]
		if c, ok := next.(*phpContainer); exists && ok {
			cur = c
		} else {
			c := newPHPContainer()
			cur.entries[seg] = c
			cur = c
		}
	}
	return nil
}

func parseBracketSegments(rest string, maxDepth int) ([]string, bool, error) {
	var segments []string
	i := 0
	for i < len(rest) {
		if rest[i] != '[' {
			return nil, false, nil
		}
		closeIdx := strings.IndexByte(rest[i+1:], ']')
		if closeIdx < 0 {
			return nil, false, nil
		}
		seg := rest[i+1 : i+1+closeIdx]
		segments = append(segments, seg)
		if len(segments) > maxDepth {
			return nil, false, fmt.Errorf("%w: query/form bracket nesting exceeded MaxSchemaDepth (%d)", ErrLimitExceeded, maxDepth)
		}
		i = i + 1 + closeIdx + 1
	}
	return segments, len(segments) > 0, nil
}

func normalizePHPContainers(m map[string]any, depth, maxDepth int) map[string]any {
	if depth > maxDepth {
		return m
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		if c, ok := v.(*phpContainer); ok {
			out[k] = finalizePHPContainer(c, depth+1, maxDepth)
		} else {
			out[k] = v
		}
	}
	return out
}

func finalizePHPContainer(c *phpContainer, depth, maxDepth int) any {
	if depth > maxDepth {
		return c.entries
	}
	// Check if keys are sequential 0..N-1.
	isSeq := len(c.entries) > 0
	for i := 0; i < len(c.entries); i++ {
		if _, ok := c.entries[strconv.Itoa(i)]; !ok {
			isSeq = false
			break
		}
	}
	if isSeq {
		arr := make([]any, len(c.entries))
		for i := 0; i < len(c.entries); i++ {
			v := c.entries[strconv.Itoa(i)]
			if sub, ok := v.(*phpContainer); ok {
				arr[i] = finalizePHPContainer(sub, depth+1, maxDepth)
			} else {
				arr[i] = v
			}
		}
		return arr
	}
	return normalizePHPContainers(c.entries, depth, maxDepth)
}

// parseQueryParamsForSpecs parses query parameters and also supports OpenAPI
// RFC standard repeated query keys (`?id=1&id=2`) for array parameters when no
// bracket notation is used.
func parseQueryParamsForSpecs(rawQuery string, specs map[string]*Parameter, limits Limits) (map[string]any, error) {
	parsed, rawMulti, err := parsePHPQueryWithMulti(rawQuery, limits)
	if err != nil {
		return nil, err
	}
	for name, spec := range specs {
		if spec == nil || spec.Schema == nil || !schemaHasType(spec.Schema, "array") {
			continue
		}
		explode := spec.Explode != nil && *spec.Explode
		if !explode {
			continue
		}
		if vals, ok := rawMulti[name]; ok && len(vals) > 1 {
			parsed[name] = vals
		}
	}
	return parsed, nil
}

// validateRequestHeaders validates HTTP request headers against `in: header` specs.
func validateRequestHeaders(addr OperationAddress, headerSpecs map[string]*Parameter, headers http.Header, sv *SchemaValidator, limits Limits) error {
	names := make([]string, 0, len(headerSpecs))
	for name := range headerSpecs {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		spec := headerSpecs[name]
		vals := headers.Values(name)
		if spec.Required && len(vals) == 0 {
			return &ValidationError{
				Sentinel: ErrInvalidHeaders,
				Part:     PartHeaders,
				Address:  addr,
				Header:   name,
				Message:  fmt.Sprintf(`Missing required header "%s" for %s`, name, addr),
			}
		}
		if len(vals) == 0 {
			continue
		}
		sp, err := SerializedParameterFromSpec(spec, limits)
		if err != nil {
			return err
		}
		for _, hv := range vals {
			deser, err := sp.Deserialize(hv)
			if err != nil {
				var se *SchemaError
				if errors.As(err, &se) {
					return &ValidationError{
						Sentinel: ErrInvalidHeaders,
						Part:     PartHeaders,
						Address:  addr,
						Header:   name,
						Message:  fmt.Sprintf(`Invalid value for header "%s" for %s`, name, addr),
						Cause:    se,
					}
				}
				return err
			}
			if err := sv.Validate(deser, sp.Schema()); err != nil {
				var se *SchemaError
				if errors.As(err, &se) {
					return &ValidationError{
						Sentinel: ErrInvalidHeaders,
						Part:     PartHeaders,
						Address:  addr,
						Header:   name,
						Message:  fmt.Sprintf(`Invalid value for header "%s" for %s`, name, addr),
						Cause:    se,
					}
				}
				return err
			}
		}
	}
	return nil
}

// validateResponseHeaders validates HTTP response headers against Response.Headers.
func validateResponseHeaders(addr OperationAddress, addrStr string, headerSpecs map[string]*Header, headers http.Header, sv *SchemaValidator, limits Limits) error {
	names := make([]string, 0, len(headerSpecs))
	for name := range headerSpecs {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		spec := headerSpecs[name]
		vals := headers.Values(name)
		if spec.Required && len(vals) == 0 {
			return &ValidationError{
				Sentinel: ErrInvalidHeaders,
				Part:     PartHeaders,
				Address:  addr,
				Header:   name,
				Message:  fmt.Sprintf(`Missing required header "%s" for %s`, name, addrStr),
			}
		}
		if len(vals) == 0 {
			continue
		}
		sp, err := serializedParameterFromHeader(spec, limits)
		if err != nil {
			return err
		}
		for _, hv := range vals {
			deser, err := sp.Deserialize(hv)
			if err != nil {
				var se *SchemaError
				if errors.As(err, &se) {
					return &ValidationError{
						Sentinel: ErrInvalidHeaders,
						Part:     PartHeaders,
						Address:  addr,
						Header:   name,
						Message:  fmt.Sprintf(`Invalid value for header "%s" for %s`, name, addrStr),
						Cause:    se,
					}
				}
				return err
			}
			if err := sv.Validate(deser, sp.Schema()); err != nil {
				var se *SchemaError
				if errors.As(err, &se) {
					return &ValidationError{
						Sentinel: ErrInvalidHeaders,
						Part:     PartHeaders,
						Address:  addr,
						Header:   name,
						Message:  fmt.Sprintf(`Invalid value for header "%s" for %s`, name, addrStr),
						Cause:    se,
					}
				}
				return err
			}
		}
	}
	return nil
}

// parseCookieHeader parses Cookie request headers incrementally into a
// map[string]any, requiring `name=value` syntax and bounding cookie count.
func parseCookieHeader(headers http.Header, limits Limits) (map[string]any, error) {
	out := make(map[string]any)
	cookieHeaders := headers.Values("Cookie")
	if len(cookieHeaders) == 0 {
		return out, nil
	}
	maxCookies := limits.MaxQueryParams
	if maxCookies <= 0 {
		maxCookies = DefaultLimits().MaxQueryParams
	}
	count := 0
	for _, hdr := range cookieHeaders {
		rest := hdr
		for {
			var part string
			idx := strings.IndexByte(rest, ';')
			if idx >= 0 {
				part = rest[:idx]
				rest = rest[idx+1:]
			} else {
				part = rest
				rest = ""
			}
			part = strings.TrimSpace(part)
			if part != "" {
				count++
				if count > maxCookies {
					return nil, fmt.Errorf("%w: cookie count exceeded MaxQueryParams (%d)", ErrLimitExceeded, maxCookies)
				}
				name, val, hasEq := strings.Cut(part, "=")
				name = strings.TrimSpace(name)
				if hasEq && name != "" {
					out[name] = val
				}
			}
			if idx < 0 {
				break
			}
		}
	}
	return out, nil
}

// findSingleCookieAPIKey scans Cookie request headers incrementally for an
// unambiguous `name=value` cookie entry.
func findSingleCookieAPIKey(headers http.Header, targetName string, limits Limits) (val string, found bool, ambiguous bool, err error) {
	cookieHeaders := headers.Values("Cookie")
	if len(cookieHeaders) == 0 {
		return "", false, false, nil
	}
	maxCookies := limits.MaxQueryParams
	if maxCookies <= 0 {
		maxCookies = DefaultLimits().MaxQueryParams
	}
	count := 0
	for _, hdr := range cookieHeaders {
		rest := hdr
		for {
			var part string
			idx := strings.IndexByte(rest, ';')
			if idx >= 0 {
				part = rest[:idx]
				rest = rest[idx+1:]
			} else {
				part = rest
				rest = ""
			}
			part = strings.TrimSpace(part)
			if part != "" {
				count++
				if count > maxCookies {
					return "", false, false, fmt.Errorf("%w: cookie count exceeded MaxQueryParams (%d)", ErrLimitExceeded, maxCookies)
				}
				name, v, hasEq := strings.Cut(part, "=")
				name = strings.TrimSpace(name)
				if name == targetName {
					if !hasEq || found {
						ambiguous = true
					}
					// Match Go net/http RFC 6265 cookie-value unquoting so
					// quoted empty values (`name=""`) are treated as empty.
					if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
						v = v[1 : len(v)-1]
					}
					found = true
					val = v
				}
			}
			if idx < 0 {
				break
			}
		}
	}
	return val, found, ambiguous, nil
}

func validateCookies(addr OperationAddress, cookieSpecs map[string]*Parameter, headers http.Header, sv *SchemaValidator, limits Limits) error {
	if len(cookieSpecs) == 0 {
		return nil
	}
	cookies, err := parseCookieHeader(headers, limits)
	if err != nil {
		return err
	}
	return validateParamMap(
		cookieSpecs,
		cookies,
		sv,
		limits,
		func(name string) error {
			return &ValidationError{
				Sentinel: ErrInvalidCookies,
				Part:     PartCookies,
				Address:  addr,
				Cookie:   name,
				Message:  fmt.Sprintf(`Missing required cookie "%s" for %s`, name, addr),
			}
		},
		func(name string, _ any, cause error) error {
			return &ValidationError{
				Sentinel: ErrInvalidCookies,
				Part:     PartCookies,
				Address:  addr,
				Cookie:   name,
				Message:  fmt.Sprintf(`Invalid value for cookie "%s" for %s`, name, addr),
				Cause:    cause,
			}
		},
	)
}

func validateQueryArgs(addr OperationAddress, querySpecs map[string]*Parameter, rawQuery string, sv *SchemaValidator, limits Limits) error {
	if len(querySpecs) == 0 {
		return nil
	}
	parsed, err := parseQueryParamsForSpecs(rawQuery, querySpecs, limits)
	if err != nil {
		if errors.Is(err, errMalformedPercentEncoding) {
			return &ValidationError{
				Sentinel: ErrInvalidQueryArgs,
				Part:     PartQuery,
				Address:  addr,
				Message:  fmt.Sprintf("Malformed percent-encoding in query parameters for %s", addr),
			}
		}
		return err
	}
	return validateParamMap(
		querySpecs,
		parsed,
		sv,
		limits,
		func(name string) error {
			return &ValidationError{
				Sentinel:  ErrInvalidQueryArgs,
				Part:      PartQuery,
				Address:   addr,
				Parameter: name,
				Message:   fmt.Sprintf(`Missing required argument "%s" for %s`, name, addr),
			}
		},
		func(name string, _ any, cause error) error {
			return &ValidationError{
				Sentinel:  ErrInvalidQueryArgs,
				Part:      PartQuery,
				Address:   addr,
				Parameter: name,
				Message:   fmt.Sprintf(`Invalid value for argument "%s" for %s`, name, addr),
				Cause:     cause,
			}
		},
	)
}

func validatePathParams(addr OperationAddress, pathSpecs map[string]*Parameter, rawURI, serverBasePath string, sv *SchemaValidator, limits Limits) error {
	parsedStrings, err := addr.parseParamsWithServerPrefix(rawURI, serverBasePath)
	if err != nil {
		return err
	}
	values := make(map[string]any, len(parsedStrings))
	for k, v := range parsedStrings {
		values[k] = v
	}
	return validateParamMap(
		pathSpecs,
		values,
		sv,
		limits,
		func(name string) error {
			return &ValidationError{
				Sentinel:  ErrInvalidPath,
				Part:      PartPath,
				Address:   addr,
				Parameter: name,
				Message:   fmt.Sprintf(`Missing required path parameter "%s" for %s`, name, addr),
			}
		},
		func(name string, _ any, cause error) error {
			return &ValidationError{
				Sentinel:  ErrInvalidPath,
				Part:      PartPath,
				Address:   addr,
				Parameter: name,
				Message:   fmt.Sprintf(`Invalid value for parameter "%s" for %s`, name, addr),
				Cause:     cause,
			}
		},
	)
}
