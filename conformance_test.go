package openapivalidator_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	openapivalidator "github.com/bowerbird-si/laravel-go-openapi-validator"
)

type fixtureFile struct {
	Group string        `json:"group"`
	Cases []fixtureCase `json:"cases"`
}

type fixtureCase struct {
	ID       string          `json:"id"`
	Kind     string          `json:"kind"`
	Input    json.RawMessage `json:"input"`
	Expected fixtureExpected `json:"expected"`
}

type fixtureExpected struct {
	Valid            bool                `json:"valid"`
	MatchedOperation *fixtureOpAddr      `json:"matched_operation"`
	Result           json.RawMessage     `json:"result"`
	Error            *fixtureErrorExpect `json:"error"`
}

type fixtureOpAddr struct {
	Path   string `json:"path"`
	Method string `json:"method"`
}

type fixtureErrorExpect struct {
	Class        string              `json:"class"`
	Message      string              `json:"message"`
	Keyword      string              `json:"keyword"`
	Format       string              `json:"format"`
	Breadcrumb   []any               `json:"breadcrumb"`
	MatchedAddrs []fixtureOpAddr     `json:"matched_addrs"`
	Cause        *fixtureErrorExpect `json:"cause"`
}

func TestPHPConformanceSchemaLoadingAndPaths(t *testing.T) {
	runConformanceGroup(t, "testdata/conformance/schema-loading-and-paths.json")
}

func TestPHPConformanceParameters(t *testing.T) {
	runConformanceGroup(t, "testdata/conformance/parameters.json")
}

func TestPHPConformanceSecurity(t *testing.T) {
	runConformanceGroup(t, "testdata/conformance/security.json")
}

func TestPHPConformanceBodiesAndResponses(t *testing.T) {
	runConformanceGroup(t, "testdata/conformance/bodies-and-responses.json")
}

func TestPHPConformanceSchemaKeywords(t *testing.T) {
	runConformanceGroup(t, "testdata/conformance/schema-keywords.json")
}

func TestPHPConformanceSchemaFormats(t *testing.T) {
	runConformanceGroup(t, "testdata/conformance/schema-formats.json")
}

func runConformanceGroup(t *testing.T, fixturePath string) {
	t.Helper()
	raw, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read fixture %s: %v", fixturePath, err)
	}
	var file fixtureFile
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("unmarshal fixture %s: %v", fixturePath, err)
	}
	if len(file.Cases) == 0 {
		t.Fatalf("fixture %s has no cases", fixturePath)
	}

	for _, tc := range file.Cases {
		t.Run(tc.ID, func(t *testing.T) {
			runConformanceCase(t, tc)
		})
	}
}

func runConformanceCase(t *testing.T, tc fixtureCase) {
	t.Helper()
	switch tc.Kind {
	case "server_request":
		runServerRequestCase(t, tc)
	case "request":
		runClientRequestCase(t, tc)
	case "routed_server_request":
		runRoutedRequestCase(t, tc)
	case "response":
		runResponseCase(t, tc)
	case "callback_request":
		runCallbackRequestCase(t, tc)
	case "callback_response":
		runCallbackResponseCase(t, tc)
	case "middleware":
		runMiddlewareCase(t, tc)
	case "path_finder":
		runPathFinderCase(t, tc)
	case "parse_params":
		runParseParamsCase(t, tc)
	case "cache":
		runCacheCase(t, tc)
	case "schema":
		runSchemaCase(t, tc)
	default:
		t.Fatalf("unknown fixture kind %q", tc.Kind)
	}
}

type fixtureSpecInput struct {
	YAML   string                     `json:"yaml"`
	JSON   json.RawMessage            `json:"json"`
	Format string                     `json:"format"`
	Entry  string                     `json:"entry"`
	Files  map[string]json.RawMessage `json:"files"`
}

type fixtureRequestInput struct {
	Method        string            `json:"method"`
	URI           string            `json:"uri"`
	Headers       json.RawMessage   `json:"headers"`
	Body          string            `json:"body"`
	QueryParams   map[string]any    `json:"query_params"`
	CookieParams  map[string]string `json:"cookie_params"`
	ParsedBody    map[string]any    `json:"parsed_body"`
	UploadedFiles map[string]any    `json:"uploaded_files"`
}

type fixtureResponseInput struct {
	Status  int             `json:"status"`
	Headers json.RawMessage `json:"headers"`
	Body    string          `json:"body"`
}

func decodeHeadersMap(raw json.RawMessage) map[string]any {
	if len(raw) == 0 || string(raw) == "null" || string(raw) == "[]" {
		return nil
	}
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return m
}

func builderFromSpecInput(t *testing.T, spec fixtureSpecInput) *openapivalidator.ValidatorBuilder {
	t.Helper()
	b := openapivalidator.NewBuilder()
	if len(spec.Files) > 0 && spec.Entry != "" {
		dir := t.TempDir()
		for rel, rawContent := range spec.Files {
			full := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
				t.Fatal(err)
			}
			var contentBytes []byte
			if len(rawContent) > 0 && rawContent[0] == '"' {
				var s string
				if err := json.Unmarshal(rawContent, &s); err != nil {
					t.Fatal(err)
				}
				contentBytes = []byte(s)
			} else {
				contentBytes = rawContent
			}
			if err := os.WriteFile(full, contentBytes, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		entryPath := filepath.Join(dir, filepath.FromSlash(spec.Entry))
		b.WithAllowedRefDir(dir)
		if spec.Format == "json" {
			return b.FromJSONFile(entryPath)
		}
		return b.FromYAMLFile(entryPath)
	}
	if spec.YAML != "" {
		return b.FromYAML(spec.YAML)
	}
	if len(spec.JSON) > 0 && string(spec.JSON) != "null" {
		if spec.JSON[0] == '"' {
			var s string
			if err := json.Unmarshal(spec.JSON, &s); err == nil {
				return b.FromJSON(s)
			}
		}
		return b.FromJSONBytes(spec.JSON)
	}
	t.Fatalf("unsupported spec input: %+v", spec)
	return b
}

func buildHTTPRequest(t *testing.T, in fixtureRequestInput) *http.Request {
	t.Helper()
	rawURI := in.URI
	if rawURI == "" {
		rawURI = "/"
	}
	if len(in.QueryParams) > 0 {
		q := encodePHPQueryParams(in.QueryParams)
		if strings.Contains(rawURI, "?") {
			rawURI += "&" + q
		} else {
			rawURI += "?" + q
		}
	}
	var bodyReader io.Reader
	if in.Body != "" {
		bodyReader = strings.NewReader(in.Body)
	}
	req := httptest.NewRequest(strings.ToUpper(in.Method), rawURI, bodyReader)
	for k, v := range decodeHeadersMap(in.Headers) {
		switch hv := v.(type) {
		case string:
			req.Header.Add(k, hv)
		case []any:
			for _, elem := range hv {
				req.Header.Add(k, fmt.Sprint(elem))
			}
		}
	}
	if len(in.CookieParams) > 0 {
		var pairs []string
		keys := make([]string, 0, len(in.CookieParams))
		for k := range in.CookieParams {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			pairs = append(pairs, k+"="+in.CookieParams[k])
		}
		if existing := req.Header.Get("Cookie"); existing != "" {
			req.Header.Set("Cookie", existing+"; "+strings.Join(pairs, "; "))
		} else {
			req.Header.Set("Cookie", strings.Join(pairs, "; "))
		}
	}
	if len(in.ParsedBody) > 0 || len(in.UploadedFiles) > 0 {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for k, v := range in.ParsedBody {
			switch pv := v.(type) {
			case []any:
				for _, elem := range pv {
					if err := mw.WriteField(k, fmt.Sprint(elem)); err != nil {
						t.Fatal(err)
					}
				}
			default:
				if err := mw.WriteField(k, fmt.Sprint(pv)); err != nil {
					t.Fatal(err)
				}
			}
		}
		writeUploadedFile := func(field string, raw any) {
			filename := "synthetic.bin"
			content := "synthetic-bytes"
			if fm, ok := raw.(map[string]any); ok {
				if fn, ok := fm["filename"].(string); ok && fn != "" {
					filename = fn
				}
				if ct, ok := fm["content"].(string); ok {
					content = ct
				}
			}
			fw, err := mw.CreateFormFile(field, filename)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := fw.Write([]byte(content)); err != nil {
				t.Fatal(err)
			}
		}
		for k, v := range in.UploadedFiles {
			switch fv := v.(type) {
			case []any:
				for _, elem := range fv {
					writeUploadedFile(k, elem)
				}
			default:
				writeUploadedFile(k, fv)
			}
		}
		if err := mw.Close(); err != nil {
			t.Fatal(err)
		}
		mf, err := multipart.NewReader(bytes.NewReader(buf.Bytes()), mw.Boundary()).ReadForm(1 << 20)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = mf.RemoveAll() })
		req.MultipartForm = mf
	}
	return req
}

func encodePHPQueryParams(params map[string]any) string {
	var parts []string
	var walk func(prefix string, val any)
	walk = func(prefix string, val any) {
		switch v := val.(type) {
		case map[string]any:
			keys := make([]string, 0, len(v))
			for k := range v {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				next := k
				if prefix != "" {
					next = prefix + "[" + k + "]"
				}
				walk(next, v[k])
			}
		case []any:
			for i, elem := range v {
				next := prefix + "[" + strconv.Itoa(i) + "]"
				walk(next, elem)
			}
		default:
			parts = append(parts, url.QueryEscape(prefix)+"="+url.QueryEscape(fmt.Sprint(v)))
		}
	}
	walk("", params)
	return strings.Join(parts, "&")
}

func buildHTTPResponse(in fixtureResponseInput) *http.Response {
	hdr := make(http.Header)
	for k, v := range decodeHeadersMap(in.Headers) {
		switch hv := v.(type) {
		case string:
			hdr.Add(k, hv)
		case []any:
			for _, elem := range hv {
				hdr.Add(k, fmt.Sprint(elem))
			}
		}
	}
	return &http.Response{
		StatusCode: in.Status,
		Header:     hdr,
		Body:       io.NopCloser(strings.NewReader(in.Body)),
	}
}

func runServerRequestCase(t *testing.T, tc fixtureCase) {
	var in struct {
		Spec    fixtureSpecInput    `json:"spec"`
		Request fixtureRequestInput `json:"request"`
	}
	if err := json.Unmarshal(tc.Input, &in); err != nil {
		t.Fatal(err)
	}
	val, err := builderFromSpecInput(t, in.Spec).ServerRequestValidator()
	if err != nil {
		assertFixtureOutcome(t, tc.Expected, nil, err)
		return
	}
	matched, err := val.Validate(buildHTTPRequest(t, in.Request))
	assertFixtureOutcome(t, tc.Expected, &matched, err)
}

func runClientRequestCase(t *testing.T, tc fixtureCase) {
	var in struct {
		Spec    fixtureSpecInput    `json:"spec"`
		Request fixtureRequestInput `json:"request"`
	}
	if err := json.Unmarshal(tc.Input, &in); err != nil {
		t.Fatal(err)
	}
	val, err := builderFromSpecInput(t, in.Spec).RequestValidator()
	if err != nil {
		assertFixtureOutcome(t, tc.Expected, nil, err)
		return
	}
	matched, err := val.Validate(buildHTTPRequest(t, in.Request))
	assertFixtureOutcome(t, tc.Expected, &matched, err)
}

func runRoutedRequestCase(t *testing.T, tc fixtureCase) {
	var in struct {
		Spec    fixtureSpecInput    `json:"spec"`
		Address fixtureOpAddr       `json:"address"`
		Request fixtureRequestInput `json:"request"`
	}
	if err := json.Unmarshal(tc.Input, &in); err != nil {
		t.Fatal(err)
	}
	val, err := builderFromSpecInput(t, in.Spec).RoutedRequestValidator()
	if err != nil {
		assertFixtureOutcome(t, tc.Expected, nil, err)
		return
	}
	addr := openapivalidator.NewOperationAddress(in.Address.Path, in.Address.Method)
	err = val.Validate(addr, buildHTTPRequest(t, in.Request))
	assertFixtureOutcome(t, tc.Expected, &addr, err)
}

func runResponseCase(t *testing.T, tc fixtureCase) {
	var in struct {
		Spec     fixtureSpecInput     `json:"spec"`
		Address  fixtureOpAddr        `json:"address"`
		Response fixtureResponseInput `json:"response"`
	}
	if err := json.Unmarshal(tc.Input, &in); err != nil {
		t.Fatal(err)
	}
	val, err := builderFromSpecInput(t, in.Spec).ResponseValidator()
	if err != nil {
		assertFixtureOutcome(t, tc.Expected, nil, err)
		return
	}
	addr := openapivalidator.NewOperationAddress(in.Address.Path, in.Address.Method)
	err = val.Validate(addr, buildHTTPResponse(in.Response))
	assertFixtureOutcome(t, tc.Expected, &addr, err)
}

func runCallbackRequestCase(t *testing.T, tc fixtureCase) {
	var in struct {
		Spec    fixtureSpecInput `json:"spec"`
		Address struct {
			Path           string `json:"path"`
			Method         string `json:"method"`
			CallbackName   string `json:"callback_name"`
			CallbackMethod string `json:"callback_method"`
		} `json:"address"`
		Request fixtureRequestInput `json:"request"`
	}
	if err := json.Unmarshal(tc.Input, &in); err != nil {
		t.Fatal(err)
	}
	val, err := builderFromSpecInput(t, in.Spec).CallbackRequestValidator()
	if err != nil {
		assertFixtureOutcome(t, tc.Expected, nil, err)
		return
	}
	addr := openapivalidator.NewCallbackAddress(in.Address.Path, in.Address.Method, in.Address.CallbackName, in.Address.CallbackMethod)
	err = val.Validate(addr, buildHTTPRequest(t, in.Request))
	assertFixtureOutcome(t, tc.Expected, &addr.OperationAddress, err)
}

func runCallbackResponseCase(t *testing.T, tc fixtureCase) {
	var in struct {
		Spec    fixtureSpecInput `json:"spec"`
		Address struct {
			Path           string `json:"path"`
			Method         string `json:"method"`
			CallbackName   string `json:"callback_name"`
			CallbackMethod string `json:"callback_method"`
		} `json:"address"`
		Response fixtureResponseInput `json:"response"`
	}
	if err := json.Unmarshal(tc.Input, &in); err != nil {
		t.Fatal(err)
	}
	val, err := builderFromSpecInput(t, in.Spec).CallbackResponseValidator()
	if err != nil {
		assertFixtureOutcome(t, tc.Expected, nil, err)
		return
	}
	addr := openapivalidator.NewCallbackAddress(in.Address.Path, in.Address.Method, in.Address.CallbackName, in.Address.CallbackMethod)
	err = val.Validate(addr, buildHTTPResponse(in.Response))
	assertFixtureOutcome(t, tc.Expected, &addr.OperationAddress, err)
}

func runMiddlewareCase(t *testing.T, tc fixtureCase) {
	var in struct {
		Spec     fixtureSpecInput     `json:"spec"`
		Request  fixtureRequestInput  `json:"request"`
		Response fixtureResponseInput `json:"response"`
	}
	if err := json.Unmarshal(tc.Input, &in); err != nil {
		t.Fatal(err)
	}
	var capturedErr error
	mw, err := builderFromSpecInput(t, in.Spec).Middleware(
		openapivalidator.WithErrorHandler(func(w http.ResponseWriter, _ *http.Request, e error) {
			capturedErr = e
			w.WriteHeader(openapivalidator.HTTPStatusForError(e))
		}),
	)
	if err != nil {
		assertFixtureOutcome(t, tc.Expected, nil, err)
		return
	}
	h := mw.Handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range decodeHeadersMap(in.Response.Headers) {
			switch hv := v.(type) {
			case string:
				w.Header().Add(k, hv)
			case []any:
				for _, elem := range hv {
					w.Header().Add(k, fmt.Sprint(elem))
				}
			}
		}
		status := in.Response.Status
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(in.Response.Body))
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, buildHTTPRequest(t, in.Request))
	assertFixtureOutcome(t, tc.Expected, nil, capturedErr)
	if tc.Expected.Valid {
		wantStatus := in.Response.Status
		if wantStatus == 0 {
			wantStatus = http.StatusOK
		}
		if rec.Code != wantStatus {
			t.Fatalf("middleware valid response status = %d, want %d", rec.Code, wantStatus)
		}
		if rec.Body.String() != in.Response.Body {
			t.Fatalf("middleware valid response body = %q, want %q", rec.Body.String(), in.Response.Body)
		}
	}
}

func runPathFinderCase(t *testing.T, tc fixtureCase) {
	var in struct {
		Spec   fixtureSpecInput `json:"spec"`
		URI    string           `json:"uri"`
		Method string           `json:"method"`
	}
	if err := json.Unmarshal(tc.Input, &in); err != nil {
		t.Fatal(err)
	}
	doc, err := builderFromSpecInput(t, in.Spec).Document()
	if err != nil {
		t.Fatalf("load spec: %v", err)
	}
	matches := openapivalidator.NewPathFinder(doc, in.URI, in.Method).Search()
	var want struct {
		Matches []fixtureOpAddr `json:"matches"`
	}
	if err := json.Unmarshal(tc.Expected.Result, &want); err != nil {
		t.Fatal(err)
	}
	if len(matches) != len(want.Matches) {
		t.Fatalf("path_finder matches len=%d (%+v), want %d (%+v)", len(matches), matches, len(want.Matches), want.Matches)
	}
	for i := range matches {
		if matches[i].Path != want.Matches[i].Path || matches[i].Method != want.Matches[i].Method {
			t.Fatalf("match[%d] = %+v, want %+v", i, matches[i], want.Matches[i])
		}
	}
}

func runParseParamsCase(t *testing.T, tc fixtureCase) {
	var in struct {
		SpecPath string `json:"spec_path"`
		Method   string `json:"method"`
		URL      string `json:"url"`
	}
	if err := json.Unmarshal(tc.Input, &in); err != nil {
		t.Fatal(err)
	}
	addr := openapivalidator.NewOperationAddress(in.SpecPath, in.Method)
	params, err := addr.ParseParams(in.URL)
	if !tc.Expected.Valid {
		assertFixtureError(t, tc.Expected.Error, err)
		return
	}
	if err != nil {
		t.Fatalf("unexpected parse_params error: %v", err)
	}
	var want struct {
		Params map[string]string `json:"params"`
	}
	if err := json.Unmarshal(tc.Expected.Result, &want); err != nil {
		t.Fatal(err)
	}
	if len(params) != len(want.Params) {
		t.Fatalf("params = %v, want %v", params, want.Params)
	}
	for k, v := range want.Params {
		if params[k] != v {
			t.Fatalf("param[%q] = %q, want %q", k, params[k], v)
		}
	}
}

func runCacheCase(t *testing.T, tc fixtureCase) {
	var in struct {
		Spec     fixtureSpecInput    `json:"spec"`
		CacheKey string              `json:"cache_key"`
		TTL      int                 `json:"ttl"`
		Request  fixtureRequestInput `json:"request"`
	}
	if err := json.Unmarshal(tc.Input, &in); err != nil {
		t.Fatal(err)
	}
	cache := openapivalidator.NewMemoryCache()
	ttl := time.Duration(in.TTL) * time.Second
	v1, err := builderFromSpecInput(t, in.Spec).WithCache(cache, ttl).OverrideCacheKey(in.CacheKey).ServerRequestValidator()
	if err != nil {
		t.Fatal(err)
	}
	v2, err := builderFromSpecInput(t, in.Spec).WithCache(cache, ttl).OverrideCacheKey(in.CacheKey).ServerRequestValidator()
	if err != nil {
		t.Fatal(err)
	}
	if v1.Document() != v2.Document() {
		t.Fatal("expected second builder call to reuse cached *Document pointer")
	}
	matched, err := v2.Validate(buildHTTPRequest(t, in.Request))
	assertFixtureOutcome(t, tc.Expected, &matched, err)
}

func runSchemaCase(t *testing.T, tc fixtureCase) {
	var in struct {
		Strategy      string          `json:"strategy"`
		Schema        json.RawMessage `json:"schema"`
		Data          json.RawMessage `json:"data"`
		CustomFormats []struct {
			Type   string `json:"type"`
			Format string `json:"format"`
			Prefix string `json:"prefix"`
		} `json:"custom_formats"`
	}
	if err := json.Unmarshal(tc.Input, &in); err != nil {
		t.Fatal(err)
	}
	schemaRaw := in.Schema
	if strings.TrimSpace(string(schemaRaw)) == "[]" {
		schemaRaw = json.RawMessage("{}")
	}
	schema, err := openapivalidator.ParseSchemaFromJSON(schemaRaw)
	if err != nil {
		assertFixtureOutcome(t, tc.Expected, nil, err)
		return
	}

	mode := openapivalidator.ValidateAsResponse
	if in.Strategy == "request" {
		mode = openapivalidator.ValidateAsRequest
	}
	reg := openapivalidator.NewFormatRegistry()
	for _, cf := range in.CustomFormats {
		prefix := cf.Prefix
		reg.Register(cf.Type, cf.Format, func(v any) bool {
			s, ok := v.(string)
			return ok && strings.HasPrefix(s, prefix)
		})
	}
	sv := openapivalidator.NewSchemaValidator(mode, openapivalidator.WithFormatRegistry(reg))
	data := decodeFixtureJSONValue(t, in.Data)
	err = sv.Validate(data, schema)
	assertFixtureOutcome(t, tc.Expected, nil, err)
}

// decodeFixtureJSONValue decodes fixture JSON preserving int64 vs float64
// distinction identically to PHP json_decode.
func decodeFixtureJSONValue(t *testing.T, raw json.RawMessage) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode data %s: %v", string(raw), err)
	}
	return normalizeJSONNumbers(v)
}

func normalizeJSONNumbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		s := x.String()
		if !strings.ContainsAny(s, ".eE") {
			if i, err := strconv.ParseInt(s, 10, 64); err == nil {
				return i
			}
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f
		}
		return s
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = normalizeJSONNumbers(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = normalizeJSONNumbers(val)
		}
		return out
	default:
		return v
	}
}

func assertFixtureOutcome(t *testing.T, want fixtureExpected, matched *openapivalidator.OperationAddress, gotErr error) {
	t.Helper()
	if want.Valid {
		if gotErr != nil {
			t.Fatalf("expected valid=true, got error: %v", gotErr)
		}
		if want.MatchedOperation != nil {
			if matched == nil {
				t.Fatalf("expected matched operation %+v, got nil", *want.MatchedOperation)
			}
			if matched.Path != want.MatchedOperation.Path || matched.Method != want.MatchedOperation.Method {
				t.Fatalf("matched operation = %+v, want %+v", *matched, *want.MatchedOperation)
			}
		}
		return
	}
	if gotErr == nil {
		t.Fatalf("expected error %+v, got nil", want.Error)
	}
	assertFixtureError(t, want.Error, gotErr)
}

func assertFixtureError(t *testing.T, want *fixtureErrorExpect, gotErr error) {
	t.Helper()
	assertFixtureErrorAt(t, want, gotErr, true, nil)
}

func assertFixtureErrorAt(t *testing.T, want *fixtureErrorExpect, gotErr error, isOuter bool, parentVE *openapivalidator.ValidationError) {
	t.Helper()
	if want == nil {
		return
	}

	// Explicitly handle the two PHP intermediate parameter wrappers that Go
	// represents directly on ValidationError (Parameter/Cookie + Message + Cause).
	switch want.Class {
	case "InvalidParameter":
		if parentVE == nil || (parentVE.Parameter == "" && parentVE.Cookie == "") {
			t.Fatalf("expected outer ValidationError with Parameter/Cookie set for PHP InvalidParameter, got %+v", parentVE)
		}
		if want.Cause != nil {
			assertFixtureErrorAt(t, want.Cause, parentVE.Cause, false, parentVE)
		}
		return
	case "RequiredParameterMissing":
		if parentVE == nil || (parentVE.Parameter == "" && parentVE.Cookie == "") {
			t.Fatalf("expected outer ValidationError with Parameter/Cookie set for PHP RequiredParameterMissing, got %+v", parentVE)
		}
		if !strings.Contains(parentVE.Message, "Missing required") {
			t.Fatalf("expected missing required parameter message, got %q", parentVE.Message)
		}
		return
	}

	wantSentinel := sentinelForPHPClass(want.Class)
	if wantSentinel == nil {
		t.Fatalf("unmapped PHP error class %q (got Go error %T: %v)", want.Class, gotErr, gotErr)
	}

	// Verify exact outer classification when checking the outermost expected error.
	var ve *openapivalidator.ValidationError
	if isOuter {
		if errors.As(gotErr, &ve) {
			if ve.Sentinel != wantSentinel {
				t.Fatalf("outer ValidationError.Sentinel = %v, want %v (%s) (err=%v)", ve.Sentinel, wantSentinel, want.Class, gotErr)
			}
		} else if !errors.Is(gotErr, wantSentinel) {
			t.Fatalf("outer error %T (%v) does not match %s (%v)", gotErr, gotErr, want.Class, wantSentinel)
		}
	} else {
		if !errors.Is(gotErr, wantSentinel) {
			t.Fatalf("expected error matching %s (%v), got %T: %v", want.Class, wantSentinel, gotErr, gotErr)
		}
		errors.As(gotErr, &ve)
	}

	if want.Class == "MultipleOperationsMismatchForRequest" && len(want.MatchedAddrs) > 0 {
		if ve == nil {
			t.Fatalf("expected *ValidationError, got %T", gotErr)
		}
		if len(ve.MatchedAddresses) != len(want.MatchedAddrs) {
			t.Fatalf("matched_addrs = %+v, want %+v", ve.MatchedAddresses, want.MatchedAddrs)
		}
		for i := range want.MatchedAddrs {
			if ve.MatchedAddresses[i].Path != want.MatchedAddrs[i].Path || ve.MatchedAddresses[i].Method != want.MatchedAddrs[i].Method {
				t.Fatalf("matched_addrs[%d] = %+v, want %+v", i, ve.MatchedAddresses[i], want.MatchedAddrs[i])
			}
		}
	}

	// Check inner schema error details (keyword, format, breadcrumb); require a
	// *SchemaError whenever any schema-level expectation is declared.
	checkSchemaExpect(t, want, gotErr)
	if want.Cause != nil {
		nextErr := gotErr
		if ve != nil && ve.Cause != nil {
			nextErr = ve.Cause
		}
		assertFixtureErrorAt(t, want.Cause, nextErr, false, ve)
	}
}

func checkSchemaExpect(t *testing.T, want *fixtureErrorExpect, gotErr error) {
	t.Helper()
	expectsSchema := want.Keyword != "" || want.Format != "" || len(want.Breadcrumb) > 0
	var se *openapivalidator.SchemaError
	if !errors.As(gotErr, &se) {
		if expectsSchema {
			t.Fatalf("expected *SchemaError (keyword=%q format=%q breadcrumb=%v), got %T: %v", want.Keyword, want.Format, want.Breadcrumb, gotErr, gotErr)
		}
		return
	}
	if want.Keyword != "" && se.Keyword != want.Keyword {
		t.Fatalf("schema keyword = %q, want %q (err=%v)", se.Keyword, want.Keyword, gotErr)
	}
	if want.Format != "" && se.Format != want.Format {
		t.Fatalf("schema format = %q, want %q (err=%v)", se.Format, want.Format, gotErr)
	}
	if len(want.Breadcrumb) > 0 {
		gotChain := se.BreadCrumb.BuildChain()
		if len(gotChain) != len(want.Breadcrumb) {
			t.Fatalf("breadcrumb = %v, want %v (err=%v)", gotChain, want.Breadcrumb, gotErr)
		}
		for i := range want.Breadcrumb {
			if fmt.Sprint(gotChain[i]) != fmt.Sprint(want.Breadcrumb[i]) {
				t.Fatalf("breadcrumb[%d] = %v, want %v", i, gotChain[i], want.Breadcrumb[i])
			}
		}
	}
}

func sentinelForPHPClass(class string) error {
	switch class {
	case "NoPath":
		return openapivalidator.ErrNoPath
	case "NoOperation":
		return openapivalidator.ErrNoOperation
	case "NoResponseCode":
		return openapivalidator.ErrNoResponseCode
	case "NoCallback":
		return openapivalidator.ErrNoCallback
	case "NoContentType":
		return openapivalidator.ErrNoContentType
	case "MultipleOperationsMismatchForRequest":
		return openapivalidator.ErrMultipleOperationsMismatch
	case "InvalidPath":
		return openapivalidator.ErrInvalidPath
	case "InvalidQueryArgs":
		return openapivalidator.ErrInvalidQueryArgs
	case "InvalidHeaders":
		return openapivalidator.ErrInvalidHeaders
	case "InvalidCookies":
		return openapivalidator.ErrInvalidCookies
	case "InvalidBody":
		return openapivalidator.ErrInvalidBody
	case "InvalidSecurity":
		return openapivalidator.ErrInvalidSecurity
	case "InvalidServerRequestMessage", "InvalidRequestMessage":
		return openapivalidator.ErrInvalidRequestMessage
	case "InvalidResponseMessage":
		return openapivalidator.ErrInvalidResponseMessage
	case "SchemaMismatch":
		return openapivalidator.ErrSchemaMismatch
	case "KeywordMismatch":
		return openapivalidator.ErrKeywordMismatch
	case "TypeMismatch":
		return openapivalidator.ErrTypeMismatch
	case "FormatMismatch":
		return openapivalidator.ErrFormatMismatch
	case "ContentTypeMismatch":
		return openapivalidator.ErrContentTypeMismatch
	case "NotEnoughValidSchemas":
		return openapivalidator.ErrNotEnoughValidSchemas
	case "TooManyValidSchemas":
		return openapivalidator.ErrTooManyValidSchemas
	case "InvalidSchema":
		return openapivalidator.ErrInvalidSchema
	default:
		return nil
	}
}
