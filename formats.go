package openapivalidator

import (
	"encoding/base64"
	"math"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	jsonschema "github.com/bowerbird-si/laravel-go-json-schema"
	uri "github.com/bowerbird-si/laravel-go-uri"
)

// FormatFunc validates a single schema value against a named OpenAPI format.
//
// PHP equivalent: callable passed to FormatsContainer::registerFormat.
type FormatFunc func(value any) bool

// FormatRegistry holds format validators keyed by OpenAPI schema type and
// format name (for example, ("string", "email") or ("number", "float")).
//
// It is safe for concurrent reads and writes.
//
// PHP equivalent: League\OpenAPIValidation\Schema\TypeFormats\FormatsContainer.
type FormatRegistry struct {
	mu      sync.RWMutex
	formats map[string]map[string]FormatFunc
}

// NewFormatRegistry creates a [FormatRegistry] pre-populated with the built-in
// OpenAPI format validators matching league/openapi-psr7-validator 0.24.
func NewFormatRegistry() *FormatRegistry {
	r := &FormatRegistry{
		formats: make(map[string]map[string]FormatFunc),
	}
	r.AddDefaults()
	return r
}

// Clone returns an independent deep copy of r.
func (r *FormatRegistry) Clone() *FormatRegistry {
	if r == nil {
		return NewFormatRegistry()
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := &FormatRegistry{
		formats: make(map[string]map[string]FormatFunc, len(r.formats)),
	}
	for typ, m := range r.formats {
		cp := make(map[string]FormatFunc, len(m))
		for k, fn := range m {
			cp[k] = fn
		}
		out.formats[typ] = cp
	}
	return out
}

// Flush removes all registered format validators from r.
//
// PHP equivalent: FormatsContainer::flush.
func (r *FormatRegistry) Flush() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.formats = make(map[string]map[string]FormatFunc)
}

// AddDefaults registers the package's built-in format validators into r.
//
// PHP equivalent: FormatsContainer::addDefaults.
func (r *FormatRegistry) AddDefaults() {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.registerLocked("string", "byte", formatStringByte)
	r.registerLocked("string", "date", formatStringDate)
	r.registerLocked("string", "date-time", formatStringDateTime)
	r.registerLocked("string", "email", formatStringEmail)
	r.registerLocked("string", "hostname", formatStringHostname)
	r.registerLocked("string", "uri", formatStringURI)
	r.registerLocked("string", "uuid", formatStringUUID)
	r.registerLocked("string", "ipv4", formatStringIPv4)
	r.registerLocked("string", "ipv6", formatStringIPv6)

	r.registerLocked("number", "float", formatNumberFloat)
	r.registerLocked("number", "double", formatNumberDouble)
}

// Register adds or replaces a format validator for (typ, format).
//
// PHP equivalent: FormatsContainer::registerFormat.
func (r *FormatRegistry) Register(typ, format string, fn FormatFunc) {
	if r == nil || typ == "" || format == "" || fn == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.registerLocked(typ, format, fn)
}

func (r *FormatRegistry) registerLocked(typ, format string, fn FormatFunc) {
	if r.formats == nil {
		r.formats = make(map[string]map[string]FormatFunc)
	}
	if r.formats[typ] == nil {
		r.formats[typ] = make(map[string]FormatFunc)
	}
	r.formats[typ][format] = fn
}

// Get returns the format validator registered for (typ, format), or nil if none
// is registered.
//
// PHP equivalent: FormatsContainer::getFormat.
func (r *FormatRegistry) Get(typ, format string) FormatFunc {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if m := r.formats[typ]; m != nil {
		return m[format]
	}
	return nil
}

// Shared stateless json-schema validator used for standard format checks
// (date, email, hostname, ipv4, ipv6, uuid) where behaviour matches PHP.
var formatJSValidator = jsonschema.NewValidator(
	jsonschema.WithDefaultDialect(jsonschema.Draft4),
)

func checkJSONSchemaStringFormat(format, value string) bool {
	res, err := formatJSValidator.Validate(value, map[string]any{
		"type":   "string",
		"format": format,
	})
	return err == nil && res.Valid()
}

// formatStringByte matches PHP StringByte: base64_encode(base64_decode($v, true)) === $v.
func formatStringByte(v any) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	decoded, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return false
	}
	return base64.StdEncoding.EncodeToString(decoded) == s
}

// formatStringDate matches PHP StringDate: strict YYYY-MM-DD calendar date.
func formatStringDate(v any) bool {
	s, ok := v.(string)
	if !ok || len(s) != 10 {
		return false
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return false
	}
	return t.Format("2006-01-02") == s
}

var rfc3339DateTimeRe = regexp.MustCompile(`^([0-9]{4})-([0-9]{2})-([0-9]{2})[T ]([0-9]{2}):([0-9]{2}):([0-9]{2})(?:\.([0-9]{1,9}))?(Z|[z]|[+-][0-9]{2}:[0-9]{2})$`)

// formatStringDateTime matches PHP StringDateTime: RFC 3339 with 'T' or space
// separator, optional fractional seconds, timezone offset or Z, and leap second
// support.
func formatStringDateTime(v any) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	m := rfc3339DateTimeRe.FindStringSubmatch(s)
	if m == nil {
		return false
	}
	dateStr := m[1] + "-" + m[2] + "-" + m[3]
	if !formatStringDate(dateStr) {
		return false
	}
	hour, _ := strconv.Atoi(m[4])
	minute, _ := strconv.Atoi(m[5])
	sec, _ := strconv.Atoi(m[6])
	if hour > 23 || minute > 59 || sec > 60 {
		return false
	}
	tz := m[8]
	if tz != "Z" && tz != "z" {
		tzH, _ := strconv.Atoi(tz[1:3])
		tzM, _ := strconv.Atoi(tz[4:6])
		if tzH > 23 || tzM > 59 {
			return false
		}
	}
	return true
}

// formatStringEmail matches PHP filter_var($v, FILTER_VALIDATE_EMAIL) using
// laravel-go-json-schema's email format validator plus PHP's domain-dot check.
func formatStringEmail(v any) bool {
	s, ok := v.(string)
	if !ok || s == "" || len(s) > 320 {
		return false
	}
	if !checkJSONSchemaStringFormat("email", s) {
		return false
	}
	at := strings.LastIndexByte(s, '@')
	if at <= 0 || at >= len(s)-1 {
		return false
	}
	host := s[at+1:]
	// PHP FILTER_VALIDATE_EMAIL rejects single-label domains without dots
	// unless enclosed as an IP literal.
	if !strings.HasPrefix(host, "[") && !strings.Contains(host, ".") {
		return false
	}
	return true
}

// formatStringHostname matches PHP filter_var($v, FILTER_VALIDATE_DOMAIN) using
// laravel-go-json-schema's hostname validator.
func formatStringHostname(v any) bool {
	s, ok := v.(string)
	if !ok || s == "" {
		return false
	}
	return checkJSONSchemaStringFormat("hostname", s)
}

// formatStringURI matches PHP StringURI (League\Uri\UriString::parse) using
// github.com/bowerbird-si/laravel-go-uri.
func formatStringURI(v any) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	_, err := uri.ParseComponents(s)
	return err == nil
}

var uuidFormatRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// formatStringUUID matches PHP StringUUID.
func formatStringUUID(v any) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	return uuidFormatRe.MatchString(s)
}

// formatStringIPv4 matches PHP StringIP4.
func formatStringIPv4(v any) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	addr, err := netip.ParseAddr(s)
	return err == nil && addr.Is4() && addr.Zone() == ""
}

// formatStringIPv6 matches PHP StringIP6.
func formatStringIPv6(v any) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	addr, err := netip.ParseAddr(s)
	return err == nil && addr.Is6() && addr.Zone() == ""
}

// formatNumberFloat matches PHP NumberFloat.
func formatNumberFloat(v any) bool {
	f, ok := asFloat64(v)
	return ok && !math.IsNaN(f) && !math.IsInf(f, 0)
}

// formatNumberDouble matches PHP NumberDouble.
func formatNumberDouble(v any) bool {
	f, ok := asFloat64(v)
	return ok && !math.IsNaN(f) && !math.IsInf(f, 0)
}
