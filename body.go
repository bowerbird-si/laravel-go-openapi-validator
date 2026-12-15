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
	headers http.Header,
	body *io.ReadCloser,
	parsedForm *multipart.Form,
	sv *SchemaValidator,
	limits Limits,
) error {
	if len(mediaTypeSpecs) == 0 {
		return nil
	}

	rawCT := headers.Get("Content-Type")
	if rawCT == "" {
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
			Sentinel:    ErrInvalidHeaders,
			Part:        PartHeaders,
			Address:     addr,
			Header:      "Content-Type",
			ContentType: contentType,
			Message:     fmt.Sprintf(`Content-Type "%s" is not expected for %s`, contentType, addrStr),
		}
	}

	if mtSpec.Schema == nil {
		return nil
	}

	rawBody, err := readAndRestoreBody(body, limits.MaxBodyBytes)
	if err != nil {
		return err
	}

	lowerCT := strings.ToLower(contentType)
	switch {
	case strings.HasPrefix(lowerCT, "multipart/"):
		return validateMultipartBody(addr, addrStr, mtSpec, contentType, rawCT, rawBody, parsedForm, sv, limits)
	case lowerCT == "application/x-www-form-urlencoded":
		return validateFormUrlencodedBody(addr, addrStr, mtSpec, contentType, rawBody, sv, limits)
	default:
		return validateUnipartBody(addr, addrStr, mtSpec, contentType, rawBody, sv, limits)
	}
}

func extractBaseContentType(raw string) string {
	base, _, _ := strings.Cut(raw, ";")
	return strings.TrimSpace(base)
}

// matchMediaTypeSpec matches type/subtype > type/* > */* per RFC 7231.
func matchMediaTypeSpec(specs map[string]*MediaType, contentType string) *MediaType {
	typePart, _, ok := strings.Cut(contentType, "/")
	if !ok {
		return nil
	}
	candidates := []string{
		contentType,
		typePart + "/*",
		"*/*",
	}
	for _, cand := range candidates {
		if mt, exists := specs[cand]; exists {
			return mt
		}
	}
	// Case-insensitive fallback per RFC 7231 section 3.1.1.1.
	for _, cand := range candidates {
		for k, mt := range specs {
			if strings.EqualFold(k, cand) {
				return mt
			}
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
	contentType string,
	rawBody []byte,
	sv *SchemaValidator,
	limits Limits,
) error {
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
	contentType string,
	rawBody []byte,
	sv *SchemaValidator,
	limits Limits,
) error {
	schema := mtSpec.Schema
	if !schemaHasType(schema, "object") {
		return newTypeMismatch([]string{"object"}, strings.Join(schema.Types, ","))
	}

	parsed, err := parsePHPQuery(string(rawBody), limits)
	if err != nil {
		return err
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
	contentType string,
	rawContentType string,
	rawBody []byte,
	parsedForm *multipart.Form,
	sv *SchemaValidator,
	limits Limits,
) error {
	schema := mtSpec.Schema
	if !schemaHasType(schema, "object") {
		return newTypeMismatch([]string{"object"}, strings.Join(schema.Types, ","))
	}

	if len(rawBody) == 0 {
		if parsedForm != nil {
			return validateParsedMultipartForm(addr, addrStr, contentType, parsedForm, schema, sv, limits)
		}
		return nil
	}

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

	mr := multipart.NewReader(bytes.NewReader(rawBody), params["boundary"])
	var parts []parsedMultipartPart
	partsByName := make(map[string][]parsedMultipartPart)
	multipartData := make(map[string]any)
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
				Message:     fmt.Sprintf(`Failed to parse multipart body for %s: %v`, addrStr, err),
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
				Message:     fmt.Sprintf(`Failed to read multipart part for %s: %v`, addrStr, readErr),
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
		parts = append(parts, pm)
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
		multipartData[key] = partVal
	}
	_ = parts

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

	// Validate encoding content types and part headers in deterministic order.
	encNames := make([]string, 0, len(mtSpec.Encoding))
	for name := range mtSpec.Encoding {
		encNames = append(encNames, name)
	}
	sort.Strings(encNames)

	for _, partName := range encNames {
		enc := mtSpec.Encoding[partName]
		matchedParts := partsByName[partName]
		partSchema := schema.Properties[partName]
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
					Sentinel:    ErrInvalidBody,
					Part:        PartBody,
					Address:     addr,
					PartName:    partName,
					ContentType: partCT,
					Message:     fmt.Sprintf(`Multipart body does not match schema for part "%s" with content-type "%s" for %s`, partName, partCT, addrStr),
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
				hv := vals[0]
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
							Message:  fmt.Sprintf(`Value "%s" for header "%s" of part "%s" is invalid for %s`, hv, headerName, partName, addrStr),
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
							Message:  fmt.Sprintf(`Value "%s" for header "%s" of part "%s" is invalid for %s`, hv, headerName, partName, addrStr),
							Cause:    se,
						}
					}
					return err
				}
			}
		}
	}

	return nil
}

func validateParsedMultipartForm(
	addr OperationAddress,
	addrStr string,
	contentType string,
	form *multipart.Form,
	schema *Schema,
	sv *SchemaValidator,
	limits Limits,
) error {
	totalParts := 0
	for _, vals := range form.Value {
		totalParts += len(vals)
	}
	for _, files := range form.File {
		totalParts += len(files)
	}
	if totalParts > limits.MaxMultipartParts {
		return fmt.Errorf("%w: multipart form exceeded MaxMultipartParts (%d)", ErrLimitExceeded, limits.MaxMultipartParts)
	}

	body := make(map[string]any, len(form.Value)+len(form.File))
	for k, vals := range form.Value {
		if len(vals) == 1 {
			body[k] = vals[0]
		} else if len(vals) > 1 {
			arr := make([]any, len(vals))
			for i, v := range vals {
				arr[i] = v
			}
			body[k] = arr
		}
	}
	for k, files := range form.File {
		if len(files) == 1 {
			body[k] = "~~~binary~~~"
		} else if len(files) > 1 {
			arr := make([]any, len(files))
			for i := range files {
				arr[i] = "~~~binary~~~"
			}
			body[k] = arr
		}
	}

	if err := sv.Validate(body, schema); err != nil {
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

func deserializeBodyProperties(body map[string]any, schema *Schema, limits Limits) (map[string]any, error) {
	if schema == nil || !schemaHasType(schema, "object") {
		return body, nil
	}
	out := make(map[string]any, len(body))
	for k, v := range body {
		out[k] = v
	}
	for propName, propSchema := range schema.Properties {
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
