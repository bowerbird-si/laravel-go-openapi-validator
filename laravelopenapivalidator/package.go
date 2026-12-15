package laravelopenapivalidator

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	laravel "go.laravel.com"

	openapibuilder "github.com/bowerbird-si/laravel-go-openapi-builder"
	"github.com/bowerbird-si/laravel-go-openapi-builder/laravelopenapibuilder"
	openapivalidator "github.com/bowerbird-si/laravel-go-openapi-validator"
)

// ErrNilDocument reports a nil OpenAPI document passed to a helper.
var ErrNilDocument = errors.New("laravelopenapivalidator: document is nil")

// Package installs OpenAPI request/response validation into a Laravel for Go
// application. Pass it in laravel.Options.Packages.
type Package struct {
	configure []func(cfg *Config)
}

// New returns a [*Package]. Each configure callback runs after
// OPENAPI_VALIDATOR_* environment variables have been read.
func New(configure ...func(cfg *Config)) *Package {
	return &Package{configure: slices.Clone(configure)}
}

// Register validates configuration, loads the configured OpenAPI specification
// (from Document, BuilderDocument, BuilderFunc, or SpecPath), and registers
// [*Service] on app.
func (p *Package) Register(app *laravel.Registrar) error {
	if p == nil {
		return errors.New("laravelopenapivalidator: package is nil; construct it with New")
	}
	cfg := DefaultConfig()
	cfg.readFrom(app.Env())
	if err := app.Env().Err(); err != nil {
		return fmt.Errorf("laravelopenapivalidator: %w", err)
	}
	for _, fn := range p.configure {
		if fn != nil {
			fn(&cfg)
		}
	}

	svc, err := NewService(cfg)
	if err != nil {
		return fmt.Errorf("laravelopenapivalidator: %w", err)
	}
	app.Services(svc)
	return nil
}

// Service holds compiled, immutable OpenAPI validators for a Laravel for Go
// application.
type Service struct {
	config    Config
	doc       *openapivalidator.Document
	reqVal    *openapivalidator.ServerRequestValidator
	respVal   *openapivalidator.ResponseValidator
	routedVal *openapivalidator.RoutedRequestValidator
}

// NewService compiles cfg into a reusable [*Service].
func NewService(cfg Config) (*Service, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	svc := &Service{config: cfg}
	if cfg.SkipValidation && cfg.Document == nil && cfg.BuilderDocument == nil && cfg.BuilderFunc == nil && cfg.SpecPath == "" {
		return svc, nil
	}

	doc, err := loadConfiguredDocument(cfg)
	if err != nil {
		return nil, err
	}

	formats := cfg.Formats
	if formats == nil {
		formats = openapivalidator.NewFormatRegistry()
	} else {
		formats = formats.Clone()
	}

	svc.doc = doc
	svc.reqVal = openapivalidator.NewServerRequestValidator(doc, cfg.Limits, formats)
	svc.respVal = openapivalidator.NewResponseValidator(doc, cfg.Limits, formats)
	svc.routedVal = openapivalidator.NewRoutedRequestValidator(doc, cfg.Limits, formats)
	return svc, nil
}

func loadConfiguredDocument(cfg Config) (*openapivalidator.Document, error) {
	switch {
	case cfg.Document != nil:
		return cfg.Document, nil
	case cfg.BuilderDocument != nil:
		return FromBuilderDocument(cfg.BuilderDocument, WithLimits(cfg.Limits))
	case cfg.BuilderFunc != nil:
		built, err := cfg.BuilderFunc()
		if err != nil {
			return nil, fmt.Errorf("building OpenAPI document: %w", err)
		}
		return FromBuilderDocument(built, WithLimits(cfg.Limits))
	default:
		b := openapivalidator.NewBuilder().WithLimits(cfg.Limits)
		if cfg.AllowedRefDir != "" {
			b.WithAllowedRefDir(cfg.AllowedRefDir)
		}
		if strings.EqualFold(filepath.Ext(cfg.SpecPath), ".json") {
			b.FromJSONFile(cfg.SpecPath)
		} else {
			b.FromYAMLFile(cfg.SpecPath)
		}
		return b.Document()
	}
}

// From returns the application's registered [*Service]. Panics if [Package] was
// not registered on the application carrying ctx.
func From(ctx context.Context) *Service {
	return laravel.ServicesOf[*Service](ctx)
}

// ConfigFrom returns a copy of the application's validated [Config].
func ConfigFrom(ctx context.Context) Config {
	return From(ctx).Config()
}

// Config returns a copy of s's validated [Config].
func (s *Service) Config() Config {
	return s.config
}

// Document returns the compiled [*openapivalidator.Document].
func (s *Service) Document() *openapivalidator.Document {
	return s.doc
}

// ServerRequestValidator returns the compiled server request validator.
func (s *Service) ServerRequestValidator() *openapivalidator.ServerRequestValidator {
	return s.reqVal
}

// ResponseValidator returns the compiled response validator.
func (s *Service) ResponseValidator() *openapivalidator.ResponseValidator {
	return s.respVal
}

// RoutedRequestValidator returns the compiled routed request validator.
func (s *Service) RoutedRequestValidator() *openapivalidator.RoutedRequestValidator {
	return s.routedVal
}

// BuilderOption configures [FromBuilderDocument] and [FromAppRoutes].
type BuilderOption func(*builderOptions)

type builderOptions struct {
	limits openapivalidator.Limits
}

// WithLimits sets custom [openapivalidator.Limits] when compiling an
// [*openapibuilder.Document].
func WithLimits(limits openapivalidator.Limits) BuilderOption {
	return func(o *builderOptions) {
		o.limits = limits
	}
}

// FromBuilderDocument converts a [*openapibuilder.Document] produced by
// github.com/bowerbird-si/laravel-go-openapi-builder into a compiled
// [*openapivalidator.Document] ready for request and response validation.
func FromBuilderDocument(doc *openapibuilder.Document, opts ...BuilderOption) (*openapivalidator.Document, error) {
	if doc == nil {
		return nil, ErrNilDocument
	}
	o := builderOptions{limits: openapivalidator.DefaultLimits()}
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	rawJSON, err := doc.ToJSON()
	if err != nil {
		return nil, fmt.Errorf("serializing openapibuilder document: %w", err)
	}
	return openapivalidator.NewBuilder().
		WithLimits(o.limits).
		FromJSON(rawJSON).
		Document()
}

// FromAppRoutes introspects routes from source (such as *laravel.App or
// *routing.Router) using laravel-go-openapi-builder and compiles the resulting
// OpenAPI 3.1 specification into a [*openapivalidator.Document].
func FromAppRoutes(
	title, version string,
	source laravelopenapibuilder.RouteSource,
	importOpts laravelopenapibuilder.RouteImportOptions,
	opts ...BuilderOption,
) (*openapivalidator.Document, error) {
	doc := openapibuilder.NewDocument(title, version)
	if _, err := laravelopenapibuilder.ImportRoutes(doc, source, importOpts); err != nil {
		return nil, err
	}
	return FromBuilderDocument(doc, opts...)
}
