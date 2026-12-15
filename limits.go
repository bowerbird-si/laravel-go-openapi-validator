package openapivalidator

import (
	"fmt"
	"math"
)

// Limits bounds resource consumption when parsing OpenAPI documents, resolving
// local $ref targets, parsing HTTP bodies, and validating schemas against
// untrusted requests and responses.
//
// Start from [DefaultLimits] and adjust individual fields.
type Limits struct {
	// MaxDocumentBytes caps the cumulative byte length of loaded OpenAPI YAML
	// or JSON documents (including all referenced local files). Default: 4 MiB.
	MaxDocumentBytes int64
	// MaxYAMLNodes caps the cumulative number of YAML nodes visited while
	// decoding a document and its referenced local files, including alias
	// expansions, defending against alias bombs. Default: 100,000.
	MaxYAMLNodes int
	// MaxYAMLDepth caps the maximum nesting depth of YAML and JSON documents.
	// Default: 64.
	MaxYAMLDepth int
	// MaxRefDepth caps the maximum nesting depth of $ref chains. Default: 32.
	MaxRefDepth int
	// MaxRefSteps caps the total number of $ref resolutions performed for one
	// document load. Default: 256.
	MaxRefSteps int
	// MaxBodyBytes caps the bytes read from an HTTP request or response body
	// during validation. Default: 10 MiB.
	MaxBodyBytes int64
	// MaxMultipartParts caps the number of parts read from a multipart/* body.
	// Default: 100.
	MaxMultipartParts int
	// MaxQueryParams caps the number of query or form key-value entries parsed
	// from an untrusted request, and bounds delimited parameter array splits.
	// Default: 1,000.
	MaxQueryParams int
	// MaxSchemaDepth caps recursive schema validation depth (also bounding
	// cyclic schemas). Default: 64.
	MaxSchemaDepth int
	// MaxSchemaSteps caps total schema-node evaluations across combinators
	// (allOf, anyOf, oneOf, not) for a single validation call. Default: 100,000.
	MaxSchemaSteps int
	// MaxCombinatorErrors caps inner errors retained across anyOf/oneOf
	// branches for a single validation call. Default: 64.
	MaxCombinatorErrors int
	// MaxPatternLength caps the byte length of a schema pattern regular
	// expression. Default: 4096.
	MaxPatternLength int
	// MaxRegexCacheEntries caps the number of compiled regex patterns cached on
	// a validator. Default: 1024.
	MaxRegexCacheEntries int
	// MaxUniqueItemsComparisons caps total element canonicalization and
	// comparison work performed by the uniqueItems keyword. Default: 1,000,000.
	MaxUniqueItemsComparisons int
}

// DefaultLimits returns conservative resource limits suitable for untrusted
// HTTP requests and config-supplied OpenAPI documents.
func DefaultLimits() Limits {
	return Limits{
		MaxDocumentBytes:          4 << 20,  // 4 MiB
		MaxYAMLNodes:              100_000,  // defends against YAML alias bombs
		MaxYAMLDepth:              64,       // bounds YAML/JSON nesting
		MaxRefDepth:               32,       // bounds $ref chain depth
		MaxRefSteps:               256,      // bounds total $ref hops
		MaxBodyBytes:              10 << 20, // 10 MiB
		MaxMultipartParts:         100,      // bounds multipart part floods
		MaxQueryParams:            1_000,    // bounds query/form key floods
		MaxSchemaDepth:            64,       // bounds recursive schema evaluation
		MaxSchemaSteps:            100_000,  // bounds combinator work explosion
		MaxCombinatorErrors:       64,       // bounds inner combinator error retention
		MaxPatternLength:          4096,     // bounds schema regex pattern length
		MaxRegexCacheEntries:      1024,     // bounds compiled regex cache
		MaxUniqueItemsComparisons: 1_000_000,
	}
}

// Validate checks that every limit field is strictly positive and avoids
// overflow on internal +1 overflow probes.
func (l Limits) Validate() error {
	switch {
	case l.MaxDocumentBytes <= 0 || l.MaxDocumentBytes == math.MaxInt64:
		return fmt.Errorf("%w: MaxDocumentBytes must be between 1 and MaxInt64-1", ErrInvalidSchema)
	case l.MaxYAMLNodes <= 0:
		return fmt.Errorf("%w: MaxYAMLNodes must be positive", ErrInvalidSchema)
	case l.MaxYAMLDepth <= 0:
		return fmt.Errorf("%w: MaxYAMLDepth must be positive", ErrInvalidSchema)
	case l.MaxRefDepth <= 0:
		return fmt.Errorf("%w: MaxRefDepth must be positive", ErrInvalidSchema)
	case l.MaxRefSteps <= 0:
		return fmt.Errorf("%w: MaxRefSteps must be positive", ErrInvalidSchema)
	case l.MaxBodyBytes <= 0 || l.MaxBodyBytes == math.MaxInt64:
		return fmt.Errorf("%w: MaxBodyBytes must be between 1 and MaxInt64-1", ErrInvalidSchema)
	case l.MaxMultipartParts <= 0:
		return fmt.Errorf("%w: MaxMultipartParts must be positive", ErrInvalidSchema)
	case l.MaxQueryParams <= 0:
		return fmt.Errorf("%w: MaxQueryParams must be positive", ErrInvalidSchema)
	case l.MaxSchemaDepth <= 0:
		return fmt.Errorf("%w: MaxSchemaDepth must be positive", ErrInvalidSchema)
	case l.MaxSchemaSteps <= 0:
		return fmt.Errorf("%w: MaxSchemaSteps must be positive", ErrInvalidSchema)
	case l.MaxCombinatorErrors <= 0:
		return fmt.Errorf("%w: MaxCombinatorErrors must be positive", ErrInvalidSchema)
	case l.MaxPatternLength <= 0:
		return fmt.Errorf("%w: MaxPatternLength must be positive", ErrInvalidSchema)
	case l.MaxRegexCacheEntries <= 0:
		return fmt.Errorf("%w: MaxRegexCacheEntries must be positive", ErrInvalidSchema)
	case l.MaxUniqueItemsComparisons <= 0:
		return fmt.Errorf("%w: MaxUniqueItemsComparisons must be positive", ErrInvalidSchema)
	default:
		return nil
	}
}
