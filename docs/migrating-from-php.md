# Migrating from PHP

Map `league/openapi-psr7-validator` 0.24 builders, validators, schemas, exceptions, and PSR-15 middleware to their Go equivalents in `laravel-go-openapi-validator`.

## Before and after

### Request and response validation

PHP (`league/openapi-psr7-validator`):

```php
$builder = (new \League\OpenAPIValidation\PSR7\ValidatorBuilder())
    ->fromYamlFile('api.yaml');

$reqValidator  = $builder->getServerRequestValidator();
$respValidator = $builder->getResponseValidator();

$matched = $reqValidator->validate($serverRequest);
$respValidator->validate($matched, $response);
```

Go (`laravel-go-openapi-validator`):

```go
builder := openapivalidator.NewBuilder().
	FromYAMLFile("api.yaml")

reqValidator, err := builder.ServerRequestValidator()
if err != nil {
	return err
}
respValidator, err := builder.ResponseValidator()
if err != nil {
	return err
}

matched, err := reqValidator.Validate(req)
if err != nil {
	return err
}
if err := respValidator.Validate(matched, resp); err != nil {
	return err
}
```

### Standalone schema validation and error inspection

PHP:

```php
try {
    (new \League\OpenAPIValidation\Schema\SchemaValidator())->validate($data, $schema);
} catch (\League\OpenAPIValidation\Schema\Exception\KeywordMismatch $e) {
    $keyword = $e->keyword();
    $chain   = $e->dataBreadCrumb()->buildChain();
}
```

Go:

```go
sv := openapivalidator.NewSchemaValidator(openapivalidator.ValidateAsResponse)
if err := sv.Validate(data, schema); err != nil {
	var se *openapivalidator.SchemaError
	if errors.As(err, &se) {
		keyword := se.Keyword
		chain := se.BreadCrumb.BuildChain()
		pointer := se.Pointer()
		_, _, _ = keyword, chain, pointer
	}
}
```

## API mapping

| PHP (`League\OpenAPIValidation\...`) | Go (`openapivalidator` / `laravelopenapivalidator`) |
| --- | --- |
| `PSR7\ValidatorBuilder` | `openapivalidator.NewBuilder()` (`*ValidatorBuilder`) |
| `fromYaml` / `fromYamlFile` / `fromJson` / `fromJsonFile` / `fromSchema` | `FromYAML` / `FromYAMLFile` / `FromJSON` / `FromJSONFile` / `FromDocument` |
| `setCache($pool, $ttl)` / `overrideCacheKey($key)` | `WithCache(cache, ttl)` / `OverrideCacheKey(key)` (with `NewMemoryCache()`) |
| `getServerRequestValidator()` | `ServerRequestValidator()` |
| `getRequestValidator()` | `RequestValidator()` |
| `getRoutedRequestValidator()` | `RoutedRequestValidator()` |
| `getResponseValidator()` | `ResponseValidator()` |
| `getCallbackRequestValidator()` / `getCallbackResponseValidator()` | `CallbackRequestValidator()` / `CallbackResponseValidator()` |
| `PSR7\OperationAddress` / `ResponseAddress` / `CallbackAddress` | `OperationAddress` / `ResponseAddress` / `CallbackAddress` |
| `PSR7\PathFinder` / `SpecFinder` | `PathFinder` / `SpecFinder` |
| `Schema\SchemaValidator` | `SchemaValidator` (`ValidateAsRequest`, `ValidateAsResponse`) |
| `Schema\TypeFormats\FormatsContainer::registerFormat` | `ValidatorBuilder.WithFormat` / `FormatRegistry.Register` |
| `PSR15\ValidationMiddleware` | `openapivalidator.ValidationMiddleware` and `laravelopenapivalidator.Middleware()` |

## Exception mapping

Every PHP exception maps to an `errors.Is` sentinel plus structured fields on `*ValidationError`, `*SchemaError`, or `*InvalidSchemaError`:

| PHP exception | Go sentinel (`errors.Is`) |
| --- | --- |
| `ValidationFailed` | `ErrValidationFailed` |
| `NoPath` / `NoOperation` / `NoResponseCode` / `NoCallback` | `ErrNoPath` / `ErrNoOperation` / `ErrNoResponseCode` / `ErrNoCallback` |
| `MultipleOperationsMismatchForRequest` | `ErrMultipleOperationsMismatch` |
| `InvalidPath` / `InvalidQueryArgs` / `InvalidHeaders` / `InvalidCookies` / `InvalidBody` / `InvalidSecurity` | `ErrInvalidPath` / `ErrInvalidQueryArgs` / `ErrInvalidHeaders` / `ErrInvalidCookies` / `ErrInvalidBody` / `ErrInvalidSecurity` |
| `InvalidServerRequestMessage` / `InvalidRequestMessage` | `ErrInvalidRequestMessage` |
| `InvalidResponseMessage` | `ErrInvalidResponseMessage` |
| `SchemaMismatch` / `KeywordMismatch` / `TypeMismatch` / `FormatMismatch` / `ContentTypeMismatch` | `ErrSchemaMismatch` / `ErrKeywordMismatch` / `ErrTypeMismatch` / `ErrFormatMismatch` / `ErrContentTypeMismatch` |
| `NotEnoughValidSchemas` / `TooManyValidSchemas` | `ErrNotEnoughValidSchemas` / `ErrTooManyValidSchemas` |
| `InvalidSchema` | `ErrInvalidSchema` |

## Deliberate differences (`diverged` rows)

- **Slim 3 adapter (`middleware.slim_adapter`):** PHP's `PSR15\SlimAdapter` adapts PSR-15 middleware to Slim 3 double-pass middleware. Go applications use standard `net/http` middleware (`ValidatorBuilder.Middleware`) or Laravel for Go middleware (`laravelopenapivalidator.Middleware()`).
- **Per-validator format registries:** Instead of mutating a process-wide static registry, register custom formats on `ValidatorBuilder.WithFormat` or pass a `FormatRegistry` via `WithFormatRegistry`.
- **Resource and `$ref` safety bounds:** Remote `$ref` URLs are rejected, local file `$ref`s require `AllowedRefDir` (or a file-based root), and `Limits` bounds document size, YAML alias expansion, `$ref` hops, body bytes, and multipart part counts.
