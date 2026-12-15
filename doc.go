// Package openapivalidator is a Go port of league/openapi-psr7-validator: validate HTTP requests and responses against OpenAPI 3.0 and 3.1 documents.
//
// This root package is framework-free and builds on 32-bit GOARCH=386. It
// loads OpenAPI 3.0 and 3.1 specifications from YAML, JSON, files, or in-memory
// documents with bounded local $ref resolution; matches operations against
// templated paths and server base paths; validates path, query, header, and
// cookie parameters (including styles and explode), security requirements,
// request and response bodies (JSON, form-urlencoded, multipart, and raw media
// types), and response status codes; exposes a standalone OpenAPI schema
// validator with custom format support; and provides net/http validation
// middleware.
//
// For Laravel for Go v0.3.0 middleware, configuration, test helpers, and
// laravel-go-openapi-builder integration, import the sibling package
// github.com/bowerbird-si/laravel-go-openapi-validator/laravelopenapivalidator.
//
// Community package, not affiliated with Laravel.
//
// Upstream: https://github.com/thephpleague/openapi-psr7-validator
package openapivalidator
