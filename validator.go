package openapivalidator

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Cache stores parsed [*Document] values across [ValidatorBuilder] calls,
// avoiding repeated YAML/JSON parsing and $ref resolution.
//
// PHP equivalent: Psr\Cache\CacheItemPoolInterface passed to ValidatorBuilder::setCache.
type Cache interface {
	Get(key string) (*Document, bool)
	Set(key string, doc *Document, ttl time.Duration)
}

// MemoryCache is a concurrency-safe in-memory [Cache] implementation with
// optional TTL expiration.
type MemoryCache struct {
	mu      sync.RWMutex
	entries map[string]cacheEntry
}

type cacheEntry struct {
	doc       *Document
	expiresAt time.Time
}

// NewMemoryCache creates an empty [MemoryCache].
func NewMemoryCache() *MemoryCache {
	return &MemoryCache{entries: make(map[string]cacheEntry)}
}

// Get returns the cached [*Document] if present and unexpired.
func (c *MemoryCache) Get(key string) (*Document, bool) {
	c.mu.RLock()
	entry, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok {
		return nil, false
	}
	if !entry.expiresAt.IsZero() && time.Now().After(entry.expiresAt) {
		c.mu.Lock()
		// Re-check under write lock in case a concurrent Set refreshed key.
		if cur, exists := c.entries[key]; exists {
			if !cur.expiresAt.IsZero() && time.Now().After(cur.expiresAt) {
				delete(c.entries, key)
				c.mu.Unlock()
				return nil, false
			}
			c.mu.Unlock()
			return cur.doc, true
		}
		c.mu.Unlock()
		return nil, false
	}
	return entry.doc, true
}

// Set stores doc under key. A non-positive ttl stores without expiration.
func (c *MemoryCache) Set(key string, doc *Document, ttl time.Duration) {
	var exp time.Time
	if ttl > 0 {
		exp = time.Now().Add(ttl)
	}
	c.mu.Lock()
	c.entries[key] = cacheEntry{doc: doc, expiresAt: exp}
	c.mu.Unlock()
}

type sourceKind int

const (
	sourceNone sourceKind = iota
	sourceYAML
	sourceYAMLFile
	sourceJSON
	sourceJSONFile
	sourceDocument
)

// ValidatorBuilder loads an OpenAPI 3.0 or 3.1 document from YAML, JSON, a
// local file, or a pre-built [*Document] and constructs request, response,
// callback, or middleware validators.
//
// PHP equivalent: League\OpenAPIValidation\PSR7\ValidatorBuilder and
// League\OpenAPIValidation\PSR15\ValidationMiddlewareBuilder.
type ValidatorBuilder struct {
	kind          sourceKind
	raw           []byte
	filePath      string
	doc           *Document
	limits        Limits
	allowedRefDir string
	formats       *FormatRegistry
	cache         Cache
	cacheTTL      time.Duration
	cacheKey      string
}

// NewBuilder starts a [ValidatorBuilder] with [DefaultLimits] and built-in
// OpenAPI formats.
//
// PHP equivalent: new League\OpenAPIValidation\PSR7\ValidatorBuilder().
func NewBuilder() *ValidatorBuilder {
	return &ValidatorBuilder{
		limits:  DefaultLimits(),
		formats: NewFormatRegistry(),
	}
}

// FromYAML configures the builder to parse an OpenAPI document from a YAML
// string. External file $refs are disabled unless [ValidatorBuilder.WithAllowedRefDir]
// is also set.
//
// PHP equivalent: ValidatorBuilder::fromYaml.
func (b *ValidatorBuilder) FromYAML(yamlSpec string) *ValidatorBuilder {
	return b.FromYAMLBytes([]byte(yamlSpec))
}

// FromYAMLBytes configures the builder to parse an OpenAPI document from YAML
// bytes.
func (b *ValidatorBuilder) FromYAMLBytes(yamlSpec []byte) *ValidatorBuilder {
	b.kind = sourceYAML
	b.raw = yamlSpec
	b.filePath = ""
	b.doc = nil
	return b
}

// FromYAMLFile configures the builder to load an OpenAPI document from a YAML
// file on disk. Relative file $refs are confined to [ValidatorBuilder.WithAllowedRefDir]
// (or the file's parent directory if unset).
//
// PHP equivalent: ValidatorBuilder::fromYamlFile.
func (b *ValidatorBuilder) FromYAMLFile(path string) *ValidatorBuilder {
	b.kind = sourceYAMLFile
	b.filePath = path
	b.raw = nil
	b.doc = nil
	return b
}

// FromJSON configures the builder to parse an OpenAPI document from a JSON
// string. External file $refs are disabled unless [ValidatorBuilder.WithAllowedRefDir]
// is also set.
//
// PHP equivalent: ValidatorBuilder::fromJson.
func (b *ValidatorBuilder) FromJSON(jsonSpec string) *ValidatorBuilder {
	return b.FromJSONBytes([]byte(jsonSpec))
}

// FromJSONBytes configures the builder to parse an OpenAPI document from JSON
// bytes.
func (b *ValidatorBuilder) FromJSONBytes(jsonSpec []byte) *ValidatorBuilder {
	b.kind = sourceJSON
	b.raw = jsonSpec
	b.filePath = ""
	b.doc = nil
	return b
}

// FromJSONFile configures the builder to load an OpenAPI document from a JSON
// file on disk.
//
// PHP equivalent: ValidatorBuilder::fromJsonFile.
func (b *ValidatorBuilder) FromJSONFile(path string) *ValidatorBuilder {
	b.kind = sourceJSONFile
	b.filePath = path
	b.raw = nil
	b.doc = nil
	return b
}

// FromDocument configures the builder with a pre-constructed [*Document].
//
// PHP equivalent: ValidatorBuilder::fromSchema.
func (b *ValidatorBuilder) FromDocument(doc *Document) *ValidatorBuilder {
	b.kind = sourceDocument
	b.doc = doc
	b.raw = nil
	b.filePath = ""
	return b
}

// WithLimits sets resource limits for document loading and message validation.
func (b *ValidatorBuilder) WithLimits(limits Limits) *ValidatorBuilder {
	b.limits = limits
	return b
}

// WithAllowedRefDir confines local file $ref resolution to dir. Remote and
// schemed $refs are always rejected.
func (b *ValidatorBuilder) WithAllowedRefDir(dir string) *ValidatorBuilder {
	b.allowedRefDir = dir
	return b
}

// WithFormat registers a custom format validator for (typ, format) on the
// validators created by this builder.
//
// PHP equivalent: FormatsContainer::registerFormat (scoped per builder).
func (b *ValidatorBuilder) WithFormat(typ, format string, fn FormatFunc) *ValidatorBuilder {
	if b.formats == nil {
		b.formats = NewFormatRegistry()
	}
	b.formats.Register(typ, format, fn)
	return b
}

// WithFormatRegistry replaces the builder's [FormatRegistry].
func (b *ValidatorBuilder) WithFormatRegistry(reg *FormatRegistry) *ValidatorBuilder {
	if reg != nil {
		b.formats = reg.Clone()
	}
	return b
}

// WithCache enables document caching using cache and optional ttl.
//
// PHP equivalent: ValidatorBuilder::setCache.
func (b *ValidatorBuilder) WithCache(cache Cache, ttl time.Duration) *ValidatorBuilder {
	b.cache = cache
	b.cacheTTL = ttl
	return b
}

// OverrideCacheKey sets an explicit cache key instead of deriving one from the
// source content or file path.
//
// PHP equivalent: ValidatorBuilder::overrideCacheKey.
func (b *ValidatorBuilder) OverrideCacheKey(key string) *ValidatorBuilder {
	b.cacheKey = key
	return b
}

// Document loads, resolves, and returns the compiled [*Document].
func (b *ValidatorBuilder) Document() (*Document, error) {
	if err := b.limits.Validate(); err != nil {
		return nil, err
	}
	if b.kind == sourceNone {
		return nil, newInvalidSchemaError("no OpenAPI source configured on ValidatorBuilder", nil)
	}
	if b.kind == sourceDocument {
		if b.doc == nil {
			return nil, newInvalidSchemaError("OpenAPI document is nil", nil)
		}
		if err := validateDocumentSecurityRequirements(b.doc); err != nil {
			return nil, err
		}
		return b.doc, nil
	}
	if (b.kind == sourceYAML || b.kind == sourceJSON) && int64(len(b.raw)) > b.limits.MaxDocumentBytes {
		return nil, fmt.Errorf("%w: document exceeds MaxDocumentBytes (%d)", ErrLimitExceeded, b.limits.MaxDocumentBytes)
	}

	if b.cache != nil {
		key, err := b.effectiveCacheKey()
		if err != nil {
			return nil, err
		}
		if cached, ok := b.cache.Get(key); ok && cached != nil {
			return cached, nil
		}
		doc, err := b.loadUncached()
		if err != nil {
			return nil, err
		}
		b.cache.Set(key, doc, b.cacheTTL)
		return doc, nil
	}

	return b.loadUncached()
}

func (b *ValidatorBuilder) effectiveCacheKey() (string, error) {
	policyHash, err := b.cachePolicyFingerprint()
	if err != nil {
		return "", err
	}
	if b.cacheKey != "" {
		return b.cacheKey + "|" + policyHash, nil
	}
	switch b.kind {
	case sourceYAML, sourceJSON:
		sum := sha256.Sum256(b.raw)
		return "openapi_" + hex.EncodeToString(sum[:16]) + "|" + policyHash, nil
	case sourceYAMLFile, sourceJSONFile:
		abs, err := filepath.Abs(b.filePath)
		if err != nil {
			return "", newInvalidSchemaError("invalid OpenAPI spec file path", nil)
		}
		sum := sha256.Sum256([]byte(abs))
		return "openapi_" + hex.EncodeToString(sum[:16]) + "|" + policyHash, nil
	default:
		return "", newInvalidSchemaError("cache key must be provided via OverrideCacheKey for non-cacheable sources", nil)
	}
}

// cachePolicyFingerprint binds every cached document to its loader kind,
// effective local-ref directory policy, and load-time resource limits so
// builders sharing a cache cannot cross trust or policy boundaries.
func (b *ValidatorBuilder) cachePolicyFingerprint() (string, error) {
	effectiveRefDir := ""
	if b.allowedRefDir != "" {
		abs, err := filepath.Abs(b.allowedRefDir)
		if err != nil {
			return "", newInvalidSchemaError("invalid AllowedRefDir configuration", nil)
		}
		effectiveRefDir = abs
	} else if b.kind == sourceYAMLFile || b.kind == sourceJSONFile {
		abs, err := filepath.Abs(b.filePath)
		if err != nil {
			return "", newInvalidSchemaError("invalid OpenAPI spec file path", nil)
		}
		effectiveRefDir = filepath.Dir(abs)
	}

	policy := fmt.Sprintf(
		"kind=%d|refdir=%s|doc=%d|ydepth=%d|ynodes=%d|rdepth=%d|rsteps=%d|sdepth=%d",
		b.kind,
		effectiveRefDir,
		b.limits.MaxDocumentBytes,
		b.limits.MaxYAMLDepth,
		b.limits.MaxYAMLNodes,
		b.limits.MaxRefDepth,
		b.limits.MaxRefSteps,
		b.limits.MaxSchemaDepth,
	)
	sum := sha256.Sum256([]byte(policy))
	return hex.EncodeToString(sum[:16]), nil
}

func (b *ValidatorBuilder) loadUncached() (*Document, error) {
	loader, err := newDocLoader(b.limits, b.allowedRefDir)
	if err != nil {
		return nil, err
	}
	defer loader.close()

	switch b.kind {
	case sourceYAML:
		return loader.loadFromYAML(b.raw, "")
	case sourceJSON:
		return loader.loadFromJSON(b.raw, "")
	case sourceYAMLFile:
		return loader.loadFromFile(b.filePath, false)
	case sourceJSONFile:
		return loader.loadFromFile(b.filePath, true)
	default:
		return nil, newInvalidSchemaError("unsupported OpenAPI source kind", nil)
	}
}

func (b *ValidatorBuilder) formatRegistryCopy() *FormatRegistry {
	if b.formats == nil {
		return NewFormatRegistry()
	}
	return b.formats.Clone()
}

// ServerRequestValidator builds a [*ServerRequestValidator].
//
// PHP equivalent: ValidatorBuilder::getServerRequestValidator.
func (b *ValidatorBuilder) ServerRequestValidator() (*ServerRequestValidator, error) {
	doc, err := b.Document()
	if err != nil {
		return nil, err
	}
	return NewServerRequestValidator(doc, b.limits, b.formatRegistryCopy()), nil
}

// RequestValidator builds a [*RequestValidator] (client-side request validator
// without security scheme enforcement).
//
// PHP equivalent: ValidatorBuilder::getRequestValidator.
func (b *ValidatorBuilder) RequestValidator() (*RequestValidator, error) {
	doc, err := b.Document()
	if err != nil {
		return nil, err
	}
	return NewRequestValidator(doc, b.limits, b.formatRegistryCopy()), nil
}

// RoutedRequestValidator builds a [*RoutedRequestValidator] for requests whose
// [OperationAddress] is already known from application routing.
//
// PHP equivalent: ValidatorBuilder::getRoutedRequestValidator.
func (b *ValidatorBuilder) RoutedRequestValidator() (*RoutedRequestValidator, error) {
	doc, err := b.Document()
	if err != nil {
		return nil, err
	}
	return NewRoutedRequestValidator(doc, b.limits, b.formatRegistryCopy()), nil
}

// ResponseValidator builds a [*ResponseValidator].
//
// PHP equivalent: ValidatorBuilder::getResponseValidator.
func (b *ValidatorBuilder) ResponseValidator() (*ResponseValidator, error) {
	doc, err := b.Document()
	if err != nil {
		return nil, err
	}
	return NewResponseValidator(doc, b.limits, b.formatRegistryCopy()), nil
}

// CallbackRequestValidator builds a [*CallbackRequestValidator].
//
// PHP equivalent: ValidatorBuilder::getCallbackRequestValidator.
func (b *ValidatorBuilder) CallbackRequestValidator() (*CallbackRequestValidator, error) {
	doc, err := b.Document()
	if err != nil {
		return nil, err
	}
	return NewCallbackRequestValidator(doc, b.limits, b.formatRegistryCopy()), nil
}

// CallbackResponseValidator builds a [*CallbackResponseValidator].
//
// PHP equivalent: ValidatorBuilder::getCallbackResponseValidator.
func (b *ValidatorBuilder) CallbackResponseValidator() (*CallbackResponseValidator, error) {
	doc, err := b.Document()
	if err != nil {
		return nil, err
	}
	return NewCallbackResponseValidator(doc, b.limits, b.formatRegistryCopy()), nil
}

// Middleware builds a standard net/http middleware validating requests and
// responses against the OpenAPI document.
//
// PHP equivalent: League\OpenAPIValidation\PSR15\ValidationMiddlewareBuilder::getValidationMiddleware.
func (b *ValidatorBuilder) Middleware(opts ...MiddlewareOption) (*ValidationMiddleware, error) {
	reqVal, err := b.ServerRequestValidator()
	if err != nil {
		return nil, err
	}
	respVal := NewResponseValidator(reqVal.Document(), b.limits, b.formatRegistryCopy())
	return NewValidationMiddleware(reqVal, respVal, opts...), nil
}

// ServerRequestValidator validates incoming HTTP server requests against an
// OpenAPI document, matching path/server/operation and validating headers,
// cookies, body, query parameters, path parameters, and security schemes.
//
// PHP equivalent: League\OpenAPIValidation\PSR7\ServerRequestValidator.
type ServerRequestValidator struct {
	doc     *Document
	finder  *SpecFinder
	limits  Limits
	formats *FormatRegistry
	sv      *SchemaValidator
}

// NewServerRequestValidator constructs a [*ServerRequestValidator] directly
// from doc.
func NewServerRequestValidator(doc *Document, limits Limits, formats *FormatRegistry) *ServerRequestValidator {
	if err := limits.Validate(); err != nil {
		limits = DefaultLimits()
	}
	if formats == nil {
		formats = NewFormatRegistry()
	}
	return &ServerRequestValidator{
		doc:     doc,
		finder:  NewSpecFinder(doc),
		limits:  limits,
		formats: formats,
		sv:      NewSchemaValidator(ValidateAsRequest, WithSchemaLimits(limits), WithFormatRegistry(formats)),
	}
}

// Document returns the compiled [*Document] backing this validator.
//
// PHP equivalent: ReusableSchema::getSchema.
func (v *ServerRequestValidator) Document() *Document {
	return v.doc
}

// Validate matches req against the OpenAPI specification and validates headers,
// cookies, body, query arguments, path parameters, and security requirements.
// Returns the matched [OperationAddress] on success.
//
// PHP equivalent: ServerRequestValidator::validate.
func (v *ServerRequestValidator) Validate(req *http.Request) (OperationAddress, error) {
	if req == nil || req.URL == nil {
		return OperationAddress{}, newInvalidSchemaError("http.Request or Request.URL is nil", nil)
	}
	rawURI := req.URL.String()
	method := strings.ToLower(req.Method)

	finder := NewPathFinder(v.doc, rawURI, method)
	matches := finder.searchDetailed()
	if len(matches) == 0 {
		return OperationAddress{}, &ValidationError{
			Sentinel: ErrNoOperation,
			Part:     PartRouting,
			Address:  NewOperationAddress("", method),
			Message:  fmt.Sprintf("OpenAPI spec contains no matching operation for method %s", method),
		}
	}

	resolved, err := v.resolveUniqueOperation(matches, rawURI)
	if err != nil {
		return OperationAddress{}, err
	}
	if err := v.validateOperation(resolved.addr, resolved.serverBasePath, req, true); err != nil {
		return OperationAddress{}, err
	}
	return resolved.addr, nil
}

// resolveUniqueOperation narrows multiple structurally matching operations to
// one operation using path parameter schemas before any body, header, cookie,
// query, or security checks run. Unresolved ambiguity or zero matches fail
// closed with [ErrMultipleOperationsMismatch].
func (v *ServerRequestValidator) resolveUniqueOperation(matches []matchedOperation, rawURI string) (matchedOperation, error) {
	if len(matches) == 1 {
		return matches[0], nil
	}

	var matched []matchedOperation
	for _, cand := range matches {
		pathSpecs, err := v.finder.FindPathParams(cand.addr)
		if err != nil {
			if errors.Is(err, ErrInvalidSchema) || errors.Is(err, ErrLimitExceeded) {
				return matchedOperation{}, err
			}
			continue
		}
		err = validatePathParams(cand.addr, pathSpecs, rawURI, cand.serverBasePath, v.sv, v.limits)
		if err == nil {
			matched = append(matched, cand)
			continue
		}
		if errors.Is(err, ErrInvalidSchema) || errors.Is(err, ErrLimitExceeded) {
			return matchedOperation{}, err
		}
	}

	if len(matched) == 1 {
		return matched[0], nil
	}

	addrs := make([]OperationAddress, len(matches))
	parts := make([]string, len(matches))
	for i, m := range matches {
		addrs[i] = m.addr
		parts[i] = fmt.Sprintf("[%s,%s]", m.addr.Path, m.addr.Method)
	}
	msg := fmt.Sprintf("The given request matched these operations: %s. However, it matched not a single schema of theirs.", strings.Join(parts, ","))
	if len(matched) > 1 {
		msg = fmt.Sprintf("The given request ambiguously matched multiple operations: %s.", strings.Join(parts, ","))
	}
	return matchedOperation{}, &ValidationError{
		Sentinel:         ErrMultipleOperationsMismatch,
		Part:             PartRouting,
		MatchedAddresses: addrs,
		Message:          msg,
	}
}

func (v *ServerRequestValidator) validateOperation(addr OperationAddress, serverBasePath string, req *http.Request, checkSecurity bool) error {
	// Chain order matches PHP ServerRequestValidator:
	// 1. Headers -> 2. Cookies -> 3. Body -> 4. Query -> 5. Path -> 6. Security
	headerSpecs, err := v.finder.FindRequestHeaderSpecs(addr)
	if err != nil {
		return err
	}
	if err := validateRequestHeaders(addr, headerSpecs, req.Header, v.sv, v.limits); err != nil {
		return err
	}

	cookieSpecs, err := v.finder.FindCookieSpecs(addr)
	if err != nil {
		return err
	}
	if err := validateCookies(addr, cookieSpecs, req.Header, v.sv, v.limits); err != nil {
		return err
	}

	reqBodySpec, err := v.finder.FindRequestBodySpec(addr)
	if err != nil {
		return err
	}
	if reqBodySpec != nil {
		if err := validateBody(addr, addr.String(), reqBodySpec.Content, reqBodySpec.Required, reqBodySpec.Required, req.Header, &req.Body, req.MultipartForm, v.sv, v.limits); err != nil {
			return err
		}
	}

	querySpecs, err := v.finder.FindQuerySpecs(addr)
	if err != nil {
		return err
	}
	if err := validateQueryArgs(addr, querySpecs, req.URL.RawQuery, v.sv, v.limits); err != nil {
		return err
	}

	pathSpecs, err := v.finder.FindPathParams(addr)
	if err != nil {
		return err
	}
	if err := validatePathParams(addr, pathSpecs, req.URL.String(), serverBasePath, v.sv, v.limits); err != nil {
		return err
	}

	if checkSecurity {
		if err := validateSecurity(v.finder, addr, req, v.limits); err != nil {
			return err
		}
	}

	return nil
}

// RequestValidator validates outgoing/client HTTP requests against an OpenAPI
// document (headers, cookies, body, query arguments, and path parameters,
// without server-side security enforcement).
//
// PHP equivalent: League\OpenAPIValidation\PSR7\RequestValidator.
type RequestValidator struct {
	inner *ServerRequestValidator
}

// NewRequestValidator constructs a [*RequestValidator].
func NewRequestValidator(doc *Document, limits Limits, formats *FormatRegistry) *RequestValidator {
	return &RequestValidator{
		inner: NewServerRequestValidator(doc, limits, formats),
	}
}

// Document returns the compiled [*Document].
func (v *RequestValidator) Document() *Document {
	return v.inner.Document()
}

// Validate matches and validates req without enforcing security schemes.
//
// PHP equivalent: RequestValidator::validate.
func (v *RequestValidator) Validate(req *http.Request) (OperationAddress, error) {
	if req == nil || req.URL == nil {
		return OperationAddress{}, newInvalidSchemaError("http.Request or Request.URL is nil", nil)
	}
	rawURI := req.URL.String()
	method := strings.ToLower(req.Method)

	finder := NewPathFinder(v.inner.doc, rawURI, method)
	matches := finder.searchDetailed()
	if len(matches) == 0 {
		if len(finder.PathMatches()) > 0 {
			return OperationAddress{}, &ValidationError{
				Sentinel: ErrNoOperation,
				Part:     PartRouting,
				Address:  NewOperationAddress("", method),
				Message:  fmt.Sprintf("OpenAPI spec contains no matching operation for method %s", method),
			}
		}
		return OperationAddress{}, &ValidationError{
			Sentinel: ErrNoPath,
			Part:     PartRouting,
			Address:  NewOperationAddress("", method),
			Message:  "OpenAPI spec contains no matching path",
		}
	}

	resolved, err := v.inner.resolveUniqueOperation(matches, rawURI)
	if err != nil {
		return OperationAddress{}, err
	}
	if err := v.inner.validateOperation(resolved.addr, resolved.serverBasePath, req, false); err != nil {
		return OperationAddress{}, err
	}
	return resolved.addr, nil
}

// RoutedRequestValidator validates an incoming request against a known
// [OperationAddress] without running path discovery.
//
// PHP equivalent: League\OpenAPIValidation\PSR7\RoutedServerRequestValidator.
type RoutedRequestValidator struct {
	inner *ServerRequestValidator
}

// NewRoutedRequestValidator constructs a [*RoutedRequestValidator].
func NewRoutedRequestValidator(doc *Document, limits Limits, formats *FormatRegistry) *RoutedRequestValidator {
	return &RoutedRequestValidator{
		inner: NewServerRequestValidator(doc, limits, formats),
	}
}

// Document returns the compiled [*Document].
func (v *RoutedRequestValidator) Document() *Document {
	return v.inner.Document()
}

// Validate validates req against the explicitly provided operation addr.
//
// PHP equivalent: RoutedServerRequestValidator::validate.
func (v *RoutedRequestValidator) Validate(addr OperationAddress, req *http.Request) error {
	if req == nil || req.URL == nil {
		return newInvalidSchemaError("http.Request or Request.URL is nil", nil)
	}
	addr.Method = strings.ToLower(addr.Method)
	serverBase := v.inner.finder.findMatchingServerBase(addr, req.URL.String())
	return v.inner.validateOperation(addr, serverBase, req, true)
}

// ResponseValidator validates HTTP responses against an OpenAPI operation's
// response definitions (status code matching, response headers, and response
// body).
//
// PHP equivalent: League\OpenAPIValidation\PSR7\ResponseValidator.
type ResponseValidator struct {
	doc     *Document
	finder  *SpecFinder
	limits  Limits
	formats *FormatRegistry
	sv      *SchemaValidator
}

// NewResponseValidator constructs a [*ResponseValidator].
func NewResponseValidator(doc *Document, limits Limits, formats *FormatRegistry) *ResponseValidator {
	if err := limits.Validate(); err != nil {
		limits = DefaultLimits()
	}
	if formats == nil {
		formats = NewFormatRegistry()
	}
	return &ResponseValidator{
		doc:     doc,
		finder:  NewSpecFinder(doc),
		limits:  limits,
		formats: formats,
		sv:      NewSchemaValidator(ValidateAsResponse, WithSchemaLimits(limits), WithFormatRegistry(formats)),
	}
}

// Document returns the compiled [*Document].
func (v *ResponseValidator) Document() *Document {
	return v.doc
}

// Validate validates resp against the operation identified by opAddr and
// resp.StatusCode.
//
// PHP equivalent: ResponseValidator::validate.
func (v *ResponseValidator) Validate(opAddr OperationAddress, resp *http.Response) error {
	if resp == nil {
		return newInvalidSchemaError("http.Response is nil", nil)
	}
	respAddr := NewResponseAddress(opAddr.Path, opAddr.Method, resp.StatusCode)
	respSpec, err := v.finder.FindResponseSpec(respAddr)
	if err != nil {
		return err
	}

	if err := validateResponseHeaders(respAddr.OperationAddress, respAddr.String(), respSpec.Headers, resp.Header, v.sv, v.limits); err != nil {
		return err
	}
	return validateBody(respAddr.OperationAddress, respAddr.String(), respSpec.Content, true, false, resp.Header, &resp.Body, nil, v.sv, v.limits)
}

// CallbackRequestValidator validates an HTTP request sent to an OpenAPI
// callback operation.
//
// PHP equivalent: League\OpenAPIValidation\PSR7\CallbackRequestValidator.
type CallbackRequestValidator struct {
	doc     *Document
	finder  *SpecFinder
	limits  Limits
	formats *FormatRegistry
	sv      *SchemaValidator
}

// NewCallbackRequestValidator constructs a [*CallbackRequestValidator].
func NewCallbackRequestValidator(doc *Document, limits Limits, formats *FormatRegistry) *CallbackRequestValidator {
	if err := limits.Validate(); err != nil {
		limits = DefaultLimits()
	}
	if formats == nil {
		formats = NewFormatRegistry()
	}
	return &CallbackRequestValidator{
		doc:     doc,
		finder:  NewSpecFinder(doc),
		limits:  limits,
		formats: formats,
		sv:      NewSchemaValidator(ValidateAsRequest, WithSchemaLimits(limits), WithFormatRegistry(formats)),
	}
}

// Document returns the compiled [*Document].
func (v *CallbackRequestValidator) Document() *Document {
	return v.doc
}

// Validate validates req against cbAddr (headers, cookies, body, and query).
//
// PHP equivalent: CallbackRequestValidator::validate.
func (v *CallbackRequestValidator) Validate(cbAddr CallbackAddress, req *http.Request) error {
	if req == nil || req.URL == nil {
		return newInvalidSchemaError("http.Request or Request.URL is nil", nil)
	}
	headerSpecs, err := v.finder.FindCallbackParams(cbAddr, "header")
	if err != nil {
		return err
	}
	if err := validateRequestHeaders(cbAddr.OperationAddress, headerSpecs, req.Header, v.sv, v.limits); err != nil {
		return err
	}
	cookieSpecs, err := v.finder.FindCallbackParams(cbAddr, "cookie")
	if err != nil {
		return err
	}
	if err := validateCookies(cbAddr.OperationAddress, cookieSpecs, req.Header, v.sv, v.limits); err != nil {
		return err
	}
	reqBodySpec, err := v.finder.FindCallbackRequestBodySpec(cbAddr)
	if err != nil {
		return err
	}
	if reqBodySpec != nil {
		if err := validateBody(cbAddr.OperationAddress, cbAddr.String(), reqBodySpec.Content, reqBodySpec.Required, reqBodySpec.Required, req.Header, &req.Body, req.MultipartForm, v.sv, v.limits); err != nil {
			return err
		}
	}
	querySpecs, err := v.finder.FindCallbackParams(cbAddr, "query")
	if err != nil {
		return err
	}
	return validateQueryArgs(cbAddr.OperationAddress, querySpecs, req.URL.RawQuery, v.sv, v.limits)
}

// CallbackResponseValidator validates an HTTP response returned by an OpenAPI
// callback operation.
//
// PHP equivalent: League\OpenAPIValidation\PSR7\CallbackResponseValidator.
type CallbackResponseValidator struct {
	doc     *Document
	finder  *SpecFinder
	limits  Limits
	formats *FormatRegistry
	sv      *SchemaValidator
}

// NewCallbackResponseValidator constructs a [*CallbackResponseValidator].
func NewCallbackResponseValidator(doc *Document, limits Limits, formats *FormatRegistry) *CallbackResponseValidator {
	if err := limits.Validate(); err != nil {
		limits = DefaultLimits()
	}
	if formats == nil {
		formats = NewFormatRegistry()
	}
	return &CallbackResponseValidator{
		doc:     doc,
		finder:  NewSpecFinder(doc),
		limits:  limits,
		formats: formats,
		sv:      NewSchemaValidator(ValidateAsResponse, WithSchemaLimits(limits), WithFormatRegistry(formats)),
	}
}

// Document returns the compiled [*Document].
func (v *CallbackResponseValidator) Document() *Document {
	return v.doc
}

// Validate validates resp against cbAddr and resp.StatusCode.
//
// PHP equivalent: CallbackResponseValidator::validate.
func (v *CallbackResponseValidator) Validate(cbAddr CallbackAddress, resp *http.Response) error {
	if resp == nil {
		return newInvalidSchemaError("http.Response is nil", nil)
	}
	addr := NewCallbackResponseAddress(cbAddr.Path, cbAddr.Method, cbAddr.CallbackName, cbAddr.CallbackMethod, resp.StatusCode)
	respSpec, err := v.finder.FindCallbackResponseSpec(addr)
	if err != nil {
		return err
	}
	if err := validateResponseHeaders(addr.OperationAddress, addr.String(), respSpec.Headers, resp.Header, v.sv, v.limits); err != nil {
		return err
	}
	return validateBody(addr.OperationAddress, addr.String(), respSpec.Content, true, false, resp.Header, &resp.Body, nil, v.sv, v.limits)
}
