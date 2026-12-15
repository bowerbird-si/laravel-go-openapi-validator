package openapivalidator

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Document represents a parsed and reference-resolved OpenAPI 3.0 or 3.1
// specification.
//
// PHP equivalent: cebe\openapi\spec\OpenApi.
type Document struct {
	OpenAPI    string
	Info       Info
	Servers    []Server
	Paths      map[string]*PathItem
	PathOrder  []string
	Components Components
	Security   []SecurityRequirement
}

// Info holds OpenAPI metadata.
type Info struct {
	Title       string
	Description string
	Version     string
}

// Server describes an OpenAPI server URL and its template variables.
type Server struct {
	URL         string
	Description string
	Variables   map[string]ServerVariable
}

// ServerVariable describes a single server URL template variable.
type ServerVariable struct {
	Enum        []string
	Default     string
	Description string
}

// PathItem describes the operations and parameters available on a single path.
type PathItem struct {
	Summary     string
	Description string
	Servers     []Server
	Parameters  []*Parameter
	Operations  map[string]*Operation
}

// Operation describes a single API operation on a path.
type Operation struct {
	OperationID string
	Summary     string
	Description string
	Servers     []Server
	Parameters  []*Parameter
	RequestBody *RequestBody
	Responses   map[string]*Response
	Callbacks   map[string]*Callback
	// Security is nil when not set on the operation (inherit document security),
	// or a non-nil slice (possibly empty, disabling document security).
	Security []SecurityRequirement
}

// Parameter describes an operation or path parameter (in path, query, header,
// or cookie).
type Parameter struct {
	Name            string
	In              string
	Required        bool
	AllowEmptyValue bool
	Style           string
	Explode         *bool
	Schema          *Schema
	Content         map[string]*MediaType
}

// Header describes a response or multipart part header parameter.
type Header struct {
	Required bool
	Style    string
	Explode  *bool
	Schema   *Schema
	Content  map[string]*MediaType
}

// RequestBody describes a request body and its media types.
type RequestBody struct {
	Description string
	Required    bool
	Content     map[string]*MediaType
}

// Response describes an operation response for a status code or range.
type Response struct {
	Description string
	Headers     map[string]*Header
	Content     map[string]*MediaType
}

// MediaType describes the schema and encodings for a single content media type.
type MediaType struct {
	Schema   *Schema
	Encoding map[string]*Encoding
}

// Encoding describes encoding details for a single property in a multipart or
// form-urlencoded request body.
type Encoding struct {
	ContentType   string
	Headers       map[string]*Header
	Style         string
	Explode       *bool
	AllowReserved bool
}

// Callback describes an OpenAPI callback map of expressions to path items.
type Callback struct {
	Expressions     map[string]*PathItem
	ExpressionOrder []string
}

// Request returns the first PathItem in the callback, matching
// cebe\openapi\spec\Callback::getRequest().
func (c *Callback) Request() *PathItem {
	if c == nil {
		return nil
	}
	for _, expr := range c.ExpressionOrder {
		if pi := c.Expressions[expr]; pi != nil {
			return pi
		}
	}
	for _, pi := range c.Expressions {
		if pi != nil {
			return pi
		}
	}
	return nil
}

// Components holds reusable OpenAPI definitions.
type Components struct {
	Schemas         map[string]*Schema
	SecuritySchemes map[string]*SecurityScheme
}

// SecurityScheme defines an OpenAPI security scheme (http, apiKey, oauth2,
// openIdConnect, mutualTLS).
type SecurityScheme struct {
	Type         string
	Name         string
	In           string
	Scheme       string
	BearerFormat string
}

// SecurityRequirement maps required security scheme names (AND-ed together) to
// their required scope lists.
type SecurityRequirement map[string][]string

// Schema represents an OpenAPI 3.0 / 3.1 Schema Object.
//
// PHP equivalent: cebe\openapi\spec\Schema.
type Schema struct {
	// BooleanSchema supports JSON Schema / OpenAPI 3.1 boolean schemas (true / false).
	BooleanSchema *bool

	// Types holds one or more schema types (e.g. ["string"] in OAS 3.0 or
	// ["string", "null"] in OAS 3.1).
	Types      []string
	HasType    bool
	Format     string
	Nullable   *bool
	ReadOnly   bool
	WriteOnly  bool
	Deprecated bool

	MultipleOf          *float64
	Maximum             *float64
	ExclusiveMaximum    *bool
	ExclusiveMaximumNum *float64
	Minimum             *float64
	ExclusiveMinimum    *bool
	ExclusiveMinimumNum *float64

	MaxLength *int
	MinLength *int
	Pattern   *string

	MaxItems    *int
	MinItems    *int
	UniqueItems *bool
	Items       *Schema
	PrefixItems []*Schema

	MaxProperties           *int
	MinProperties           *int
	Required                []string
	HasRequired             bool
	Properties              map[string]*Schema
	PropertyOrder           []string
	PatternProperties       map[string]*Schema
	AdditionalProperties    *bool
	AdditionalPropertiesRef *Schema

	Enum     []any
	HasEnum  bool
	Const    any
	HasConst bool

	AllOf []*Schema
	OneOf []*Schema
	AnyOf []*Schema
	Not   *Schema

	Discriminator *Discriminator
}

// Discriminator holds OpenAPI discriminator metadata.
type Discriminator struct {
	PropertyName string
	Mapping      map[string]string
}

// orderedMap preserves insertion order for parsed YAML and JSON objects while
// offering O(1) lookup.
type orderedMap struct {
	keys   []string
	values map[string]any
}

func newOrderedMap() *orderedMap {
	return &orderedMap{values: make(map[string]any)}
}

func (m *orderedMap) set(k string, v any) {
	if _, exists := m.values[k]; !exists {
		m.keys = append(m.keys, k)
	}
	m.values[k] = v
}

func (m *orderedMap) get(k string) (any, bool) {
	if m == nil {
		return nil, false
	}
	v, ok := m.values[k]
	return v, ok
}

func (m *orderedMap) toPlainMap() map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m.values))
	for _, k := range m.keys {
		out[k] = orderedToPlain(m.values[k])
	}
	return out
}

func orderedToPlain(v any) any {
	switch x := v.(type) {
	case *orderedMap:
		return x.toPlainMap()
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = orderedToPlain(item)
		}
		return out
	default:
		return v
	}
}

// precheckYAMLBytes bounds raw YAML flow nesting depth and rough structural
// token count before yaml.Unmarshal builds a yaml.Node tree.
func precheckYAMLBytes(raw []byte, limits Limits) error {
	flowDepth := 0
	tokens := 0
	inSingle := false
	inDouble := false
	escaped := false
	inComment := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if inComment {
			if c == '\n' {
				inComment = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				if i+1 < len(raw) && raw[i+1] == '\'' {
					i++
					continue
				}
				inSingle = false
			}
			continue
		}
		if inDouble {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				inDouble = false
			}
			continue
		}
		switch c {
		case '#':
			if i == 0 || raw[i-1] == ' ' || raw[i-1] == '\t' || raw[i-1] == '\n' || raw[i-1] == '\r' {
				inComment = true
			}
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '[', '{':
			flowDepth++
			if flowDepth > limits.MaxYAMLDepth {
				return fmt.Errorf("%w: YAML nesting depth exceeded MaxYAMLDepth (%d)", ErrLimitExceeded, limits.MaxYAMLDepth)
			}
			tokens++
		case ']', '}':
			if flowDepth > 0 {
				flowDepth--
			}
		case ',', '\n':
			tokens++
		}
		if tokens > limits.MaxYAMLNodes*2 {
			return fmt.Errorf("%w: YAML structural token count exceeded MaxYAMLNodes (%d)", ErrLimitExceeded, limits.MaxYAMLNodes)
		}
	}
	return nil
}

// parseYAMLDocument decodes raw YAML into an orderedMap with strict size,
// depth, duplicate-key, and cumulative alias/node limits.
func parseYAMLDocument(raw []byte, limits Limits, visited *int) (*orderedMap, error) {
	if int64(len(raw)) > limits.MaxDocumentBytes {
		return nil, fmt.Errorf("%w: document exceeds MaxDocumentBytes (%d)", ErrLimitExceeded, limits.MaxDocumentBytes)
	}
	if err := precheckYAMLBytes(raw, limits); err != nil {
		return nil, err
	}

	var docNode yaml.Node
	if err := yaml.Unmarshal(raw, &docNode); err != nil {
		return nil, newInvalidSchemaError(fmt.Sprintf("failed to parse YAML document: %v", err), err)
	}
	if docNode.Kind == 0 {
		return nil, newInvalidSchemaError("empty OpenAPI YAML document", nil)
	}

	root := &docNode
	if root.Kind == yaml.DocumentNode {
		if len(root.Content) == 0 {
			return nil, newInvalidSchemaError("empty OpenAPI YAML document", nil)
		}
		root = root.Content[0]
	}

	localVisited := 0
	if visited == nil {
		visited = &localVisited
	}
	val, err := decodeYAMLNode(root, 0, visited, limits)
	if err != nil {
		return nil, err
	}
	obj, ok := val.(*orderedMap)
	if !ok {
		return nil, newInvalidSchemaError("OpenAPI document root must be a mapping object", nil)
	}
	return obj, nil
}

func decodeYAMLNode(node *yaml.Node, depth int, visited *int, limits Limits) (any, error) {
	if node == nil {
		return nil, nil
	}
	*visited++
	if *visited > limits.MaxYAMLNodes {
		return nil, fmt.Errorf("%w: YAML node expansion exceeded MaxYAMLNodes (%d)", ErrLimitExceeded, limits.MaxYAMLNodes)
	}
	if depth > limits.MaxYAMLDepth {
		return nil, fmt.Errorf("%w: YAML nesting depth exceeded MaxYAMLDepth (%d)", ErrLimitExceeded, limits.MaxYAMLDepth)
	}

	switch node.Kind {
	case yaml.AliasNode:
		if node.Alias == nil {
			return nil, newInvalidSchemaError("unresolved YAML alias", nil)
		}
		return decodeYAMLNode(node.Alias, depth+1, visited, limits)
	case yaml.DocumentNode:
		if len(node.Content) == 0 {
			return nil, nil
		}
		return decodeYAMLNode(node.Content[0], depth+1, visited, limits)
	case yaml.MappingNode:
		if len(node.Content)/2 > limits.MaxYAMLNodes-*visited {
			return nil, fmt.Errorf("%w: YAML mapping exceeds remaining MaxYAMLNodes (%d)", ErrLimitExceeded, limits.MaxYAMLNodes)
		}
		m := newOrderedMap()
		for i := 0; i+1 < len(node.Content); i += 2 {
			kNode := node.Content[i]
			vNode := node.Content[i+1]

			// Handle YAML 1.1 merge key "<<" safely.
			if kNode.Kind == yaml.ScalarNode && kNode.Tag == "!!merge" && kNode.Value == "<<" {
				merged, err := decodeYAMLNode(vNode, depth+1, visited, limits)
				if err != nil {
					return nil, err
				}
				applyYAMLMerge(m, merged)
				continue
			}

			kVal, err := decodeYAMLNode(kNode, depth+1, visited, limits)
			if err != nil {
				return nil, err
			}
			keyStr := yamlKeyString(kVal)
			if _, exists := m.values[keyStr]; exists {
				return nil, newInvalidSchemaError(fmt.Sprintf("duplicate mapping key %q in YAML document", keyStr), nil)
			}
			vVal, err := decodeYAMLNode(vNode, depth+1, visited, limits)
			if err != nil {
				return nil, err
			}
			m.set(keyStr, vVal)
		}
		return m, nil
	case yaml.SequenceNode:
		if len(node.Content) > limits.MaxYAMLNodes-*visited {
			return nil, fmt.Errorf("%w: YAML sequence exceeds remaining MaxYAMLNodes (%d)", ErrLimitExceeded, limits.MaxYAMLNodes)
		}
		out := make([]any, 0, len(node.Content))
		for _, item := range node.Content {
			v, err := decodeYAMLNode(item, depth+1, visited, limits)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case yaml.ScalarNode:
		return decodeYAMLScalar(node)
	default:
		return nil, newInvalidSchemaError(fmt.Sprintf("unsupported YAML node kind %d", node.Kind), nil)
	}
}

func applyYAMLMerge(dst *orderedMap, src any) {
	switch s := src.(type) {
	case *orderedMap:
		for _, k := range s.keys {
			if _, exists := dst.values[k]; !exists {
				dst.set(k, s.values[k])
			}
		}
	case []any:
		for _, elem := range s {
			if om, ok := elem.(*orderedMap); ok {
				applyYAMLMerge(dst, om)
			}
		}
	}
}

func yamlKeyString(v any) string {
	switch k := v.(type) {
	case nil:
		return ""
	case string:
		return k
	case int64:
		return strconv.FormatInt(k, 10)
	case uint64:
		return strconv.FormatUint(k, 10)
	case float64:
		return strconv.FormatFloat(k, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(k)
	default:
		return fmt.Sprint(k)
	}
}

func decodeYAMLScalar(node *yaml.Node) (any, error) {
	switch node.ShortTag() {
	case "!!null":
		return nil, nil
	case "!!bool":
		var b bool
		if err := node.Decode(&b); err != nil {
			return nil, newInvalidSchemaError(fmt.Sprintf("invalid YAML boolean %q", node.Value), err)
		}
		return b, nil
	case "!!int":
		var i int64
		if err := node.Decode(&i); err == nil {
			return i, nil
		}
		var u uint64
		if err := node.Decode(&u); err == nil {
			if u <= math.MaxInt64 {
				return int64(u), nil
			}
			return float64(u), nil
		}
		var f float64
		if err := node.Decode(&f); err != nil {
			return nil, newInvalidSchemaError(fmt.Sprintf("invalid YAML integer %q", node.Value), err)
		}
		return f, nil
	case "!!float":
		var f float64
		if err := node.Decode(&f); err != nil {
			return nil, newInvalidSchemaError(fmt.Sprintf("invalid YAML float %q", node.Value), err)
		}
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, newInvalidSchemaError(fmt.Sprintf("non-finite YAML float %q", node.Value), nil)
		}
		return f, nil
	case "!!timestamp":
		// Keep timestamps as strings (matching PHP/JSON OpenAPI behavior).
		return node.Value, nil
	default:
		return node.Value, nil
	}
}

// parseJSONDocument decodes raw JSON into an orderedMap with strict size,
// depth, duplicate-key, and cumulative node limits while preserving object key
// order and int64 vs float64 types.
func parseJSONDocument(raw []byte, limits Limits, visited *int) (*orderedMap, error) {
	if int64(len(raw)) > limits.MaxDocumentBytes {
		return nil, fmt.Errorf("%w: document exceeds MaxDocumentBytes (%d)", ErrLimitExceeded, limits.MaxDocumentBytes)
	}
	localVisited := 0
	if visited == nil {
		visited = &localVisited
	}
	val, err := decodeOrderedJSON(raw, limits.MaxYAMLDepth, limits.MaxYAMLNodes, visited)
	if err != nil {
		return nil, err
	}
	obj, ok := val.(*orderedMap)
	if !ok {
		return nil, newInvalidSchemaError("OpenAPI JSON document root must be a JSON object", nil)
	}
	return obj, nil
}

func decodeOrderedJSON(raw []byte, maxDepth, maxNodes int, visited *int) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	val, err := readOrderedJSONValue(dec, 0, maxDepth, maxNodes, visited)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, newInvalidSchemaError("unexpected trailing JSON data", err)
	}
	return val, nil
}

func readOrderedJSONValue(dec *json.Decoder, depth, maxDepth, maxNodes int, visited *int) (any, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("%w: JSON nesting depth exceeded limit (%d)", ErrLimitExceeded, maxDepth)
	}
	if visited != nil {
		*visited++
		if *visited > maxNodes {
			return nil, fmt.Errorf("%w: JSON document node count exceeded MaxYAMLNodes (%d)", ErrLimitExceeded, maxNodes)
		}
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, newInvalidSchemaError(fmt.Sprintf("failed to parse JSON: %v", err), err)
	}
	return finishOrderedJSONToken(dec, tok, depth, maxDepth, maxNodes, visited)
}

func finishOrderedJSONToken(dec *json.Decoder, tok json.Token, depth, maxDepth, maxNodes int, visited *int) (any, error) {
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			m := newOrderedMap()
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, newInvalidSchemaError(fmt.Sprintf("failed to parse JSON object key: %v", err), err)
				}
				key, ok := keyTok.(string)
				if !ok {
					return nil, newInvalidSchemaError("JSON object key must be string", nil)
				}
				if _, exists := m.values[key]; exists {
					return nil, newInvalidSchemaError(fmt.Sprintf("duplicate object key %q in JSON document", key), nil)
				}
				v, err := readOrderedJSONValue(dec, depth+1, maxDepth, maxNodes, visited)
				if err != nil {
					return nil, err
				}
				m.set(key, v)
			}
			endTok, err := dec.Token()
			if err != nil || endTok != json.Delim('}') {
				return nil, newInvalidSchemaError("unterminated JSON object", err)
			}
			return m, nil
		case '[':
			arr := make([]any, 0)
			for dec.More() {
				v, err := readOrderedJSONValue(dec, depth+1, maxDepth, maxNodes, visited)
				if err != nil {
					return nil, err
				}
				arr = append(arr, v)
			}
			endTok, err := dec.Token()
			if err != nil || endTok != json.Delim(']') {
				return nil, newInvalidSchemaError("unterminated JSON array", err)
			}
			return arr, nil
		default:
			return nil, newInvalidSchemaError(fmt.Sprintf("unexpected JSON delimiter %q", t), nil)
		}
	case json.Number:
		return parseJSONNumber(t)
	default:
		return t, nil
	}
}

func parseJSONNumber(num json.Number) (any, error) {
	s := num.String()
	if !strings.ContainsAny(s, ".eE") {
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return i, nil
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return nil, newInvalidSchemaError(fmt.Sprintf("invalid JSON number %q", s), err)
	}
	return f, nil
}

// decodeJSONData parses an untrusted JSON payload (for request/response bodies
// or JSON-typed parameters) with bounded depth, preserving int64 vs float64
// distinction (matching PHP's json_decode).
func decodeJSONData(raw []byte, maxDepth int) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	val, err := readPlainJSONValue(dec, 0, maxDepth)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("unexpected trailing tokens after JSON value")
	}
	return val, nil
}

func readPlainJSONValue(dec *json.Decoder, depth, maxDepth int) (any, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("%w: JSON nesting depth exceeded limit (%d)", ErrLimitExceeded, maxDepth)
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			m := make(map[string]any)
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := keyTok.(string)
				if !ok {
					return nil, errors.New("expected string key in JSON object")
				}
				v, err := readPlainJSONValue(dec, depth+1, maxDepth)
				if err != nil {
					return nil, err
				}
				m[key] = v
			}
			endTok, err := dec.Token()
			if err != nil || endTok != json.Delim('}') {
				return nil, errors.New("unterminated JSON object")
			}
			return m, nil
		case '[':
			arr := make([]any, 0)
			for dec.More() {
				v, err := readPlainJSONValue(dec, depth+1, maxDepth)
				if err != nil {
					return nil, err
				}
				arr = append(arr, v)
			}
			endTok, err := dec.Token()
			if err != nil || endTok != json.Delim(']') {
				return nil, errors.New("unterminated JSON array")
			}
			return arr, nil
		default:
			return nil, fmt.Errorf("unexpected JSON delimiter %q", t)
		}
	case json.Number:
		return parseJSONNumber(t)
	default:
		return t, nil
	}
}
