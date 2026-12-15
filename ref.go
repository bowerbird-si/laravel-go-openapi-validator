package openapivalidator

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	jsonschema "github.com/bowerbird-si/laravel-go-json-schema"
)

// docLoader loads and resolves an OpenAPI document and bounded local file $refs.
type docLoader struct {
	limits        Limits
	allowedRefDir string
	root          *os.Root
	files         map[string]*orderedMap // canonical relative file key -> parsed root
	schemas       map[string]*Schema     // memoized (file + "#" + pointer) -> *Schema
	refSteps      int
}

func newDocLoader(limits Limits, allowedRefDir string) (*docLoader, error) {
	if err := limits.Validate(); err != nil {
		return nil, err
	}
	l := &docLoader{
		limits:        limits,
		allowedRefDir: allowedRefDir,
		files:         make(map[string]*orderedMap),
		schemas:       make(map[string]*Schema),
	}
	if allowedRefDir != "" {
		abs, err := filepath.Abs(allowedRefDir)
		if err != nil {
			return nil, newInvalidSchemaError(fmt.Sprintf("invalid AllowedRefDir %q: %v", allowedRefDir, err), err)
		}
		r, err := os.OpenRoot(abs)
		if err != nil {
			return nil, newInvalidSchemaError(fmt.Sprintf("unable to open AllowedRefDir %q: %v", allowedRefDir, err), err)
		}
		l.allowedRefDir = abs
		l.root = r
	}
	return l, nil
}

func (l *docLoader) close() {
	if l.root != nil {
		_ = l.root.Close()
		l.root = nil
	}
}

func (l *docLoader) loadFromYAML(raw []byte, rootFileRel string) (*Document, error) {
	rootMap, err := parseYAMLDocument(raw, l.limits)
	if err != nil {
		return nil, err
	}
	return l.compileRoot(rootMap, rootFileRel)
}

func (l *docLoader) loadFromJSON(raw []byte, rootFileRel string) (*Document, error) {
	rootMap, err := parseJSONDocument(raw, l.limits)
	if err != nil {
		return nil, err
	}
	return l.compileRoot(rootMap, rootFileRel)
}

func (l *docLoader) loadFromFile(filePath string, isJSON bool) (*Document, error) {
	absFile, err := filepath.Abs(filePath)
	if err != nil {
		return nil, newInvalidSchemaError(fmt.Sprintf("invalid spec file path %q: %v", filePath, err), err)
	}

	// If no explicit AllowedRefDir was set, jail file reads and relative $refs
	// to the parent directory of the root spec file.
	if l.root == nil {
		dir := filepath.Dir(absFile)
		r, err := os.OpenRoot(dir)
		if err != nil {
			return nil, newInvalidSchemaError(fmt.Sprintf("unable to open spec directory %q: %v", dir, err), err)
		}
		l.allowedRefDir = dir
		l.root = r
	}

	rel, err := filepath.Rel(l.allowedRefDir, absFile)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil, newInvalidSchemaError(fmt.Sprintf("spec file %q is outside AllowedRefDir", filePath), nil)
	}
	relSlash := filepath.ToSlash(rel)

	raw, err := l.readBoundedRootFile(relSlash)
	if err != nil {
		return nil, err
	}

	if isJSON {
		return l.loadFromJSON(raw, relSlash)
	}
	return l.loadFromYAML(raw, relSlash)
}

func (l *docLoader) readBoundedRootFile(relSlash string) ([]byte, error) {
	if l.root == nil {
		return nil, newInvalidSchemaError("external file $ref is disabled without AllowedRefDir", nil)
	}
	clean := path.Clean(relSlash)
	if clean == "" || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
		return nil, newInvalidSchemaError(fmt.Sprintf("invalid relative file path %q", relSlash), nil)
	}
	f, err := l.root.Open(filepath.FromSlash(clean))
	if err != nil {
		return nil, newInvalidSchemaError(fmt.Sprintf("unable to read referenced file %q: %v", clean, err), err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, newInvalidSchemaError(fmt.Sprintf("unable to stat referenced file %q: %v", clean, err), err)
	}
	if !info.Mode().IsRegular() {
		return nil, newInvalidSchemaError(fmt.Sprintf("referenced file %q is not a regular file", clean), nil)
	}
	if info.Size() > l.limits.MaxDocumentBytes {
		return nil, fmt.Errorf("%w: file %q exceeds MaxDocumentBytes (%d)", ErrLimitExceeded, clean, l.limits.MaxDocumentBytes)
	}

	data, err := io.ReadAll(io.LimitReader(f, l.limits.MaxDocumentBytes+1))
	if err != nil {
		return nil, newInvalidSchemaError(fmt.Sprintf("unable to read referenced file %q: %v", clean, err), err)
	}
	if int64(len(data)) > l.limits.MaxDocumentBytes {
		return nil, fmt.Errorf("%w: file %q exceeds MaxDocumentBytes (%d)", ErrLimitExceeded, clean, l.limits.MaxDocumentBytes)
	}
	return data, nil
}

func (l *docLoader) loadFileMap(relSlash string) (*orderedMap, error) {
	clean := path.Clean(relSlash)
	if cached, ok := l.files[clean]; ok {
		return cached, nil
	}
	raw, err := l.readBoundedRootFile(clean)
	if err != nil {
		return nil, err
	}
	var parsed *orderedMap
	if strings.HasSuffix(strings.ToLower(clean), ".json") {
		parsed, err = parseJSONDocument(raw, l.limits)
	} else {
		parsed, err = parseYAMLDocument(raw, l.limits)
	}
	if err != nil {
		return nil, err
	}
	l.files[clean] = parsed
	return parsed, nil
}

func (l *docLoader) compileRoot(root *orderedMap, rootFileRel string) (*Document, error) {
	l.files[rootFileRel] = root

	doc := &Document{
		Paths: make(map[string]*PathItem),
		Components: Components{
			Schemas:         make(map[string]*Schema),
			SecuritySchemes: make(map[string]*SecurityScheme),
		},
	}

	if v, ok := root.get("openapi"); ok {
		if s, ok := v.(string); ok {
			doc.OpenAPI = s
		}
	}
	if doc.OpenAPI != "" && !strings.HasPrefix(doc.OpenAPI, "3.0.") && !strings.HasPrefix(doc.OpenAPI, "3.1.") && doc.OpenAPI != "3.0" && doc.OpenAPI != "3.1" {
		return nil, newInvalidSchemaError(fmt.Sprintf("unsupported OpenAPI version %q (expected 3.0.x or 3.1.x)", doc.OpenAPI), nil)
	}

	if v, ok := root.get("info"); ok {
		if m, ok := v.(*orderedMap); ok {
			doc.Info.Title = getString(m, "title")
			doc.Info.Description = getString(m, "description")
			doc.Info.Version = getString(m, "version")
		}
	}

	if v, ok := root.get("servers"); ok {
		servers, err := l.parseServers(v)
		if err != nil {
			return nil, err
		}
		doc.Servers = servers
	}
	if len(doc.Servers) == 0 {
		// Default per OpenAPI 3.0 / 3.1 and cebe/php-openapi.
		doc.Servers = []Server{{URL: "/"}}
	}

	if v, ok := root.get("security"); ok {
		sec, err := l.parseSecurityRequirements(v)
		if err != nil {
			return nil, err
		}
		doc.Security = sec
	}

	if v, ok := root.get("components"); ok {
		if comp, ok := v.(*orderedMap); ok {
			if ssRaw, ok := comp.get("securitySchemes"); ok {
				if ssMap, ok := ssRaw.(*orderedMap); ok {
					for _, name := range ssMap.keys {
						resolved, _, err := l.resolveIfRef(ssMap.values[name], rootFileRel, nil, 0)
						if err != nil {
							return nil, err
						}
						ss, err := l.parseSecurityScheme(resolved)
						if err != nil {
							return nil, err
						}
						doc.Components.SecuritySchemes[name] = ss
					}
				}
			}
			if schRaw, ok := comp.get("schemas"); ok {
				if schMap, ok := schRaw.(*orderedMap); ok {
					for _, name := range schMap.keys {
						ptr := "#/components/schemas/" + escapeJSONPointerToken(name)
						s, err := l.parseSchema(schMap.values[name], rootFileRel, rootFileRel+ptr, nil, 0)
						if err != nil {
							return nil, err
						}
						doc.Components.Schemas[name] = s
					}
				}
			}
		}
	}

	if v, ok := root.get("paths"); ok {
		if pathsMap, ok := v.(*orderedMap); ok {
			for _, p := range pathsMap.keys {
				pi, err := l.parsePathItem(pathsMap.values[p], rootFileRel, nil, 0)
				if err != nil {
					return nil, err
				}
				doc.PathOrder = append(doc.PathOrder, p)
				doc.Paths[p] = pi
			}
		}
	}

	return doc, nil
}

// resolveRef resolves a single $ref string (local "#..." or relative file
// "other.yaml#...") relative to curFile, rejecting remote URLs, absolute paths,
// traversal escapes, direct cycles, and limit violations.
func (l *docLoader) resolveRef(ref string, curFile string, stack map[string]bool, depth int) (any, string, string, error) {
	if depth >= l.limits.MaxRefDepth {
		return nil, "", "", fmt.Errorf("%w: $ref nesting depth exceeded MaxRefDepth (%d)", ErrLimitExceeded, l.limits.MaxRefDepth)
	}
	l.refSteps++
	if l.refSteps > l.limits.MaxRefSteps {
		return nil, "", "", fmt.Errorf("%w: total $ref resolutions exceeded MaxRefSteps (%d)", ErrLimitExceeded, l.limits.MaxRefSteps)
	}

	// Reject any URI scheme (http:, https:, file:, ftp:, data:, etc.) or protocol-relative URLs.
	if hasURIScheme(ref) || strings.HasPrefix(ref, "//") {
		return nil, "", "", newInvalidSchemaError(fmt.Sprintf("remote or schemed $ref %q is not allowed", ref), nil)
	}

	filePart := ""
	fragPart := ""
	if idx := strings.IndexByte(ref, '#'); idx >= 0 {
		filePart = ref[:idx]
		fragPart = ref[idx:]
	} else {
		filePart = ref
		fragPart = "#"
	}

	targetFile := curFile
	if filePart != "" {
		if l.root == nil {
			return nil, "", "", newInvalidSchemaError(fmt.Sprintf("external file $ref %q is not allowed without AllowedRefDir", ref), nil)
		}
		if strings.HasPrefix(filePart, "/") || filepath.IsAbs(filePart) {
			return nil, "", "", newInvalidSchemaError(fmt.Sprintf("absolute file $ref %q is not allowed", ref), nil)
		}
		baseDir := path.Dir(curFile)
		if curFile == "" || baseDir == "." {
			targetFile = path.Clean(filePart)
		} else {
			targetFile = path.Clean(path.Join(baseDir, filePart))
		}
		if targetFile == ".." || strings.HasPrefix(targetFile, "../") || strings.HasPrefix(targetFile, "/") {
			return nil, "", "", newInvalidSchemaError(fmt.Sprintf("$ref %q escapes AllowedRefDir", ref), nil)
		}
	}

	canonicalKey := targetFile + fragPart
	if stack != nil && stack[canonicalKey] {
		return nil, "", "", newInvalidSchemaError(fmt.Sprintf("cyclic $ref detected at %q", canonicalKey), nil)
	}

	targetDoc, err := l.getFileRoot(targetFile)
	if err != nil {
		return nil, "", "", err
	}

	pointerStr := strings.TrimPrefix(fragPart, "#")
	val, err := resolveJSONPointer(targetDoc, pointerStr)
	if err != nil {
		return nil, "", "", newInvalidSchemaError(fmt.Sprintf("unable to resolve $ref %q: %v", ref, err), err)
	}

	return val, targetFile, canonicalKey, nil
}

func (l *docLoader) getFileRoot(fileKey string) (*orderedMap, error) {
	if doc, ok := l.files[fileKey]; ok {
		return doc, nil
	}
	return l.loadFileMap(fileKey)
}

func (l *docLoader) resolveIfRef(v any, curFile string, stack map[string]bool, depth int) (any, string, error) {
	for {
		m, ok := v.(*orderedMap)
		if !ok {
			return v, curFile, nil
		}
		refRaw, hasRef := m.get("$ref")
		if !hasRef {
			return v, curFile, nil
		}
		refStr, ok := refRaw.(string)
		if !ok {
			return nil, "", newInvalidSchemaError("$ref must be a string", nil)
		}
		nextStack := copyStack(stack)
		targetVal, targetFile, canonicalKey, err := l.resolveRef(refStr, curFile, nextStack, depth)
		if err != nil {
			return nil, "", err
		}
		nextStack[canonicalKey] = true
		v = targetVal
		curFile = targetFile
		stack = nextStack
		depth++
	}
}

func resolveJSONPointer(root any, pointer string) (any, error) {
	if pointer == "" {
		return root, nil
	}
	if !strings.HasPrefix(pointer, "/") {
		return nil, fmt.Errorf("JSON pointer %q must start with '/'", pointer)
	}
	ptr, err := jsonschema.ParseJSONPointer("#" + pointer)
	if err != nil {
		return nil, err
	}
	cur := root
	for _, token := range ptr.PropertyPaths() {
		switch node := cur.(type) {
		case *orderedMap:
			next, ok := node.get(token)
			if !ok {
				return nil, fmt.Errorf("pointer token %q not found", token)
			}
			cur = next
		case map[string]any:
			next, ok := node[token]
			if !ok {
				return nil, fmt.Errorf("pointer token %q not found", token)
			}
			cur = next
		case []any:
			idx, err := strconv.Atoi(token)
			if err != nil || idx < 0 || idx >= len(node) {
				return nil, fmt.Errorf("array index %q out of bounds", token)
			}
			cur = node[idx]
		default:
			return nil, fmt.Errorf("cannot traverse token %q into %T", token, cur)
		}
	}
	return cur, nil
}

func hasURIScheme(ref string) bool {
	if ref == "" || ref[0] == '#' || ref[0] == '/' || ref[0] == '.' {
		return false
	}
	for i := 0; i < len(ref); i++ {
		c := ref[i]
		if c == ':' {
			return i > 0
		}
		if c == '/' || c == '?' || c == '#' {
			return false
		}
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isAlpha {
			return false
		}
		if i > 0 && !isAlpha && !isDigit && c != '+' && c != '-' && c != '.' {
			return false
		}
	}
	return false
}

func escapeJSONPointerToken(tok string) string {
	tok = strings.ReplaceAll(tok, "~", "~0")
	tok = strings.ReplaceAll(tok, "/", "~1")
	return tok
}

func copyStack(src map[string]bool) map[string]bool {
	dst := make(map[string]bool, len(src)+1)
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func (l *docLoader) parseServers(v any) ([]Server, error) {
	arr, ok := v.([]any)
	if !ok {
		return nil, nil
	}
	out := make([]Server, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(*orderedMap)
		if !ok {
			continue
		}
		s := Server{
			URL:         getString(m, "url"),
			Description: getString(m, "description"),
		}
		if varsRaw, ok := m.get("variables"); ok {
			if varsMap, ok := varsRaw.(*orderedMap); ok {
				s.Variables = make(map[string]ServerVariable, len(varsMap.keys))
				for _, k := range varsMap.keys {
					if vm, ok := varsMap.values[k].(*orderedMap); ok {
						sv := ServerVariable{
							Default:     getString(vm, "default"),
							Description: getString(vm, "description"),
							Enum:        getStringSlice(vm, "enum"),
						}
						s.Variables[k] = sv
					}
				}
			}
		}
		out = append(out, s)
	}
	return out, nil
}

func (l *docLoader) parseSecurityRequirements(v any) ([]SecurityRequirement, error) {
	arr, ok := v.([]any)
	if !ok {
		return nil, newInvalidSchemaError("security must be an array", nil)
	}
	out := make([]SecurityRequirement, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(*orderedMap)
		if !ok {
			return nil, newInvalidSchemaError("security requirement entry must be an object", nil)
		}
		req := make(SecurityRequirement, len(m.keys))
		for _, k := range m.keys {
			req[k] = toStringSlice(m.values[k])
		}
		out = append(out, req)
	}
	return out, nil
}

func (l *docLoader) parseSecurityScheme(v any) (*SecurityScheme, error) {
	m, ok := v.(*orderedMap)
	if !ok {
		return nil, newInvalidSchemaError("security scheme must be an object", nil)
	}
	return &SecurityScheme{
		Type:         getString(m, "type"),
		Name:         getString(m, "name"),
		In:           getString(m, "in"),
		Scheme:       getString(m, "scheme"),
		BearerFormat: getString(m, "bearerFormat"),
	}, nil
}

var httpOperationMethods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

func (l *docLoader) parsePathItem(v any, curFile string, stack map[string]bool, depth int) (*PathItem, error) {
	resolved, file, err := l.resolveIfRef(v, curFile, stack, depth)
	if err != nil {
		return nil, err
	}
	m, ok := resolved.(*orderedMap)
	if !ok {
		return nil, newInvalidSchemaError("path item must be an object", nil)
	}
	pi := &PathItem{
		Summary:     getString(m, "summary"),
		Description: getString(m, "description"),
		Operations:  make(map[string]*Operation),
	}
	if sRaw, ok := m.get("servers"); ok {
		servers, err := l.parseServers(sRaw)
		if err != nil {
			return nil, err
		}
		pi.Servers = servers
	}
	if pRaw, ok := m.get("parameters"); ok {
		params, err := l.parseParameters(pRaw, file, stack, depth)
		if err != nil {
			return nil, err
		}
		pi.Parameters = params
	}
	for _, method := range httpOperationMethods {
		if opRaw, ok := m.get(method); ok && opRaw != nil {
			op, err := l.parseOperation(opRaw, file, stack, depth)
			if err != nil {
				return nil, err
			}
			pi.Operations[method] = op
		}
	}
	return pi, nil
}

func (l *docLoader) parseOperation(v any, curFile string, stack map[string]bool, depth int) (*Operation, error) {
	resolved, file, err := l.resolveIfRef(v, curFile, stack, depth)
	if err != nil {
		return nil, err
	}
	m, ok := resolved.(*orderedMap)
	if !ok {
		return nil, newInvalidSchemaError("operation must be an object", nil)
	}
	op := &Operation{
		OperationID: getString(m, "operationId"),
		Summary:     getString(m, "summary"),
		Description: getString(m, "description"),
		Responses:   make(map[string]*Response),
		Callbacks:   make(map[string]*Callback),
	}
	if sRaw, ok := m.get("servers"); ok {
		servers, err := l.parseServers(sRaw)
		if err != nil {
			return nil, err
		}
		op.Servers = servers
	}
	if pRaw, ok := m.get("parameters"); ok {
		params, err := l.parseParameters(pRaw, file, stack, depth)
		if err != nil {
			return nil, err
		}
		op.Parameters = params
	}
	if rbRaw, ok := m.get("requestBody"); ok && rbRaw != nil {
		rb, err := l.parseRequestBody(rbRaw, file, stack, depth)
		if err != nil {
			return nil, err
		}
		op.RequestBody = rb
	}
	if respRaw, ok := m.get("responses"); ok {
		if respMap, ok := respRaw.(*orderedMap); ok {
			for _, code := range respMap.keys {
				resp, err := l.parseResponse(respMap.values[code], file, stack, depth)
				if err != nil {
					return nil, err
				}
				op.Responses[code] = resp
			}
		}
	}
	if cbRaw, ok := m.get("callbacks"); ok {
		if cbMap, ok := cbRaw.(*orderedMap); ok {
			for _, cbName := range cbMap.keys {
				cb, err := l.parseCallback(cbMap.values[cbName], file, stack, depth)
				if err != nil {
					return nil, err
				}
				op.Callbacks[cbName] = cb
			}
		}
	}
	if secRaw, ok := m.get("security"); ok && secRaw != nil {
		sec, err := l.parseSecurityRequirements(secRaw)
		if err != nil {
			return nil, err
		}
		op.Security = sec
	}
	return op, nil
}

func (l *docLoader) parseCallback(v any, curFile string, stack map[string]bool, depth int) (*Callback, error) {
	resolved, file, err := l.resolveIfRef(v, curFile, stack, depth)
	if err != nil {
		return nil, err
	}
	m, ok := resolved.(*orderedMap)
	if !ok {
		return nil, newInvalidSchemaError("callback must be an object", nil)
	}
	cb := &Callback{
		Expressions: make(map[string]*PathItem, len(m.keys)),
	}
	for _, expr := range m.keys {
		if strings.HasPrefix(expr, "x-") {
			continue
		}
		pi, err := l.parsePathItem(m.values[expr], file, stack, depth)
		if err != nil {
			return nil, err
		}
		cb.ExpressionOrder = append(cb.ExpressionOrder, expr)
		cb.Expressions[expr] = pi
	}
	return cb, nil
}

func (l *docLoader) parseParameters(v any, curFile string, stack map[string]bool, depth int) ([]*Parameter, error) {
	arr, ok := v.([]any)
	if !ok {
		return nil, nil
	}
	out := make([]*Parameter, 0, len(arr))
	for _, item := range arr {
		p, err := l.parseParameter(item, curFile, stack, depth)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func (l *docLoader) parseParameter(v any, curFile string, stack map[string]bool, depth int) (*Parameter, error) {
	resolved, file, err := l.resolveIfRef(v, curFile, stack, depth)
	if err != nil {
		return nil, err
	}
	m, ok := resolved.(*orderedMap)
	if !ok {
		return nil, newInvalidSchemaError("parameter must be an object", nil)
	}
	p := &Parameter{
		Name:            getString(m, "name"),
		In:              getString(m, "in"),
		Required:        getBool(m, "required"),
		AllowEmptyValue: getBool(m, "allowEmptyValue"),
		Style:           getString(m, "style"),
		Explode:         getBoolPtr(m, "explode"),
		Content:         make(map[string]*MediaType),
	}
	// Apply OpenAPI 3.0 default style and explode matching cebe/php-openapi.
	if p.Style == "" {
		switch p.In {
		case "query", "cookie":
			p.Style = "form"
		case "path", "header":
			p.Style = "simple"
		}
	}
	if p.Explode == nil {
		defaultExplode := p.Style == "form"
		p.Explode = &defaultExplode
	}
	if p.In == "path" {
		p.Required = true
	}

	if sRaw, ok := m.get("schema"); ok && sRaw != nil {
		s, err := l.parseSchema(sRaw, file, "", stack, depth)
		if err != nil {
			return nil, err
		}
		p.Schema = s
	}
	if cRaw, ok := m.get("content"); ok && cRaw != nil {
		content, err := l.parseContent(cRaw, file, stack, depth)
		if err != nil {
			return nil, err
		}
		p.Content = content
	}
	return p, nil
}

func (l *docLoader) parseHeader(v any, curFile string, stack map[string]bool, depth int) (*Header, error) {
	resolved, file, err := l.resolveIfRef(v, curFile, stack, depth)
	if err != nil {
		return nil, err
	}
	m, ok := resolved.(*orderedMap)
	if !ok {
		return nil, newInvalidSchemaError("header must be an object", nil)
	}
	h := &Header{
		Required: getBool(m, "required"),
		Style:    getString(m, "style"),
		Explode:  getBoolPtr(m, "explode"),
		Content:  make(map[string]*MediaType),
	}
	if h.Style == "" {
		h.Style = "simple"
	}
	if h.Explode == nil {
		f := false
		h.Explode = &f
	}
	if sRaw, ok := m.get("schema"); ok && sRaw != nil {
		s, err := l.parseSchema(sRaw, file, "", stack, depth)
		if err != nil {
			return nil, err
		}
		h.Schema = s
	}
	if cRaw, ok := m.get("content"); ok && cRaw != nil {
		content, err := l.parseContent(cRaw, file, stack, depth)
		if err != nil {
			return nil, err
		}
		h.Content = content
	}
	return h, nil
}

func (l *docLoader) parseRequestBody(v any, curFile string, stack map[string]bool, depth int) (*RequestBody, error) {
	resolved, file, err := l.resolveIfRef(v, curFile, stack, depth)
	if err != nil {
		return nil, err
	}
	m, ok := resolved.(*orderedMap)
	if !ok {
		return nil, newInvalidSchemaError("requestBody must be an object", nil)
	}
	rb := &RequestBody{
		Description: getString(m, "description"),
		Required:    getBool(m, "required"),
		Content:     make(map[string]*MediaType),
	}
	if cRaw, ok := m.get("content"); ok && cRaw != nil {
		content, err := l.parseContent(cRaw, file, stack, depth)
		if err != nil {
			return nil, err
		}
		rb.Content = content
	}
	return rb, nil
}

func (l *docLoader) parseResponse(v any, curFile string, stack map[string]bool, depth int) (*Response, error) {
	resolved, file, err := l.resolveIfRef(v, curFile, stack, depth)
	if err != nil {
		return nil, err
	}
	m, ok := resolved.(*orderedMap)
	if !ok {
		return nil, newInvalidSchemaError("response must be an object", nil)
	}
	resp := &Response{
		Description: getString(m, "description"),
		Headers:     make(map[string]*Header),
		Content:     make(map[string]*MediaType),
	}
	if hRaw, ok := m.get("headers"); ok && hRaw != nil {
		if hMap, ok := hRaw.(*orderedMap); ok {
			for _, name := range hMap.keys {
				h, err := l.parseHeader(hMap.values[name], file, stack, depth)
				if err != nil {
					return nil, err
				}
				resp.Headers[name] = h
			}
		}
	}
	if cRaw, ok := m.get("content"); ok && cRaw != nil {
		content, err := l.parseContent(cRaw, file, stack, depth)
		if err != nil {
			return nil, err
		}
		resp.Content = content
	}
	return resp, nil
}

func (l *docLoader) parseContent(v any, curFile string, stack map[string]bool, depth int) (map[string]*MediaType, error) {
	m, ok := v.(*orderedMap)
	if !ok {
		return nil, newInvalidSchemaError("content must be an object", nil)
	}
	out := make(map[string]*MediaType, len(m.keys))
	for _, mediaTypeKey := range m.keys {
		mt, err := l.parseMediaType(m.values[mediaTypeKey], curFile, stack, depth)
		if err != nil {
			return nil, err
		}
		out[mediaTypeKey] = mt
	}
	return out, nil
}

func (l *docLoader) parseMediaType(v any, curFile string, stack map[string]bool, depth int) (*MediaType, error) {
	resolved, file, err := l.resolveIfRef(v, curFile, stack, depth)
	if err != nil {
		return nil, err
	}
	m, ok := resolved.(*orderedMap)
	if !ok {
		return nil, newInvalidSchemaError("mediaType must be an object", nil)
	}
	mt := &MediaType{
		Encoding: make(map[string]*Encoding),
	}
	if sRaw, ok := m.get("schema"); ok && sRaw != nil {
		s, err := l.parseSchema(sRaw, file, "", stack, depth)
		if err != nil {
			return nil, err
		}
		mt.Schema = s
	}
	if eRaw, ok := m.get("encoding"); ok && eRaw != nil {
		if eMap, ok := eRaw.(*orderedMap); ok {
			for _, partName := range eMap.keys {
				enc, err := l.parseEncoding(eMap.values[partName], file, stack, depth)
				if err != nil {
					return nil, err
				}
				mt.Encoding[partName] = enc
			}
		}
	}
	return mt, nil
}

func (l *docLoader) parseEncoding(v any, curFile string, stack map[string]bool, depth int) (*Encoding, error) {
	m, ok := v.(*orderedMap)
	if !ok {
		return nil, newInvalidSchemaError("encoding must be an object", nil)
	}
	enc := &Encoding{
		ContentType:   getString(m, "contentType"),
		Style:         getString(m, "style"),
		Explode:       getBoolPtr(m, "explode"),
		AllowReserved: getBool(m, "allowReserved"),
		Headers:       make(map[string]*Header),
	}
	if hRaw, ok := m.get("headers"); ok && hRaw != nil {
		if hMap, ok := hRaw.(*orderedMap); ok {
			for _, name := range hMap.keys {
				h, err := l.parseHeader(hMap.values[name], curFile, stack, depth)
				if err != nil {
					return nil, err
				}
				enc.Headers[name] = h
			}
		}
	}
	return enc, nil
}

func (l *docLoader) parseSchema(v any, curFile string, memoKey string, stack map[string]bool, depth int) (*Schema, error) {
	if b, ok := v.(bool); ok {
		return &Schema{BooleanSchema: &b}, nil
	}
	m, ok := v.(*orderedMap)
	if !ok {
		if v == nil {
			return &Schema{}, nil
		}
		return nil, newInvalidSchemaError(fmt.Sprintf("schema must be an object or boolean, got %T", v), nil)
	}

	// Handle $ref (including memoization for recursive schemas and OpenAPI 3.1 sibling keywords).
	if refRaw, hasRef := m.get("$ref"); hasRef {
		refStr, ok := refRaw.(string)
		if !ok {
			return nil, newInvalidSchemaError("$ref must be a string", nil)
		}
		// Check if memoized already (breaks recursive schema graphs cleanly without infinite recursion).
		resolvedVal, targetFile, canonicalKey, err := l.resolveRef(refStr, curFile, stack, depth)
		if err != nil {
			// If a cyclic $ref points to an already-allocated memoized schema node (e.g. Node.next -> Node),
			// return that shared pointer instead of failing.
			if existing := l.lookupMemoizedCycle(refStr, curFile); existing != nil {
				return existing, nil
			}
			return nil, err
		}
		hasSiblings := len(m.keys) > 1
		if !hasSiblings {
			if cached, ok := l.schemas[canonicalKey]; ok {
				return cached, nil
			}
		}
		nextStack := copyStack(stack)
		nextStack[canonicalKey] = true
		targetSchema, err := l.parseSchema(resolvedVal, targetFile, canonicalKey, nextStack, depth+1)
		if err != nil {
			return nil, err
		}
		if !hasSiblings {
			return targetSchema, nil
		}
		// OpenAPI 3.1 sibling keywords alongside $ref: apply siblings onto a shallow copy.
		clone := *targetSchema
		if err := l.populateSchemaFields(&clone, m, curFile, stack, depth); err != nil {
			return nil, err
		}
		return &clone, nil
	}

	if memoKey != "" {
		if cached, ok := l.schemas[memoKey]; ok {
			return cached, nil
		}
	}

	s := &Schema{}
	if memoKey != "" {
		// Pre-register before recursing into properties/items so recursive schemas share this pointer.
		l.schemas[memoKey] = s
	}

	if err := l.populateSchemaFields(s, m, curFile, stack, depth); err != nil {
		return nil, err
	}
	return s, nil
}

func (l *docLoader) lookupMemoizedCycle(ref string, curFile string) *Schema {
	if hasURIScheme(ref) || strings.HasPrefix(ref, "//") {
		return nil
	}
	filePart := ""
	fragPart := "#"
	if idx := strings.IndexByte(ref, '#'); idx >= 0 {
		filePart = ref[:idx]
		fragPart = ref[idx:]
	} else {
		filePart = ref
	}
	targetFile := curFile
	if filePart != "" {
		baseDir := path.Dir(curFile)
		if curFile == "" || baseDir == "." {
			targetFile = path.Clean(filePart)
		} else {
			targetFile = path.Clean(path.Join(baseDir, filePart))
		}
	}
	return l.schemas[targetFile+fragPart]
}

func (l *docLoader) populateSchemaFields(s *Schema, m *orderedMap, curFile string, stack map[string]bool, depth int) error {
	if v, ok := m.get("type"); ok && v != nil {
		switch t := v.(type) {
		case string:
			s.Types = []string{t}
			s.HasType = true
		case []any:
			types := make([]string, 0, len(t))
			for _, item := range t {
				str, ok := item.(string)
				if !ok {
					return newInvalidSchemaError("schema type array elements must be strings", nil)
				}
				types = append(types, str)
			}
			s.Types = types
			s.HasType = true
		default:
			return newInvalidSchemaError("schema type must be a string or array of strings", nil)
		}
	}

	if v, ok := m.get("format"); ok {
		if str, ok := v.(string); ok {
			s.Format = str
		}
	}
	if b := getBoolPtr(m, "nullable"); b != nil {
		s.Nullable = b
	}
	if b := getBoolPtr(m, "readOnly"); b != nil {
		s.ReadOnly = *b
	}
	if b := getBoolPtr(m, "writeOnly"); b != nil {
		s.WriteOnly = *b
	}
	if b := getBoolPtr(m, "deprecated"); b != nil {
		s.Deprecated = *b
	}

	if f, ok, err := getFloatPtr(m, "multipleOf"); err != nil {
		return err
	} else if ok {
		s.MultipleOf = f
	}
	if f, ok, err := getFloatPtr(m, "maximum"); err != nil {
		return err
	} else if ok {
		s.Maximum = f
	}
	if v, ok := m.get("exclusiveMaximum"); ok && v != nil {
		switch ex := v.(type) {
		case bool:
			s.ExclusiveMaximum = &ex
		default:
			if f, ok := asFloat64(ex); ok {
				s.ExclusiveMaximumNum = &f
			} else {
				return newInvalidSchemaError("exclusiveMaximum must be a boolean or number", nil)
			}
		}
	}
	if f, ok, err := getFloatPtr(m, "minimum"); err != nil {
		return err
	} else if ok {
		s.Minimum = f
	}
	if v, ok := m.get("exclusiveMinimum"); ok && v != nil {
		switch ex := v.(type) {
		case bool:
			s.ExclusiveMinimum = &ex
		default:
			if f, ok := asFloat64(ex); ok {
				s.ExclusiveMinimumNum = &f
			} else {
				return newInvalidSchemaError("exclusiveMinimum must be a boolean or number", nil)
			}
		}
	}

	if n, ok, err := getIntPtr(m, "maxLength"); err != nil {
		return err
	} else if ok {
		s.MaxLength = n
	}
	if n, ok, err := getIntPtr(m, "minLength"); err != nil {
		return err
	} else if ok {
		s.MinLength = n
	}
	if v, ok := m.get("pattern"); ok && v != nil {
		str, ok := v.(string)
		if !ok {
			return newInvalidSchemaError("pattern must be a string", nil)
		}
		s.Pattern = &str
	}

	if n, ok, err := getIntPtr(m, "maxItems"); err != nil {
		return err
	} else if ok {
		s.MaxItems = n
	}
	if n, ok, err := getIntPtr(m, "minItems"); err != nil {
		return err
	} else if ok {
		s.MinItems = n
	}
	if b := getBoolPtr(m, "uniqueItems"); b != nil {
		s.UniqueItems = b
	}
	if v, ok := m.get("items"); ok && v != nil {
		itemSchema, err := l.parseSchema(v, curFile, "", stack, depth)
		if err != nil {
			return err
		}
		s.Items = itemSchema
	}
	if v, ok := m.get("prefixItems"); ok && v != nil {
		arr, ok := v.([]any)
		if !ok {
			return newInvalidSchemaError("prefixItems must be an array", nil)
		}
		s.PrefixItems = make([]*Schema, 0, len(arr))
		for _, elem := range arr {
			sub, err := l.parseSchema(elem, curFile, "", stack, depth)
			if err != nil {
				return err
			}
			s.PrefixItems = append(s.PrefixItems, sub)
		}
	}

	if n, ok, err := getIntPtr(m, "maxProperties"); err != nil {
		return err
	} else if ok {
		s.MaxProperties = n
	}
	if n, ok, err := getIntPtr(m, "minProperties"); err != nil {
		return err
	} else if ok {
		s.MinProperties = n
	}
	if v, ok := m.get("required"); ok && v != nil {
		arr, ok := v.([]any)
		if !ok {
			return newInvalidSchemaError("required must be an array of strings", nil)
		}
		req := make([]string, 0, len(arr))
		seen := make(map[string]struct{}, len(arr))
		for _, elem := range arr {
			str, ok := elem.(string)
			if !ok {
				return newInvalidSchemaError("required array entries must be strings", nil)
			}
			if _, dup := seen[str]; dup {
				return newInvalidSchemaError(fmt.Sprintf("duplicate property %q in required", str), nil)
			}
			seen[str] = struct{}{}
			req = append(req, str)
		}
		s.Required = req
		s.HasRequired = true
	}
	if v, ok := m.get("properties"); ok && v != nil {
		pm, ok := v.(*orderedMap)
		if !ok {
			return newInvalidSchemaError("properties must be an object", nil)
		}
		s.Properties = make(map[string]*Schema, len(pm.keys))
		s.PropertyOrder = append([]string(nil), pm.keys...)
		for _, k := range pm.keys {
			propSchema, err := l.parseSchema(pm.values[k], curFile, "", stack, depth)
			if err != nil {
				return err
			}
			s.Properties[k] = propSchema
		}
	}
	if v, ok := m.get("patternProperties"); ok && v != nil {
		pm, ok := v.(*orderedMap)
		if !ok {
			return newInvalidSchemaError("patternProperties must be an object", nil)
		}
		s.PatternProperties = make(map[string]*Schema, len(pm.keys))
		for _, pat := range pm.keys {
			propSchema, err := l.parseSchema(pm.values[pat], curFile, "", stack, depth)
			if err != nil {
				return err
			}
			s.PatternProperties[pat] = propSchema
		}
	}
	if v, ok := m.get("additionalProperties"); ok && v != nil {
		switch ap := v.(type) {
		case bool:
			s.AdditionalProperties = &ap
		default:
			apSchema, err := l.parseSchema(ap, curFile, "", stack, depth)
			if err != nil {
				return err
			}
			s.AdditionalPropertiesRef = apSchema
		}
	}

	if v, ok := m.get("enum"); ok && v != nil {
		arr, ok := v.([]any)
		if !ok {
			return newInvalidSchemaError("enum must be an array", nil)
		}
		out := make([]any, len(arr))
		for i, item := range arr {
			out[i] = orderedToPlain(item)
		}
		s.Enum = out
		s.HasEnum = true
	}
	if v, ok := m.get("const"); ok {
		s.Const = orderedToPlain(v)
		s.HasConst = true
	}

	if v, ok := m.get("allOf"); ok && v != nil {
		subs, err := l.parseSchemaArray(v, "allOf", curFile, stack, depth)
		if err != nil {
			return err
		}
		s.AllOf = subs
	}
	if v, ok := m.get("oneOf"); ok && v != nil {
		subs, err := l.parseSchemaArray(v, "oneOf", curFile, stack, depth)
		if err != nil {
			return err
		}
		s.OneOf = subs
	}
	if v, ok := m.get("anyOf"); ok && v != nil {
		subs, err := l.parseSchemaArray(v, "anyOf", curFile, stack, depth)
		if err != nil {
			return err
		}
		s.AnyOf = subs
	}
	if v, ok := m.get("not"); ok && v != nil {
		sub, err := l.parseSchema(v, curFile, "", stack, depth)
		if err != nil {
			return err
		}
		s.Not = sub
	}
	if v, ok := m.get("discriminator"); ok && v != nil {
		if dm, ok := v.(*orderedMap); ok {
			d := &Discriminator{
				PropertyName: getString(dm, "propertyName"),
			}
			if mpRaw, ok := dm.get("mapping"); ok {
				if mpMap, ok := mpRaw.(*orderedMap); ok {
					d.Mapping = make(map[string]string, len(mpMap.keys))
					for _, k := range mpMap.keys {
						if str, ok := mpMap.values[k].(string); ok {
							d.Mapping[k] = str
						}
					}
				}
			}
			s.Discriminator = d
		}
	}

	return nil
}

func (l *docLoader) parseSchemaArray(v any, keyword string, curFile string, stack map[string]bool, depth int) ([]*Schema, error) {
	arr, ok := v.([]any)
	if !ok {
		return nil, newInvalidSchemaError(fmt.Sprintf("%s must be an array", keyword), nil)
	}
	out := make([]*Schema, 0, len(arr))
	for _, elem := range arr {
		sub, err := l.parseSchema(elem, curFile, "", stack, depth)
		if err != nil {
			return nil, err
		}
		out = append(out, sub)
	}
	return out, nil
}

func getString(m *orderedMap, key string) string {
	v, ok := m.get(key)
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func getBool(m *orderedMap, key string) bool {
	b := getBoolPtr(m, key)
	return b != nil && *b
}

func getBoolPtr(m *orderedMap, key string) *bool {
	v, ok := m.get(key)
	if !ok || v == nil {
		return nil
	}
	if b, ok := v.(bool); ok {
		return &b
	}
	return nil
}

func getFloatPtr(m *orderedMap, key string) (*float64, bool, error) {
	v, ok := m.get(key)
	if !ok || v == nil {
		return nil, false, nil
	}
	f, ok := asFloat64(v)
	if !ok {
		return nil, false, newInvalidSchemaError(fmt.Sprintf("%s must be a number", key), nil)
	}
	return &f, true, nil
}

func getIntPtr(m *orderedMap, key string) (*int, bool, error) {
	v, ok := m.get(key)
	if !ok || v == nil {
		return nil, false, nil
	}
	switch x := v.(type) {
	case int64:
		n := int(x)
		return &n, true, nil
	case int:
		return &x, true, nil
	default:
		return nil, false, newInvalidSchemaError(fmt.Sprintf("%s must be an integer", key), nil)
	}
}

func getStringSlice(m *orderedMap, key string) []string {
	v, ok := m.get(key)
	if !ok || v == nil {
		return nil
	}
	return toStringSlice(v)
}

func toStringSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func asFloat64(v any) (float64, bool) {
	switch x := v.(type) {
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case float64:
		return x, true
	case float32:
		return float64(x), true
	default:
		return 0, false
	}
}

// ParseSchemaFromYAML parses a standalone OpenAPI Schema Object (or a YAML
// snippet with a top-level `schema:` key) into a [*Schema] for use with
// [SchemaValidator].
func ParseSchemaFromYAML(raw []byte, limits ...Limits) (*Schema, error) {
	lim := DefaultLimits()
	if len(limits) > 0 {
		lim = limits[0]
	}
	loader, err := newDocLoader(lim, "")
	if err != nil {
		return nil, err
	}
	defer loader.close()
	root, err := parseYAMLDocument(raw, lim)
	if err != nil {
		return nil, err
	}
	loader.files[""] = root
	if nested, ok := root.get("schema"); ok {
		return loader.parseSchema(nested, "", "", nil, 0)
	}
	return loader.parseSchema(root, "", "", nil, 0)
}

// ParseSchemaFromJSON parses a standalone OpenAPI Schema Object (or a JSON
// object with a top-level `"schema"` key) into a [*Schema] for use with
// [SchemaValidator].
func ParseSchemaFromJSON(raw []byte, limits ...Limits) (*Schema, error) {
	lim := DefaultLimits()
	if len(limits) > 0 {
		lim = limits[0]
	}
	loader, err := newDocLoader(lim, "")
	if err != nil {
		return nil, err
	}
	defer loader.close()
	root, err := parseJSONDocument(raw, lim)
	if err != nil {
		return nil, err
	}
	loader.files[""] = root
	if nested, ok := root.get("schema"); ok {
		return loader.parseSchema(nested, "", "", nil, 0)
	}
	return loader.parseSchema(root, "", "", nil, 0)
}

var _ = errors.Is // keep errors imported if needed
