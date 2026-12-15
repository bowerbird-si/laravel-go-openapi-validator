package openapivalidator

import "fmt"

// Limits bounds resource consumption when parsing OpenAPI documents, resolving
// local $ref targets, parsing HTTP bodies, and validating schemas against
// untrusted requests and responses.
//
// Start from [DefaultLimits] and adjust individual fields.
type Limits struct {
	// MaxDocumentBytes caps the byte length of any loaded OpenAPI YAML or JSON
	// document (including referenced local files). Default: 4 MiB.
	MaxDocumentBytes int64
	// MaxYAMLNodes caps the total number of YAML nodes visited while decoding,
	// including alias expansions, defending against alias bombs. Default: 100,000.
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
	// from an untrusted request. Default: 1,000.
	MaxQueryParams int
	// MaxSchemaDepth caps recursive schema validation depth (also bounding
	// cyclic schemas). Default: 64.
	MaxSchemaDepth int
	// MaxPatternLength caps the byte length of a schema pattern regular
	// expression. Default: 4096.
	MaxPatternLength int
	// MaxRegexCacheEntries caps the number of compiled regex patterns cached on
	// a validator. Default: 1024.
	MaxRegexCacheEntries int
	// MaxUniqueItemsComparisons caps pairwise or canonical work performed by the
	// uniqueItems keyword. Default: 1,000,000.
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
		MaxPatternLength:          4096,     // bounds schema regex pattern length
		MaxRegexCacheEntries:      1024,     // bounds compiled regex cache
		MaxUniqueItemsComparisons: 1_000_000,
	}
}

// Validate checks that every limit field is strictly positive.
func (l Limits) Validate() error {
	switch {
	case l.MaxDocumentBytes <= 0:
		return fmt.Errorf("%w: MaxDocumentBytes must be positive", ErrInvalidSchema)
	case l.MaxYAMLNodes <= 0:
		return fmt.Errorf("%w: MaxYAMLNodes must be positive", ErrInvalidSchema)
	case l.MaxYAMLDepth <= 0:
		return fmt.Errorf("%w: MaxYAMLDepth must be positive", ErrInvalidSchema)
	case l.MaxRefDepth <= 0:
		return fmt.Errorf("%w: MaxRefDepth must be positive", ErrInvalidSchema)
	case l.MaxRefSteps <= 0:
		return fmt.Errorf("%w: MaxRefSteps must be positive", ErrInvalidSchema)
	case l.MaxBodyBytes <= 0:
		return fmt.Errorf("%w: MaxBodyBytes must be positive", ErrInvalidSchema)
	case l.MaxMultipartParts <= 0:
		return fmt.Errorf("%w: MaxMultipartParts must be positive", ErrInvalidSchema)
	case l.MaxQueryParams <= 0:
		return fmt.Errorf("%w: MaxQueryParams must be positive", ErrInvalidSchema)
	case l.MaxSchemaDepth <= 0:
		return fmt.Errorf("%w: MaxSchemaDepth must be positive", ErrInvalidSchema)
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
