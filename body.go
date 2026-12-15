package openapivalidator

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"sort"
	"strings"
)

// validateBody validates an HTTP request or response body against the matched
// operation/response content media types, restoring the body stream for
// subsequent readers.
//
// PHP equivalent: League\OpenAPIValidation\PSR7\Validators\BodyValidator\BodyValidator.
func validateBody(
	addr OperationAddress,
	addrStr string,
	mediaTypeSpecs map[string]*MediaType,
	requireContentType bool,
	bodyRequired bool,
	headers http.Header,
	body *io.ReadCloser,
	parsedForm *multipart.Form,
	sv *SchemaValidator,
	limits Limits,
) error {
	if len(mediaTypeSpecs) == 0 {
		return nil
	}

	rawBody, err := readAndRestoreBody(body, limits.MaxBodyBytes)
	if err != nil {
		return err
	}

	rawCT := headers.Get("Content-Type")
	if rawCT == "" {
		// An optional requestBody with no payload and no parsed multipart form
		// may omit Content-Type. A required body/content-type or a non-empty
		// payload without Content-Type fails closed.
		if !requireContentType && !bodyRequired && len(rawBody) == 0 && parsedForm == nil {
			return nil
		}
		return &ValidationError{
			Sentinel: ErrInvalidHeaders,
			Part:     PartHeaders,
			Address:  addr,
			Header:   "Content-Type",
			Message:  fmt.Sprintf(`Missing required header "Content-Type" for %s`, addrStr),
		}
	}

	contentType := extractBaseContentType(rawCT)
	mtSpec := matchMediaTypeSpec(mediaTypeSpecs, contentType)
	if mtSpec == nil {
		return &ValidationError{
			Sentinel: ErrInvalidHeaders,
			Part:     PartHeaders,
			Address:  addr,
			Header:   "Content-Type",
			Message:  fmt.Sprintf(`Unsupported Content-Type header for %s`, addrStr),
		}
	}

	lowerCT := strings.ToLower(contentType)
	switch {
	case strings.HasPrefix(lowerCT, "multipart/"):
		return validateMultipartBody(addr, addrStr, mtSpec, bodyRequired, contentType, rawCT, rawBody, parsedForm, sv, limits)
	case lowerCT == "application/x-www-form-urlencoded":
		return validateFormUrlencodedBody(addr, addrStr, mtSpec, bodyRequired, contentType, rawBody, sv, limits)
	default:
		return validateUnipartBody(addr, addrStr, mtSpec, bodyRequired, contentType, rawBody, sv, limits)
	}
}

func extractBaseContentType(raw string) string {
	base, _, _ := strings.Cut(raw, ";")
	return strings.TrimSpace(base)
}

// matchMediaTypeSpec matches type/subtype > type/* > */* per RFC 7231 after
// normalizing all media type keys to lowercase so a differently cased exact
// match always takes precedence over any wildcard.
func matchMediaTypeSpec(specs map[string]*MediaType, contentType string) *MediaType {
	lowerCT := strings.ToLower(strings.TrimSpace(contentType))
	typePart, _, ok := strings.Cut(lowerCT, "/")
	if !ok || typePart == "" {
		return nil
	}
	normalized := make(map[string]*MediaType, len(specs))
	keys := make([]string, 0, len(specs))
	for k := range specs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		nk := strings.ToLower(strings.TrimSpace(k))
		if _, exists := normalized[nk]; !exists {
			normalized[nk] = specs[k]
		}
	}

	candidates := []string{
		lowerCT,
		typePart + "/*",
		"*/*",
	}
	for _, cand := range candidates {
		if mt, exists := normalized[cand]; exists {
			return mt
		}
	}
	return nil
}

func readAndRestoreBody(body *io.ReadCloser, maxBytes int64) ([]byte, error) {
	if body == nil || *body == nil {
		return nil, nil
	}
	orig := *body
	data, err := io.ReadAll(io.LimitReader(orig, maxBytes+1))
	_ = orig.Close()
	if err != nil {
		return nil, fmt.Errorf("reading message body: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: message body exceeds MaxBodyBytes (%d)", ErrLimitExceeded, maxBytes)
	}
	*body = io.NopCloser(bytes.NewReader(data))
	return data, nil
}

func validateUnipartBody(
	addr OperationAddress,
	addrStr string,
	mtSpec *MediaType,
	bodyRequired bool,
	contentType string,
	rawBody []byte,
	sv *SchemaValidator,
	limits Limits,
) error {
	if bodyRequired && len(rawBody) == 0 {
		return &ValidationError{
			Sentinel:    ErrInvalidBody,
			Part:        PartBody,
			Address:     addr,
			ContentType: contentType,
			Message:     fmt.Sprintf(`Required body is empty for %s`, addrStr),
		}
	}
	if mtSpec.Schema == nil {
		return nil
	}

	var data any
	if jsonMediaTypeRe.MatchString(contentType) {
		decoded, err := decodeJSONData(rawBody, limits.MaxYAMLDepth)
		if err != nil {
			if errors.Is(err, ErrLimitExceeded) {
				return err
			}
			return &ValidationError{
				Sentinel:    ErrInvalidBody,
				Part:        PartBody,
				Address:     addr,
				ContentType: contentType,
				Message:     fmt.Sprintf(`JSON parsing failed with "%s" for %s`, err.Error(), addrStr),
				Cause:       err,
			}
		}
		data = decoded
	} else {
		data = string(rawBody)
	}

	if err := sv.Validate(data, mtSpec.Schema); err != nil {
		var se *SchemaError
		if errors.As(err, &se) {
			return &ValidationError{
				Sentinel:    ErrInvalidBody,
				Part:        PartBody,
				Address:     addr,
				ContentType: contentType,
				Message:     fmt.Sprintf(`Body does not match schema for content-type "%s" for %s`, contentType, addrStr),
				Cause:       se,
			}
		}
		return err
	}
	return nil
}

func validateFormUrlencodedBody(
	addr OperationAddress,
	addrStr string,
	mtSpec *MediaType,
	bodyRequired bool,
	contentType string,
	rawBody []byte,
	sv *SchemaValidator,
	limits Limits,
) error {
	if bodyRequired && len(rawBody) == 0 {
		return &ValidationError{
			Sentinel:    ErrInvalidBody,
			Part:        PartBody,
			Address:     addr,
			ContentType: contentType,
			Message:     fmt.Sprintf(`Required body is empty for content-type "%s" for %s`, contentType, addrStr),
		}
	}

	parsed, err := parsePHPQuery(string(rawBody), limits)
	if err != nil {
		if errors.Is(err, errMalformedPercentEncoding) {
			return &ValidationError{
				Sentinel:    ErrInvalidBody,
				Part:        PartBody,
				Address:     addr,
				ContentType: contentType,
				Message:     fmt.Sprintf(`Malformed percent-encoding in form body for %s`, addrStr),
			}
		}
		return err
	}

	schema := mtSpec.Schema
	if schema == nil {
		return nil
	}
	if !schemaAllowsObject(schema) {
		return newTypeMismatch([]string{"object"}, strings.Join(schema.Types, ","))
	}

	deserialized, err := deserializeBodyProperties(parsed, schema, limits)
	if err != nil {
		var se *SchemaError
		if errors.As(err, &se) {
			return &ValidationError{
				Sentinel:    ErrInvalidBody,
				Part:        PartBody,
				Address:     addr,
				ContentType: contentType,
				Message:     fmt.Sprintf(`Body does not match schema for content-type "%s" for %s`, contentType, addrStr),
				Cause:       se,
			}
		}
		return err
	}

	if err := sv.Validate(deserialized, schema); err != nil {
		var se *SchemaError
		if errors.As(err, &se) {
			return &ValidationError{
				Sentinel:    ErrInvalidBody,
				Part:        PartBody,
				Address:     addr,
				ContentType: contentType,
				Message:     fmt.Sprintf(`Body does not match schema for content-type "%s" for %s`, contentType, addrStr),
				Cause:       se,
			}
		}
		return err
	}
	return nil
}

type parsedMultipartPart struct {
	name    string
	headers textproto.MIMEHeader
	body    []byte
}

func validateMultipartBody(
	addr OperationAddress,
	addrStr string,
	mtSpec *MediaType,
	bodyRequired bool,
	contentType string,
	rawContentType string,
	rawBody []byte,
	parsedForm *multipart.Form,
	sv *SchemaValidator,
	limits Limits,
) error {
	schema := mtSpec.Schema
	if schema != nil && !schemaAllowsObject(schema) {
		return newTypeMismatch([]string{"object"}, strings.Join(schema.Types, ","))
	}

	// Always validate the multipart Content-Type envelope (including boundary)
	// before choosing raw vs pre-parsed validation or schema shortcuts.
	_, params, err := mime.ParseMediaType(rawContentType)
	if err != nil || params["boundary"] == "" {
		return &ValidationError{
			Sentinel:    ErrInvalidBody,
			Part:        PartBody,
			Address:     addr,
			ContentType: contentType,
			Message:     fmt.Sprintf(`Invalid multipart boundary for content-type "%s" for %s`, contentType, addrStr),
			Cause:       err,
		}
	}

	if len(rawBody) == 0 {
		if parsedForm != nil {
			return validateParsedMultipartForm(addr, addrStr, mtSpec, bodyRequired, contentType, parsedForm, schema, sv, limits)
		}
		if bodyRequired {
			return &ValidationError{
				Sentinel:    ErrInvalidBody,
				Part:        PartBody,
				Address:     addr,
				ContentType: contentType,
				Message:     fmt.Sprintf(`Required body is empty for content-type "%s" for %s`, contentType, addrStr),
			}
		}
		if schema != nil {
			if err := sv.Validate(map[string]any{}, schema); err != nil {
				var se *SchemaError
				if errors.As(err, &se) {
					return &ValidationError{
						Sentinel:    ErrInvalidBody,
						Part:        PartBody,
						Address:     addr,
						ContentType: contentType,
						Message:     fmt.Sprintf(`Body does not match schema for content-type "%s" for %s`, contentType, addrStr),
						Cause:       se,
					}
				}
				return err
			}
		}
		return nil
	}

	mr := multipart.NewReader(bytes.NewReader(rawBody), params["boundary"])
	partsByName := make(map[string][]parsedMultipartPart)
	rawPartVals := make(map[string][]any)
	var totalBytes int64

	for i := 0; ; i++ {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return &ValidationError{
				Sentinel:    ErrInvalidBody,
				Part:        PartBody,
				Address:     addr,
				ContentType: contentType,
				Message:     fmt.Sprintf(`Failed to parse multipart body for %s`, addrStr),
				Cause:       err,
			}
		}
		if i >= limits.MaxMultipartParts {
			_ = p.Close()
			return fmt.Errorf("%w: multipart body exceeded MaxMultipartParts (%d)", ErrLimitExceeded, limits.MaxMultipartParts)
		}

		remaining := limits.MaxBodyBytes - totalBytes
		partBytes, readErr := io.ReadAll(io.LimitReader(p, remaining+1))
		_ = p.Close()
		if readErr != nil {
			return &ValidationError{
				Sentinel:    ErrInvalidBody,
				Part:        PartBody,
				Address:     addr,
				ContentType: contentType,
				Message:     fmt.Sprintf(`Failed to read multipart part for %s`, addrStr),
				Cause:       readErr,
			}
		}
		totalBytes += int64(len(partBytes))
		if totalBytes > limits.MaxBodyBytes {
			return fmt.Errorf("%w: multipart body exceeded MaxBodyBytes (%d)", ErrLimitExceeded, limits.MaxBodyBytes)
		}

		name := p.FormName()
		pm := parsedMultipartPart{
			name:    name,
			headers: p.Header,
			body:    partBytes,
		}
		if name != "" {
			partsByName[name] = append(partsByName[name], pm)
		}

		partCT := p.Header.Get("Content-Type")
		var partVal any
		if partCT != "" && jsonMediaTypeRe.MatchString(extractBaseContentType(partCT)) {
			decoded, jErr := decodeJSONData(partBytes, limits.MaxYAMLDepth)
			if jErr != nil {
				if errors.Is(jErr, ErrLimitExceeded) {
					return jErr
				}
				return &ValidationError{
					Sentinel:    ErrInvalidBody,
					Part:        PartBody,
					Address:     addr,
					ContentType: contentType,
					PartName:    name,
					Message:     fmt.Sprintf(`JSON parsing failed with "%s" for %s`, jErr.Error(), addrStr),
					Cause:       jErr,
				}
			}
			partVal = decoded
		} else {
			partVal = string(partBytes)
		}

		key := name
		if key == "" {
			key = fmt.Sprintf("____%d", i)
		}
		rawPartVals[key] = append(rawPartVals[key], partVal)
	}

	if schema != nil {
		// Preserve duplicate named parts as slices rather than silently
		// overwriting earlier parts.
		multipartData := make(map[string]any, len(rawPartVals))
		for k, vals := range rawPartVals {
			if len(vals) == 1 {
				multipartData[k] = vals[0]
			} else {
				multipartData[k] = vals
			}
		}

		deserialized, err := deserializeBodyProperties(multipartData, schema, limits)
		if err != nil {
			var se *SchemaError
			if errors.As(err, &se) {
				return &ValidationError{
					Sentinel:    ErrInvalidBody,
					Part:        PartBody,
					Address:     addr,
					ContentType: contentType,
					Message:     fmt.Sprintf(`Body does not match schema for content-type "%s" for %s`, contentType, addrStr),
					Cause:       se,
				}
			}
			return err
		}

		if err := sv.Validate(deserialized, schema); err != nil {
			var se *SchemaError
			if errors.As(err, &se) {
				return &ValidationError{
					Sentinel:    ErrInvalidBody,
					Part:        PartBody,
					Address:     addr,
					ContentType: contentType,
					Message:     fmt.Sprintf(`Body does not match schema for content-type "%s" for %s`, contentType, addrStr),
					Cause:       se,
				}
			}
			return err
		}
	}

	return validateMultipartEncoding(addr, addrStr, mtSpec, schema, partsByName, sv, limits)
}

func validateMultipartEncoding(
	addr OperationAddress,
	addrStr string,
	mtSpec *MediaType,
	schema *Schema,
	partsByName map[string][]parsedMultipartPart,
	sv *SchemaValidator,
	limits Limits,
) error {
	encNames := make([]string, 0, len(mtSpec.Encoding))
	for name := range mtSpec.Encoding {
		encNames = append(encNames, name)
	}
	sort.Strings(encNames)

	for _, partName := range encNames {
		enc := mtSpec.Encoding[partName]
		matchedParts := partsByName[partName]
		var partSchema *Schema
		if schema != nil {
			partSchema = lookupObjectPropertySchema(schema, partName)
		}
		for _, part := range matchedParts {
			partCT := part.headers.Get("Content-Type")
			validCTs := detectEncodingContentTypes(enc, partSchema)
			matched := false
			for _, expectedCT := range validCTs {
				if multipartContentTypeMatches(expectedCT, partCT) {
					matched = true
					break
				}
			}
			if !matched {
				return &ValidationError{
					Sentinel: ErrInvalidBody,
					Part:     PartBody,
					Address:  addr,
					PartName: partName,
					Message:  fmt.Sprintf(`Multipart part "%s" has unsupported Content-Type for %s`, partName, addrStr),
				}
			}

			headerNames := make([]string, 0, len(enc.Headers))
			for hn := range enc.Headers {
				headerNames = append(headerNames, hn)
			}
			sort.Strings(headerNames)

			for _, headerName := range headerNames {
				headerSpec := enc.Headers[headerName]
				vals := part.headers.Values(headerName)
				if len(vals) == 0 {
					return &ValidationError{
						Sentinel: ErrInvalidHeaders,
						Part:     PartHeaders,
						Address:  addr,
						PartName: partName,
						Header:   headerName,
						Message:  fmt.Sprintf(`Missing required header "%s" for part "%s" for %s`, headerName, partName, addrStr),
					}
				}
				sp, err := serializedParameterFromHeader(headerSpec, limits)
				if err != nil {
					return err
				}
				for _, hv := range vals {
					deser, err := sp.Deserialize(hv)
					if err != nil {
						var se *SchemaError
						if errors.As(err, &se) {
							return &ValidationError{
								Sentinel: ErrInvalidHeaders,
								Part:     PartHeaders,
								Address:  addr,
								PartName: partName,
								Header:   headerName,
								Message:  fmt.Sprintf(`Invalid value for header "%s" of part "%s" for %s`, headerName, partName, addrStr),
								Cause:    se,
							}
						}
						return err
					}
					if err := sv.Validate(deser, sp.Schema()); err != nil {
						var se *SchemaError
						if errors.As(err, &se) {
							return &ValidationError{
								Sentinel: ErrInvalidHeaders,
								Part:     PartHeaders,
								Address:  addr,
								PartName: partName,
								Header:   headerName,
								Message:  fmt.Sprintf(`Invalid value for header "%s" of part "%s" for %s`, headerName, partName, addrStr),
								Cause:    se,
							}
						}
						return err
					}
				}
			}
		}
	}
	return nil
}

func validateParsedMultipartForm(
	addr OperationAddress,
	addrStr string,
	mtSpec *MediaType,
	bodyRequired bool,
	contentType string,
	form *multipart.Form,
	schema *Schema,
	sv *SchemaValidator,
	limits Limits,
) error {
	totalParts := 0
	var totalBytes int64
	chargeBytes := func(n int64) error {
		if n < 0 || n > limits.MaxBodyBytes-totalBytes {
			return fmt.Errorf("%w: multipart form exceeded MaxBodyBytes (%d)", ErrLimitExceeded, limits.MaxBodyBytes)
		}
		totalBytes += n
		return nil
	}

	for k, vals := range form.Value {
		for _, v := range vals {
			totalParts++
			if totalParts > limits.MaxMultipartParts {
				return fmt.Errorf("%w: multipart form exceeded MaxMultipartParts (%d)", ErrLimitExceeded, limits.MaxMultipartParts)
			}
			if err := chargeBytes(int64(len(k))); err != nil {
				return err
			}
			if err := chargeBytes(int64(len(v))); err != nil {
				return err
			}
		}
	}
	for k, files := range form.File {
		for _, fh := range files {
			totalParts++
			if totalParts > limits.MaxMultipartParts {
				return fmt.Errorf("%w: multipart form exceeded MaxMultipartParts (%d)", ErrLimitExceeded, limits.MaxMultipartParts)
			}
			if err := chargeBytes(int64(len(k))); err != nil {
				return err
			}
			if fh == nil {
				return &ValidationError{
					Sentinel:    ErrInvalidBody,
					Part:        PartBody,
					Address:     addr,
					ContentType: contentType,
					PartName:    k,
					Message:     fmt.Sprintf(`Uploaded file part "%s" is nil for %s`, k, addrStr),
				}
			}
			if err := chargeBytes(fh.Size); err != nil {
				return err
			}
		}
	}

	if bodyRequired && totalParts == 0 {
		return &ValidationError{
			Sentinel:    ErrInvalidBody,
			Part:        PartBody,
			Address:     addr,
			ContentType: contentType,
			Message:     fmt.Sprintf(`Required body is empty for content-type "%s" for %s`, contentType, addrStr),
		}
	}

	// Pre-parsed multipart.Form drops MIME headers for Value fields. Fail closed
	// when encoding rules require checking headers or contentType on Value parts.
	if len(mtSpec.Encoding) > 0 {
		encNames := make([]string, 0, len(mtSpec.Encoding))
		for name := range mtSpec.Encoding {
			encNames = append(encNames, name)
		}
		sort.Strings(encNames)
		for _, partName := range encNames {
			enc := mtSpec.Encoding[partName]
			if enc == nil {
				continue
			}
			if _, inVal := form.Value[partName]; inVal {
				return &ValidationError{
					Sentinel:    ErrInvalidBody,
					Part:        PartBody,
					Address:     addr,
					ContentType: contentType,
					PartName:    partName,
					Message:     fmt.Sprintf(`Pre-parsed multipart form cannot verify encoding rules for value part "%s" for %s`, partName, addrStr),
				}
			}
		}
	}

	// Combine form.Value and form.File entries without overwriting same-name
	// fields.
	combinedVals := make(map[string][]any, len(form.Value)+len(form.File))
	for k, vals := range form.Value {
		for _, v := range vals {
			combinedVals[k] = append(combinedVals[k], v)
		}
	}

	partsByName := make(map[string][]parsedMultipartPart)
	var openedFileBytes int64
	for k, files := range form.File {
		for _, fh := range files {
			f, err := fh.Open()
			if err != nil {
				return &ValidationError{
					Sentinel:    ErrInvalidBody,
					Part:        PartBody,
					Address:     addr,
					ContentType: contentType,
					PartName:    k,
					Message:     fmt.Sprintf(`Unable to inspect uploaded file part "%s" for %s`, k, addrStr),
					Cause:       err,
				}
			}
			remaining := limits.MaxBodyBytes - openedFileBytes
			if remaining < 0 {
				_ = f.Close()
				return fmt.Errorf("%w: multipart form files exceeded MaxBodyBytes (%d)", ErrLimitExceeded, limits.MaxBodyBytes)
			}
			data, readErr := io.ReadAll(io.LimitReader(f, remaining+1))
			_ = f.Close()
			if readErr != nil {
				return &ValidationError{
					Sentinel:    ErrInvalidBody,
					Part:        PartBody,
					Address:     addr,
					ContentType: contentType,
					PartName:    k,
					Message:     fmt.Sprintf(`Failed to read uploaded file part "%s" for %s`, k, addrStr),
					Cause:       readErr,
				}
			}
			openedFileBytes += int64(len(data))
			if openedFileBytes > limits.MaxBodyBytes {
				return fmt.Errorf("%w: multipart form files exceeded MaxBodyBytes (%d)", ErrLimitExceeded, limits.MaxBodyBytes)
			}
			combinedVals[k] = append(combinedVals[k], string(data))
			partsByName[k] = append(partsByName[k], parsedMultipartPart{
				name:    k,
				headers: fh.Header,
				body:    data,
			})
		}
	}

	if schema != nil {
		body := make(map[string]any, len(combinedVals))
		for k, vals := range combinedVals {
			if len(vals) == 1 {
				body[k] = vals[0]
			} else if len(vals) > 1 {
				body[k] = vals
			}
		}

		deserialized, err := deserializeBodyProperties(body, schema, limits)
		if err != nil {
			var se *SchemaError
			if errors.As(err, &se) {
				return &ValidationError{
					Sentinel:    ErrInvalidBody,
					Part:        PartBody,
					Address:     addr,
					ContentType: contentType,
					Message:     fmt.Sprintf(`Body does not match schema for content-type "%s" for %s`, contentType, addrStr),
					Cause:       se,
				}
			}
			return err
		}

		if err := sv.Validate(deserialized, schema); err != nil {
			var se *SchemaError
			if errors.As(err, &se) {
				return &ValidationError{
					Sentinel:    ErrInvalidBody,
					Part:        PartBody,
					Address:     addr,
					ContentType: contentType,
					Message:     fmt.Sprintf(`Body does not match schema for content-type "%s" for %s`, contentType, addrStr),
					Cause:       se,
				}
			}
			return err
		}
	}

	return validateMultipartEncoding(addr, addrStr, mtSpec, schema, partsByName, sv, limits)
}

func schemaAllowsObject(s *Schema) bool {
	if s == nil {
		return false
	}
	if schemaHasType(s, "object") {
		return true
	}
	if len(s.AllOf) > 0 {
		for _, sub := range s.AllOf {
			if schemaAllowsObject(sub) {
				return true
			}
		}
	}
	return false
}

func lookupObjectPropertySchema(s *Schema, propName string) *Schema {
	if s == nil {
		return nil
	}
	if p := s.Properties[propName]; p != nil {
		return p
	}
	for _, sub := range s.AllOf {
		if p := lookupObjectPropertySchema(sub, propName); p != nil {
			return p
		}
	}
	return nil
}

func collectObjectPropertySchemas(s *Schema, out map[string]*Schema) {
	if s == nil {
		return
	}
	for k, p := range s.Properties {
		if _, exists := out[k]; !exists {
			out[k] = p
		}
	}
	for _, sub := range s.AllOf {
		collectObjectPropertySchemas(sub, out)
	}
}

func deserializeBodyProperties(body map[string]any, schema *Schema, limits Limits) (map[string]any, error) {
	if schema == nil || !schemaAllowsObject(schema) {
		return body, nil
	}
	props := make(map[string]*Schema)
	collectObjectPropertySchemas(schema, props)
	out := make(map[string]any, len(body))
	for k, v := range body {
		out[k] = v
	}
	for propName, propSchema := range props {
		val, exists := out[propName]
		if !exists {
			continue
		}
		sp := NewSerializedParameter(propSchema, "", "", nil, "", limits)
		deser, err := sp.Deserialize(val)
		if err != nil {
			return nil, err
		}
		out[propName] = deser
	}
	return out, nil
}

func detectEncodingContentTypes(enc *Encoding, partSchema *Schema) []string {
	ct := ""
	if enc != nil {
		ct = enc.ContentType
	}
	if ct == "" && partSchema != nil {
		switch {
		case schemaHasType(partSchema, "string"):
			if partSchema.Format == "binary" || partSchema.Format == "base64" {
				ct = "application/octet-stream"
			} else {
				ct = "text/plain"
			}
		case schemaHasType(partSchema, "object") || schemaHasType(partSchema, "array"):
			ct = "application/json"
		}
	}
	parts := strings.Split(ct, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func multipartContentTypeMatches(expected, actual string) bool {
	if actual == "" {
		return false
	}
	expType, expParams := normalizeMediaTypeParts(expected)
	actType, actParams := normalizeMediaTypeParts(actual)
	if !strings.Contains(expType, "*") {
		if expType != actType {
			return false
		}
	} else {
		// Wildcard match (e.g. image/* or */*).
		expMain, expSub, ok1 := strings.Cut(expType, "/")
		actMain, actSub, ok2 := strings.Cut(actType, "/")
		if !ok1 || !ok2 {
			return false
		}
		if expMain != "*" && expMain != actMain {
			return false
		}
		if expSub != "*" && expSub != actSub {
			return false
		}
	}
	for k, v := range expParams {
		if actParams[k] != v {
			return false
		}
	}
	return true
}

func normalizeMediaTypeParts(ct string) (string, map[string]string) {
	parts := strings.Split(ct, ";")
	media := strings.ToLower(strings.TrimSpace(parts[0]))
	params := make(map[string]string)
	for _, p := range parts[1:] {
		k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
			v = strings.ReplaceAll(v[1:len(v)-1], `\`, "")
		}
		if k == "charset" {
			v = strings.ToLower(v)
		}
		params[k] = v
	}
	return media, params
}
