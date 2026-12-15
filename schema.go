package openapivalidator

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	jsonschema "github.com/bowerbird-si/laravel-go-json-schema"
)

// ValidationMode controls readOnly and writeOnly handling during schema
// validation.
//
// PHP equivalent: SchemaValidator::VALIDATE_AS_REQUEST and
// SchemaValidator::VALIDATE_AS_RESPONSE.
type ValidationMode int

const (
	// ValidateAsRequest validates request payloads: readOnly properties are
	// exempt from required.
	ValidateAsRequest ValidationMode = 0
	// ValidateAsResponse validates response payloads: writeOnly properties are
	// exempt from required.
	ValidateAsResponse ValidationMode = 1
)

// SchemaValidator validates arbitrary decoded values against an OpenAPI 3.0 or
// 3.1 [*Schema].
//
// PHP equivalent: League\OpenAPIValidation\Schema\SchemaValidator.
type SchemaValidator struct {
	mode    ValidationMode
	limits  Limits
	formats *FormatRegistry
	jsVal   *jsonschema.Validator
	reMu    sync.RWMutex
	reCache map[string]*regexp.Regexp
	reOrder []string
}

// SchemaValidatorOption configures a [SchemaValidator].
type SchemaValidatorOption func(*SchemaValidator)

// WithSchemaLimits sets resource limits on a [SchemaValidator].
func WithSchemaLimits(limits Limits) SchemaValidatorOption {
	return func(v *SchemaValidator) {
		v.limits = limits
	}
}

// WithFormatRegistry uses a custom [FormatRegistry] on a [SchemaValidator].
func WithFormatRegistry(reg *FormatRegistry) SchemaValidatorOption {
	return func(v *SchemaValidator) {
		if reg != nil {
			v.formats = reg
		}
	}
}

// NewSchemaValidator constructs a [SchemaValidator] in the given
// [ValidationMode] (defaulting to [ValidateAsResponse] if an invalid mode is
// passed).
//
// PHP equivalent: new League\OpenAPIValidation\Schema\SchemaValidator($strategy).
func NewSchemaValidator(mode ValidationMode, opts ...SchemaValidatorOption) *SchemaValidator {
	v := &SchemaValidator{
		mode:    mode,
		limits:  DefaultLimits(),
		formats: NewFormatRegistry(),
		reCache: make(map[string]*regexp.Regexp),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(v)
		}
	}
	v.jsVal = jsonschema.NewValidator(
		jsonschema.WithDefaultDialect(jsonschema.Draft4),
		jsonschema.WithLimits(jsonschema.Limits{
			MaxDepth:                  v.limits.MaxSchemaDepth,
			MaxRefSteps:               v.limits.MaxRefSteps,
			MaxErrors:                 100,
			MaxPatternLength:          v.limits.MaxPatternLength,
			MaxRegexCacheEntries:      v.limits.MaxRegexCacheEntries,
			MaxSchemaBytes:            int(min(v.limits.MaxDocumentBytes, math.MaxInt)),
			MaxDocumentBytes:          int(min(v.limits.MaxBodyBytes, math.MaxInt)),
			MaxUniqueItemsComparisons: v.limits.MaxUniqueItemsComparisons,
		}),
	)
	return v
}

// Formats returns the validator's [FormatRegistry].
func (v *SchemaValidator) Formats() *FormatRegistry {
	return v.formats
}

// schemaBudget bounds total schema evaluation work and retained combinator
// errors across an entire validation call.
type schemaBudget struct {
	steps     int
	maxSteps  int
	errors    int
	maxErrors int
}

// Validate checks data against schema and attaches breadcrumb pointers to any
// returned [*SchemaError].
//
// PHP equivalent: League\OpenAPIValidation\Schema\SchemaValidator::validate.
func (v *SchemaValidator) Validate(data any, schema *Schema, breadCrumb ...*BreadCrumb) error {
	var bc *BreadCrumb
	if len(breadCrumb) > 0 && breadCrumb[0] != nil {
		bc = breadCrumb[0]
	} else {
		bc = NewBreadCrumb()
	}
	budget := &schemaBudget{
		maxSteps:  v.limits.MaxSchemaSteps,
		maxErrors: v.limits.MaxCombinatorErrors,
	}
	if budget.maxSteps <= 0 {
		budget.maxSteps = DefaultLimits().MaxSchemaSteps
	}
	if budget.maxErrors <= 0 {
		budget.maxErrors = DefaultLimits().MaxCombinatorErrors
	}
	return v.validateAt(data, schema, bc, 0, budget)
}

func (v *SchemaValidator) validateAt(data any, schema *Schema, bc *BreadCrumb, depth int, budget *schemaBudget) error {
	budget.steps++
	if budget.steps > budget.maxSteps {
		return fmt.Errorf("%w: schema evaluation exceeded MaxSchemaSteps (%d)", ErrLimitExceeded, budget.maxSteps)
	}
	if depth > v.limits.MaxSchemaDepth {
		return fmt.Errorf("%w: schema recursion depth exceeded MaxSchemaDepth (%d)", ErrLimitExceeded, v.limits.MaxSchemaDepth)
	}
	if schema == nil {
		return nil
	}
	if schema.BooleanSchema != nil {
		if !*schema.BooleanSchema {
			err := newKeywordMismatch("schema", data, "Schema rejects all values")
			err.hydrateBreadCrumb(bc)
			return err
		}
		return nil
	}

	err := v.validateKeywords(data, schema, bc, depth, budget)
	if err != nil {
		var se *SchemaError
		if errors.As(err, &se) {
			se.hydrateBreadCrumb(bc)
		}
	}
	return err
}

func (v *SchemaValidator) validateKeywords(data any, schema *Schema, bc *BreadCrumb, depth int, budget *schemaBudget) error {
	// 1. Nullable (OpenAPI 3.0 nullable and OpenAPI 3.1 type array including "null"):
	//    - explicit nullable: true/false takes precedence
	//    - otherwise if type is present, null is allowed only if "null" is in type
	//    - otherwise (no type, no nullable) null is allowed
	nullableAllowed := false
	if schema.Nullable != nil {
		nullableAllowed = *schema.Nullable
	} else if !schema.HasType {
		nullableAllowed = true
	} else if schemaNullableByType(schema) {
		nullableAllowed = true
	}
	if data == nil {
		if !nullableAllowed {
			return newKeywordMismatch("nullable", data, "Value cannot be null")
		}
		// Null values skip type-specific keywords (string/number/array/object),
		// but still enforce enum, const, and composition keywords.
		if schema.HasEnum {
			if err := v.validateEnum(data, schema.Enum); err != nil {
				return err
			}
		}
		if schema.HasConst {
			if !valuesStrictlyEqual(data, schema.Const) {
				return newKeywordMismatch("const", data, "Value does not match const")
			}
		}
		return v.validateCombinators(data, schema, bc, depth, budget)
	}

	// 2. Type and format.
	if schema.HasType {
		if err := v.validateTypeAndFormat(data, schema); err != nil {
			return err
		}
	}

	// For OpenAPI 3.1 union types (e.g. type: [object, string]) or untyped
	// schemas, type-specific keywords apply only when the runtime value has the
	// matching JSON type.
	isUnionOrUntyped := !schema.HasType || len(schema.Types) > 1
	_, isStrVal := data.(string)
	_, isArrVal := asSlice(data)
	_, isMapVal := data.(map[string]any)
	_, isNumVal := asFloat64(data)
	if _, isBoolVal := data.(bool); isBoolVal {
		isNumVal = false
	}
	isObjVal := isMapVal || (schemaHasType(schema, "object") && !schemaHasType(schema, "array") && isArrVal && len(data.([]any)) == 0)

	// 3. Numeric keywords.
	if !isUnionOrUntyped || isNumVal {
		if schema.MultipleOf != nil {
			if err := v.validateMultipleOf(data, *schema.MultipleOf); err != nil {
				return err
			}
		}
		if schema.Maximum != nil {
			excl := schema.ExclusiveMaximum != nil && *schema.ExclusiveMaximum
			if err := v.validateMaximum(data, *schema.Maximum, excl); err != nil {
				return err
			}
		}
		if schema.ExclusiveMaximumNum != nil {
			if err := v.validateMaximum(data, *schema.ExclusiveMaximumNum, true); err != nil {
				return err
			}
		}
		if schema.Minimum != nil {
			excl := schema.ExclusiveMinimum != nil && *schema.ExclusiveMinimum
			if err := v.validateMinimum(data, *schema.Minimum, excl); err != nil {
				return err
			}
		}
		if schema.ExclusiveMinimumNum != nil {
			if err := v.validateMinimum(data, *schema.ExclusiveMinimumNum, true); err != nil {
				return err
			}
		}
	}

	// 4. String keywords.
	if !isUnionOrUntyped || isStrVal {
		if schema.MaxLength != nil {
			if err := v.validateMaxLength(data, *schema.MaxLength); err != nil {
				return err
			}
		}
		if schema.MinLength != nil {
			if err := v.validateMinLength(data, *schema.MinLength); err != nil {
				return err
			}
		}
		if schema.Pattern != nil {
			if err := v.validatePattern(data, *schema.Pattern); err != nil {
				return err
			}
		}
	}

	// 5. Array keywords.
	if !isUnionOrUntyped || isArrVal {
		if schema.MaxItems != nil {
			if err := v.validateMaxItems(data, *schema.MaxItems); err != nil {
				return err
			}
		}
		if schema.MinItems != nil {
			if err := v.validateMinItems(data, *schema.MinItems); err != nil {
				return err
			}
		}
		if schema.UniqueItems != nil && *schema.UniqueItems {
			if err := v.validateUniqueItems(data, budget); err != nil {
				return err
			}
		}
	}

	// 6. Object size and required keywords.
	if !isUnionOrUntyped || isObjVal {
		if schema.MaxProperties != nil {
			if err := v.validateMaxProperties(data, *schema.MaxProperties); err != nil {
				return err
			}
		}
		if schema.MinProperties != nil {
			if err := v.validateMinProperties(data, *schema.MinProperties); err != nil {
				return err
			}
		}
		if schema.HasRequired {
			if err := v.validateRequired(data, schema, bc); err != nil {
				return err
			}
		}
	}

	// 7. Enum and const.
	if schema.HasEnum {
		if err := v.validateEnum(data, schema.Enum); err != nil {
			return err
		}
	}
	if schema.HasConst {
		if !valuesStrictlyEqual(data, schema.Const) {
			return newKeywordMismatch("const", data, "Value does not match const")
		}
	}

	// 8. Array items and OpenAPI 3.1 prefixItems.
	if !isUnionOrUntyped || isArrVal {
		if len(schema.PrefixItems) > 0 {
			if arr, ok := asSlice(data); ok {
				for i, itemSchema := range schema.PrefixItems {
					if i >= len(arr) {
						break
					}
					if err := v.validateAt(arr[i], itemSchema, bc.AddCrumb(i), depth+1, budget); err != nil {
						return err
					}
				}
			}
		}
		if schema.Items != nil {
			if err := v.validateItems(data, schema, bc, depth, budget); err != nil {
				return err
			}
		}
	}

	// 9. Object properties, patternProperties, and additionalProperties.
	hasObjectKeywords := len(schema.Properties) > 0 || len(schema.PatternProperties) > 0 || schema.AdditionalProperties != nil || schema.AdditionalPropertiesRef != nil
	if hasObjectKeywords && isObjVal {
		if err := v.validateProperties(data, schema, bc, depth, budget); err != nil {
			return err
		}
	}

	// 10. Combinators: allOf, oneOf, anyOf, not.
	return v.validateCombinators(data, schema, bc, depth, budget)
}

func (v *SchemaValidator) validateCombinators(data any, schema *Schema, bc *BreadCrumb, depth int, budget *schemaBudget) error {
	if len(schema.AllOf) > 0 {
		for _, sub := range schema.AllOf {
			if err := v.validateAt(data, sub, bc, depth+1, budget); err != nil {
				return err
			}
		}
	}
	if len(schema.OneOf) > 0 {
		if err := v.validateOneOf(data, schema.OneOf, bc, depth, budget); err != nil {
			return err
		}
	}
	if len(schema.AnyOf) > 0 {
		if err := v.validateAnyOf(data, schema.AnyOf, bc, depth, budget); err != nil {
			return err
		}
	}
	if schema.Not != nil {
		if err := v.validateNot(data, schema.Not, bc, depth, budget); err != nil {
			return err
		}
	}
	return nil
}

func schemaNullableByType(s *Schema) bool {
	return slices.Contains(s.Types, "null")
}

func schemaHasType(s *Schema, target string) bool {
	return slices.Contains(s.Types, target)
}

func (v *SchemaValidator) validateTypeAndFormat(data any, schema *Schema) error {
	matchedType := ""
	for _, t := range schema.Types {
		switch t {
		case "object":
			if _, ok := data.(map[string]any); ok {
				matchedType = t
			} else if arr, ok := data.([]any); ok && len(arr) == 0 {
				// PHP represents empty JSON object `{}` and empty JSON array `[]` as `[]`.
				matchedType = t
			}
		case "array":
			if _, ok := data.([]any); ok {
				matchedType = t
			}
		case "boolean":
			if _, ok := data.(bool); ok {
				matchedType = t
			}
		case "number":
			if _, ok := data.(string); !ok {
				if f, ok := asFloat64(data); ok && !math.IsNaN(f) && !math.IsInf(f, 0) {
					matchedType = t
				}
			}
		case "integer":
			if isIntegerValue(data) {
				matchedType = t
			}
		case "string":
			if _, ok := data.(string); ok {
				matchedType = t
			}
		case "null":
			if data == nil {
				matchedType = t
			}
		default:
			return newInvalidSchemaError(fmt.Sprintf("Type '%s' is unexpected.", t), nil)
		}
	}

	if matchedType == "" {
		return newTypeMismatch(schema.Types, data)
	}

	if schema.Format == "" {
		return nil
	}

	fn := v.formats.Get(matchedType, schema.Format)
	if fn == nil {
		return nil
	}
	if !fn(data) {
		return newFormatMismatch(schema.Format, data, matchedType)
	}
	return nil
}

func (v *SchemaValidator) validateMultipleOf(data any, multipleOf float64) error {
	num, ok := asFloat64(data)
	if !ok {
		return newInvalidSchemaError("multipleOf expects numeric data", nil)
	}
	if multipleOf <= 0 || math.IsNaN(multipleOf) || math.IsInf(multipleOf, 0) {
		return newInvalidSchemaError("multipleOf must be a positive number", nil)
	}
	const epsilon = 1e-8
	quotient := math.Round((num/multipleOf)*1e8) / 1e8
	frac := math.Abs(quotient - math.Trunc(quotient))
	if frac > epsilon {
		return newKeywordMismatch("multipleOf", data, fmt.Sprintf("Division by %v did not resulted in integer", multipleOf))
	}
	return nil
}

func (v *SchemaValidator) validateMaximum(data any, maximum float64, exclusive bool) error {
	num, ok := asFloat64(data)
	if !ok {
		return newInvalidSchemaError("maximum expects numeric data", nil)
	}
	res, err := v.jsVal.Validate(num, map[string]any{
		"maximum":          maximum,
		"exclusiveMaximum": exclusive,
	})
	if err != nil {
		return newInvalidSchemaError(err.Error(), err)
	}
	if !res.Valid() {
		if exclusive {
			return newKeywordMismatch("maximum", data, fmt.Sprintf("Value must be less than %v", maximum))
		}
		return newKeywordMismatch("maximum", data, fmt.Sprintf("Value must be less or equal to %v", maximum))
	}
	return nil
}

func (v *SchemaValidator) validateMinimum(data any, minimum float64, exclusive bool) error {
	num, ok := asFloat64(data)
	if !ok {
		return newInvalidSchemaError("minimum expects numeric data", nil)
	}
	res, err := v.jsVal.Validate(num, map[string]any{
		"minimum":          minimum,
		"exclusiveMinimum": exclusive,
	})
	if err != nil {
		return newInvalidSchemaError(err.Error(), err)
	}
	if !res.Valid() {
		if exclusive {
			return newKeywordMismatch("minimum", data, fmt.Sprintf("Value must be greater than %v", minimum))
		}
		return newKeywordMismatch("minimum", data, fmt.Sprintf("Value must be greater or equal to %v", minimum))
	}
	return nil
}

func (v *SchemaValidator) validateMaxLength(data any, maxLength int) error {
	s, ok := data.(string)
	if !ok {
		return newInvalidSchemaError("maxLength expects string data", nil)
	}
	if maxLength < 0 {
		return newInvalidSchemaError("maxLength must be non-negative", nil)
	}
	if utf8.RuneCountInString(s) > maxLength {
		return newKeywordMismatch("maxLength", data, fmt.Sprintf("String length must be shorter or equal to %d", maxLength))
	}
	return nil
}

func (v *SchemaValidator) validateMinLength(data any, minLength int) error {
	s, ok := data.(string)
	if !ok {
		return newInvalidSchemaError("minLength expects string data", nil)
	}
	if minLength < 0 {
		return newInvalidSchemaError("minLength must be non-negative", nil)
	}
	if utf8.RuneCountInString(s) < minLength {
		return newKeywordMismatch("minLength", data, fmt.Sprintf("String length must be longer or equal to %d", minLength))
	}
	return nil
}

func (v *SchemaValidator) validatePattern(data any, pattern string) error {
	s, ok := data.(string)
	if !ok {
		return newInvalidSchemaError("pattern expects string data", nil)
	}
	re, err := v.compileRegex(pattern)
	if err != nil {
		return err
	}
	if !re.MatchString(s) {
		return newKeywordMismatch("pattern", data, fmt.Sprintf("Data does not match pattern '%s'", pattern))
	}
	return nil
}

func (v *SchemaValidator) compileRegex(pattern string) (*regexp.Regexp, error) {
	if len(pattern) > v.limits.MaxPatternLength {
		return nil, fmt.Errorf("%w: pattern length exceeds MaxPatternLength (%d)", ErrLimitExceeded, v.limits.MaxPatternLength)
	}
	v.reMu.RLock()
	if re, ok := v.reCache[pattern]; ok {
		v.reMu.RUnlock()
		return re, nil
	}
	v.reMu.RUnlock()

	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, newInvalidSchemaError(fmt.Sprintf("invalid regular expression %q: %v", pattern, err), err)
	}

	v.reMu.Lock()
	defer v.reMu.Unlock()
	if existing, ok := v.reCache[pattern]; ok {
		return existing, nil
	}
	if len(v.reCache) >= v.limits.MaxRegexCacheEntries && len(v.reOrder) > 0 {
		evict := v.reOrder[0]
		v.reOrder = v.reOrder[1:]
		delete(v.reCache, evict)
	}
	v.reCache[pattern] = re
	v.reOrder = append(v.reOrder, pattern)
	return re, nil
}

func (v *SchemaValidator) validateMaxItems(data any, maxItems int) error {
	arr, ok := asSlice(data)
	if !ok {
		return newInvalidSchemaError("maxItems expects array data", nil)
	}
	if maxItems < 0 {
		return newInvalidSchemaError("maxItems must be non-negative", nil)
	}
	if len(arr) > maxItems {
		return newKeywordMismatch("maxItems", data, fmt.Sprintf("Size of an array must be less or equal to %d", maxItems))
	}
	return nil
}

func (v *SchemaValidator) validateMinItems(data any, minItems int) error {
	arr, ok := asSlice(data)
	if !ok {
		return newInvalidSchemaError("minItems expects array data", nil)
	}
	if minItems < 0 {
		return newInvalidSchemaError("minItems must be non-negative", nil)
	}
	if len(arr) < minItems {
		return newKeywordMismatch("minItems", data, fmt.Sprintf("Size of an array must be greater or equal to %d", minItems))
	}
	return nil
}

func (v *SchemaValidator) validateUniqueItems(data any, budget *schemaBudget) error {
	arr, ok := asSlice(data)
	if !ok {
		return newInvalidSchemaError("uniqueItems expects array data", nil)
	}
	if len(arr) <= 1 {
		return nil
	}
	maxWork := v.limits.MaxUniqueItemsComparisons
	// Avoid preallocating proportional to untrusted array length.
	seen := make(map[string][]any, min(len(arr), min(maxWork, 64)))
	work := 0
	for _, item := range arr {
		work++
		budget.steps++
		if work > maxWork {
			return fmt.Errorf("%w: uniqueItems exceeded MaxUniqueItemsComparisons (%d)", ErrLimitExceeded, maxWork)
		}
		if budget.steps > budget.maxSteps {
			return fmt.Errorf("%w: schema evaluation exceeded MaxSchemaSteps (%d)", ErrLimitExceeded, budget.maxSteps)
		}
		var sb strings.Builder
		if err := writeCanonicalItemKey(&sb, item, 0, v.limits.MaxSchemaDepth, &work, maxWork); err != nil {
			return err
		}
		key := sb.String()
		for _, prev := range seen[key] {
			work++
			if work > maxWork {
				return fmt.Errorf("%w: uniqueItems exceeded MaxUniqueItemsComparisons (%d)", ErrLimitExceeded, maxWork)
			}
			if valuesStrictlyEqual(prev, item) {
				return newKeywordMismatch("uniqueItems", data, "All array items must be unique")
			}
		}
		seen[key] = append(seen[key], item)
	}
	return nil
}

func writeCanonicalItemKey(sb *strings.Builder, v any, depth, maxDepth int, work *int, maxWork int) error {
	if depth > maxDepth {
		return fmt.Errorf("%w: uniqueItems nesting exceeded MaxSchemaDepth (%d)", ErrLimitExceeded, maxDepth)
	}
	*work++
	if *work > maxWork {
		return fmt.Errorf("%w: uniqueItems exceeded MaxUniqueItemsComparisons (%d)", ErrLimitExceeded, maxWork)
	}
	switch x := v.(type) {
	case nil:
		sb.WriteString("null")
	case bool:
		if x {
			sb.WriteString("bool:true")
		} else {
			sb.WriteString("bool:false")
		}
	case int:
		fmt.Fprintf(sb, "int:%d", x)
	case int64:
		fmt.Fprintf(sb, "int:%d", x)
	case float64:
		fmt.Fprintf(sb, "float:%.17g", x)
	case string:
		fmt.Fprintf(sb, "str:%d:%s", len(x), x)
	case []any:
		sb.WriteByte('[')
		for i, elem := range x {
			if i > 0 {
				sb.WriteByte(',')
			}
			if err := writeCanonicalItemKey(sb, elem, depth+1, maxDepth, work, maxWork); err != nil {
				return err
			}
		}
		sb.WriteByte(']')
	case map[string]any:
		sb.WriteByte('{')
		for i, k := range sortedMapKeys(x) {
			if i > 0 {
				sb.WriteByte(',')
			}
			fmt.Fprintf(sb, "%d:%s=", len(k), k)
			if err := writeCanonicalItemKey(sb, x[k], depth+1, maxDepth, work, maxWork); err != nil {
				return err
			}
		}
		sb.WriteByte('}')
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return newInvalidSchemaError("unable to compare uniqueItems element", err)
		}
		sb.WriteString("json:")
		sb.Write(b)
	}
	return nil
}

func (v *SchemaValidator) validateMaxProperties(data any, maxProps int) error {
	obj, ok := asObjectMap(data)
	if !ok {
		return newInvalidSchemaError("maxProperties expects object data", nil)
	}
	if maxProps < 0 {
		return newInvalidSchemaError("maxProperties must be non-negative", nil)
	}
	if len(obj) > maxProps {
		return newKeywordMismatch("maxProperties", data, fmt.Sprintf("The number of object's properties must be less or equal to %d", maxProps))
	}
	return nil
}

func (v *SchemaValidator) validateMinProperties(data any, minProps int) error {
	obj, ok := asObjectMap(data)
	if !ok {
		return newInvalidSchemaError("minProperties expects object data", nil)
	}
	if minProps < 0 {
		return newInvalidSchemaError("minProperties must be non-negative", nil)
	}
	if len(obj) < minProps {
		return newKeywordMismatch("minProperties", data, fmt.Sprintf("The number of object's properties must be greater or equal to %d", minProps))
	}
	return nil
}

func (v *SchemaValidator) validateRequired(data any, schema *Schema, bc *BreadCrumb) error {
	obj, ok := asObjectMap(data)
	if !ok {
		return newInvalidSchemaError("required expects object data", nil)
	}
	for _, reqProp := range schema.Required {
		if _, exists := obj[reqProp]; exists {
			continue
		}
		if propSchema := schema.Properties[reqProp]; propSchema != nil {
			if propSchema.WriteOnly && v.mode == ValidateAsResponse {
				continue
			}
			if propSchema.ReadOnly && v.mode == ValidateAsRequest {
				continue
			}
		}
		err := newKeywordMismatch("required", data, fmt.Sprintf("Required property '%s' must be present in the object", reqProp))
		err.BreadCrumb = bc.AddCrumb(reqProp)
		return err
	}
	return nil
}

func (v *SchemaValidator) validateEnum(data any, enum []any) error {
	if len(enum) == 0 {
		return newInvalidSchemaError("enum must have at least one element", nil)
	}
	for _, allowed := range enum {
		if valuesStrictlyEqual(data, allowed) {
			return nil
		}
	}
	return newKeywordMismatch("enum", data, "Value must be present in the enum")
}

func (v *SchemaValidator) validateItems(data any, schema *Schema, bc *BreadCrumb, depth int, budget *schemaBudget) error {
	arr, ok := asSlice(data)
	if !ok {
		return newInvalidSchemaError("items expects array data", nil)
	}
	if !schemaHasType(schema, "array") {
		return newInvalidSchemaError("items MUST be present if the type is array", nil)
	}
	startIdx := len(schema.PrefixItems)
	for i := startIdx; i < len(arr); i++ {
		if err := v.validateAt(arr[i], schema.Items, bc.AddCrumb(i), depth+1, budget); err != nil {
			return err
		}
	}
	return nil
}

func (v *SchemaValidator) validateProperties(data any, schema *Schema, bc *BreadCrumb, depth int, budget *schemaBudget) error {
	obj, ok := asObjectMap(data)
	if !ok {
		return newInvalidSchemaError("properties expects object data", nil)
	}

	// Validate declared properties in deterministic order.
	propKeys := schema.PropertyOrder
	if len(propKeys) == 0 && len(schema.Properties) > 0 {
		propKeys = make([]string, 0, len(schema.Properties))
		for k := range schema.Properties {
			propKeys = append(propKeys, k)
		}
		sort.Strings(propKeys)
	}
	for _, propName := range propKeys {
		propSchema := schema.Properties[propName]
		val, exists := obj[propName]
		if !exists {
			continue
		}
		if err := v.validateAt(val, propSchema, bc.AddCrumb(propName), depth+1, budget); err != nil {
			return err
		}
	}

	// Validate OpenAPI 3.1 patternProperties.
	matchedByPattern := make(map[string]bool)
	if len(schema.PatternProperties) > 0 {
		pats := make([]string, 0, len(schema.PatternProperties))
		for pat := range schema.PatternProperties {
			pats = append(pats, pat)
		}
		sort.Strings(pats)
		dataKeys := sortedMapKeys(obj)
		for _, pat := range pats {
			re, err := v.compileRegex(pat)
			if err != nil {
				return err
			}
			sub := schema.PatternProperties[pat]
			for _, k := range dataKeys {
				budget.steps++
				if budget.steps > budget.maxSteps {
					return fmt.Errorf("%w: schema evaluation exceeded MaxSchemaSteps (%d)", ErrLimitExceeded, budget.maxSteps)
				}
				if re.MatchString(k) {
					matchedByPattern[k] = true
					if err := v.validateAt(obj[k], sub, bc.AddCrumb(k), depth+1, budget); err != nil {
						return err
					}
				}
			}
		}
	}

	// Validate additionalProperties.
	if schema.AdditionalPropertiesRef != nil {
		for _, k := range sortedMapKeys(obj) {
			if _, declared := schema.Properties[k]; declared || matchedByPattern[k] {
				continue
			}
			if err := v.validateAt(obj[k], schema.AdditionalPropertiesRef, bc.AddCrumb(k), depth+1, budget); err != nil {
				return err
			}
		}
		return nil
	}

	if schema.AdditionalProperties != nil && !*schema.AdditionalProperties {
		for _, k := range sortedMapKeys(obj) {
			if _, declared := schema.Properties[k]; !declared && !matchedByPattern[k] {
				return newKeywordMismatch(
					"additionalProperties",
					data,
					"Data has additional properties which are not allowed",
				)
			}
		}
	}

	return nil
}

func (v *SchemaValidator) validateOneOf(data any, subs []*Schema, bc *BreadCrumb, depth int, budget *schemaBudget) error {
	var inner []*SchemaError
	validCount := 0
	for _, sub := range subs {
		err := v.validateAt(data, sub, bc, depth+1, budget)
		if err == nil {
			validCount++
			continue
		}
		var se *SchemaError
		if errors.As(err, &se) {
			if budget.errors < budget.maxErrors {
				budget.errors++
				inner = append(inner, se)
			}
		} else {
			return err
		}
	}
	if validCount == 1 {
		return nil
	}
	if validCount == 0 {
		return newNotEnoughValidSchemas("oneOf", data, inner, "Data must match exactly one schema, but matched none")
	}
	return newTooManyValidSchemas("oneOf", data, validCount, fmt.Sprintf("Data must match exactly one schema, but matched %d", validCount))
}

func (v *SchemaValidator) validateAnyOf(data any, subs []*Schema, bc *BreadCrumb, depth int, budget *schemaBudget) error {
	var inner []*SchemaError
	for _, sub := range subs {
		err := v.validateAt(data, sub, bc, depth+1, budget)
		if err == nil {
			return nil
		}
		var se *SchemaError
		if errors.As(err, &se) {
			if budget.errors < budget.maxErrors {
				budget.errors++
				inner = append(inner, se)
			}
		} else {
			return err
		}
	}
	return newNotEnoughValidSchemas("anyOf", data, inner, "Data must match at least one schema")
}

func (v *SchemaValidator) validateNot(data any, sub *Schema, bc *BreadCrumb, depth int, budget *schemaBudget) error {
	err := v.validateAt(data, sub, bc, depth+1, budget)
	if err == nil {
		return newKeywordMismatch("not", data, "Data must not match the schema")
	}
	var se *SchemaError
	if errors.As(err, &se) {
		return nil
	}
	return err
}

func isIntegerValue(v any) bool {
	switch v.(type) {
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return true
	default:
		return false
	}
}

func asSlice(v any) ([]any, bool) {
	arr, ok := v.([]any)
	return arr, ok
}

func asObjectMap(v any) (map[string]any, bool) {
	if m, ok := v.(map[string]any); ok {
		return m, true
	}
	// Empty JSON/PHP arrays also represent empty objects when validated as objects.
	if arr, ok := v.([]any); ok && len(arr) == 0 {
		return map[string]any{}, true
	}
	return nil, false
}

func sortedMapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// valuesStrictlyEqual compares two decoded values with PHP strict equality
// semantics (int vs float vs string vs bool are distinct, maps and slices are
// compared recursively).
func valuesStrictlyEqual(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	switch av := a.(type) {
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	case string:
		bv, ok := b.(string)
		return ok && av == bv
	case int:
		return intStrictEqual(int64(av), b)
	case int64:
		return intStrictEqual(av, b)
	case float64:
		bv, ok := b.(float64)
		return ok && av == bv
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !valuesStrictlyEqual(av[i], bv[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for k, v := range av {
			bvVal, exists := bv[k]
			if !exists || !valuesStrictlyEqual(v, bvVal) {
				return false
			}
		}
		return true
	default:
		return a == b
	}
}

func intStrictEqual(a int64, b any) bool {
	switch bv := b.(type) {
	case int:
		return a == int64(bv)
	case int64:
		return a == bv
	default:
		return false
	}
}
