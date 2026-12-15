package openapivalidator

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"

	uri "github.com/bowerbird-si/laravel-go-uri"
)

type matchedOperation struct {
	addr           OperationAddress
	serverBasePath string
	relativePath   string
}

// PathFinder resolves candidate OpenAPI operations matching a request URI and
// HTTP method, taking server base paths, templated paths, and static-path
// prioritization into account.
//
// PHP equivalent: League\OpenAPIValidation\PSR7\PathFinder.
type PathFinder struct {
	doc          *Document
	path         string
	method       string
	searchResult []matchedOperation
	searched     bool
}

// NewPathFinder creates a [PathFinder] for doc, rawURI, and HTTP method.
//
// PHP equivalent: new League\OpenAPIValidation\PSR7\PathFinder($spec, $uri, $method).
func NewPathFinder(doc *Document, rawURI, method string) *PathFinder {
	return &PathFinder{
		doc:    doc,
		path:   extractURIPath(rawURI),
		method: strings.ToLower(method),
	}
}

// extractURIPath extracts the path component of a URI or server URL, matching
// PHP's parse_url($uri, PHP_URL_PATH) while using laravel-go-uri when valid.
func extractURIPath(rawURI string) string {
	if rawURI == "" {
		return ""
	}
	// Strip query/fragment quickly for templated server URLs containing '{...}'
	// which are not strict RFC 3986 URIs.
	if strings.ContainsAny(rawURI, "{}") {
		s := rawURI
		if i := strings.IndexAny(s, "?#"); i >= 0 {
			s = s[:i]
		}
		if schemeEnd := strings.Index(s, "://"); schemeEnd >= 0 {
			rest := s[schemeEnd+3:]
			if slash := strings.IndexByte(rest, '/'); slash >= 0 {
				return rest[slash:]
			}
			return ""
		}
		return s
	}

	if comp, err := uri.ParseComponents(rawURI); err == nil {
		return comp.Path
	}
	if u, err := url.Parse(rawURI); err == nil {
		return u.Path
	}
	return rawURI
}

// PathMatches returns matching [*PathItem] entries for the URI.
//
// PHP equivalent: PathFinder::getPathMatches.
func (f *PathFinder) PathMatches() []*PathItem {
	if f == nil || f.doc == nil {
		return nil
	}
	if exact := f.doc.Paths[f.path]; exact != nil {
		return []*PathItem{exact}
	}
	matches := f.Search()
	out := make([]*PathItem, 0, len(matches))
	for _, addr := range matches {
		if pi := f.doc.Paths[addr.Path]; pi != nil {
			out = append(out, pi)
		}
	}
	return out
}

// Search returns matching [OperationAddress] candidates ordered from most
// specific (static paths first) to least specific.
//
// PHP equivalent: PathFinder::search.
func (f *PathFinder) Search() []OperationAddress {
	matches := f.searchDetailed()
	out := make([]OperationAddress, len(matches))
	for i, m := range matches {
		out[i] = m.addr
	}
	return out
}

func (f *PathFinder) searchDetailed() []matchedOperation {
	if f == nil || f.doc == nil {
		return nil
	}
	if !f.searched {
		f.searchResult = f.doSearch()
		f.searched = true
	}
	out := make([]matchedOperation, len(f.searchResult))
	copy(out, f.searchResult)
	return out
}

func (f *PathFinder) doSearch() []matchedOperation {
	candidates := f.searchForCandidates()
	var matched []matchedOperation
	for _, addr := range candidates {
		servers := f.findServersForOperation(addr)
		for _, srv := range servers {
			candidatePath := composeFullOperationPath(srv, addr)
			if IsPathMatchesSpec(candidatePath, f.path) {
				serverBase := strings.TrimRight(extractURIPath(srv.URL), "/")
				relPath := stripServerBasePath(f.path, serverBase)
				matched = append(matched, matchedOperation{
					addr:           addr,
					serverBasePath: serverBase,
					relativePath:   relPath,
				})
				break
			}
		}
	}
	return f.prioritizeStaticPaths(matched)
}

func stripServerBasePath(fullPath, serverBase string) string {
	base := strings.TrimRight(serverBase, "/")
	if base == "" {
		return fullPath
	}
	baseParts := strings.Split(strings.Trim(base, "/"), "/")
	fullParts := strings.Split(strings.Trim(fullPath, "/"), "/")
	if len(fullParts) <= len(baseParts) {
		return "/"
	}
	return "/" + strings.Join(fullParts[len(baseParts):], "/")
}

func (f *PathFinder) searchForCandidates() []OperationAddress {
	var matched []OperationAddress
	pathKeys := f.doc.PathOrder
	if len(pathKeys) == 0 && len(f.doc.Paths) > 0 {
		pathKeys = make([]string, 0, len(f.doc.Paths))
		for k := range f.doc.Paths {
			pathKeys = append(pathKeys, k)
		}
		sort.Strings(pathKeys)
	}
	for _, specPath := range pathKeys {
		pi := f.doc.Paths[specPath]
		if pi == nil {
			continue
		}
		pat, err := buildMatchPattern(specPath, false)
		if err != nil || !pat.MatchString(f.path) {
			continue
		}
		if _, ok := pi.Operations[f.method]; ok {
			matched = append(matched, NewOperationAddress(specPath, f.method))
		}
	}
	return matched
}

func (f *PathFinder) findServersForOperation(addr OperationAddress) []Server {
	pi := f.doc.Paths[addr.Path]
	if pi != nil {
		if op := pi.Operations[addr.Method]; op != nil && len(op.Servers) > 0 {
			return op.Servers
		}
		if len(pi.Servers) > 0 {
			return pi.Servers
		}
	}
	if len(f.doc.Servers) > 0 {
		return f.doc.Servers
	}
	return []Server{{URL: "/"}}
}

func composeFullOperationPath(server Server, addr OperationAddress) string {
	base := strings.TrimRight(extractURIPath(server.URL), "/")
	rel := strings.TrimLeft(addr.Path, "/")
	return base + "/" + rel
}

func (f *PathFinder) prioritizeStaticPaths(paths []matchedOperation) []matchedOperation {
	if len(paths) <= 1 {
		return paths
	}
	sort.SliceStable(paths, func(i, j int) bool {
		aHas := paths[i].addr.HasPlaceholders()
		bHas := paths[j].addr.HasPlaceholders()
		if !aHas && bHas {
			return true
		}
		return false
	})
	return f.attemptNarrowDown(paths)
}

func (f *PathFinder) attemptNarrowDown(paths []matchedOperation) []matchedOperation {
	if len(paths) <= 1 {
		return paths
	}
	// If any static candidate (zero placeholders) matched, drop all
	// parameterized candidates so a static route never competes with a wildcard.
	var statics []matchedOperation
	for _, p := range paths {
		if !p.addr.HasPlaceholders() {
			statics = append(statics, p)
		}
	}
	if len(statics) > 0 {
		return statics
	}

	partCounts := make(map[int]struct{}, len(paths))
	placeholderCounts := make(map[int]struct{}, len(paths))
	for _, p := range paths {
		partCounts[countPathParts(p.addr.Path)] = struct{}{}
		placeholderCounts[p.addr.CountPlaceholders()] = struct{}{}
	}

	if len(partCounts) == 1 && len(placeholderCounts) > 1 {
		return f.filterToHighestExactMatchingParts(paths)
	}
	return paths
}

func (f *PathFinder) filterToHighestExactMatchingParts(paths []matchedOperation) []matchedOperation {
	bestScore := -1
	var best []matchedOperation
	for _, cand := range paths {
		score := cand.addr.CountExactMatchParts(cand.relativePath)
		if score > bestScore {
			bestScore = score
			best = []matchedOperation{cand}
		} else if score == bestScore {
			best = append(best, cand)
		}
	}
	return best
}

func countPathParts(p string) int {
	trimmed := strings.Trim(p, "/")
	return strings.Count(trimmed, "/") + 1
}

// SpecFinder looks up path items, operations, parameters, headers, cookies,
// bodies, responses, callbacks, and security specifications from a [*Document].
//
// PHP equivalent: League\OpenAPIValidation\PSR7\SpecFinder.
type SpecFinder struct {
	doc *Document
}

// NewSpecFinder creates a [SpecFinder] backed by doc.
func NewSpecFinder(doc *Document) *SpecFinder {
	return &SpecFinder{doc: doc}
}

// FindPathSpec locates the [*PathItem] for addr.
//
// PHP equivalent: SpecFinder::findPathSpec.
func (s *SpecFinder) FindPathSpec(addr OperationAddress) (*PathItem, error) {
	finder := NewPathFinder(s.doc, addr.Path, addr.Method)
	matches := finder.PathMatches()
	if len(matches) == 0 {
		return nil, &ValidationError{
			Sentinel: ErrNoPath,
			Part:     PartRouting,
			Address:  addr,
			Message:  fmt.Sprintf("OpenAPI spec contains no such operation [%s]", addr.Path),
		}
	}
	return matches[0], nil
}

// FindOperationSpec locates the [*Operation] for addr.
//
// PHP equivalent: SpecFinder::findOperationSpec.
func (s *SpecFinder) FindOperationSpec(addr OperationAddress) (*Operation, error) {
	pi, err := s.FindPathSpec(addr)
	if err != nil {
		return nil, err
	}
	op, ok := pi.Operations[strings.ToLower(addr.Method)]
	if !ok || op == nil {
		return nil, &ValidationError{
			Sentinel: ErrNoOperation,
			Part:     PartRouting,
			Address:  addr,
			Message:  fmt.Sprintf("OpenAPI spec contains no such operation [%s,%s]", addr.Path, strings.ToLower(addr.Method)),
		}
	}
	return op, nil
}

// FindCallbackOperationSpec locates the callback [*Operation] for cbAddr.
func (s *SpecFinder) FindCallbackOperationSpec(cbAddr CallbackAddress) (*Operation, error) {
	op, err := s.FindOperationSpec(cbAddr.OperationAddress)
	if err != nil {
		return nil, err
	}
	cb, ok := op.Callbacks[cbAddr.CallbackName]
	if !ok || cb == nil {
		return nil, noCallbackError(cbAddr)
	}
	reqPath := cb.Request()
	if reqPath == nil {
		return nil, noCallbackError(cbAddr)
	}
	cbOp, ok := reqPath.Operations[strings.ToLower(cbAddr.CallbackMethod)]
	if !ok || cbOp == nil {
		return nil, noCallbackError(cbAddr)
	}
	return cbOp, nil
}

func noCallbackError(cbAddr CallbackAddress) error {
	return &ValidationError{
		Sentinel:       ErrNoCallback,
		Part:           PartRouting,
		Address:        cbAddr.OperationAddress,
		CallbackName:   cbAddr.CallbackName,
		CallbackMethod: strings.ToLower(cbAddr.CallbackMethod),
		Message: fmt.Sprintf(
			"OpenAPI spec contains no such callback [%s,%s,%s,%s]",
			cbAddr.Path, strings.ToLower(cbAddr.Method), cbAddr.CallbackName, strings.ToLower(cbAddr.CallbackMethod),
		),
	}
}

// FindResponseSpec locates the [*Response] for a response address using exact
// status code, then NXX range (for example 2XX), then "default".
//
// PHP equivalent: SpecFinder::findResponseSpec.
func (s *SpecFinder) FindResponseSpec(addr ResponseAddress) (*Response, error) {
	op, err := s.FindOperationSpec(addr.OperationAddress)
	if err != nil {
		return nil, err
	}
	return lookupResponseInOperation(op, addr.OperationAddress, addr.ResponseCode)
}

// FindCallbackResponseSpec locates the [*Response] for a callback response.
func (s *SpecFinder) FindCallbackResponseSpec(addr CallbackResponseAddress) (*Response, error) {
	op, err := s.FindCallbackOperationSpec(addr.CallbackAddress)
	if err != nil {
		return nil, err
	}
	return lookupResponseInOperation(op, addr.OperationAddress, addr.ResponseCode)
}

func lookupResponseInOperation(op *Operation, addr OperationAddress, statusCode int) (*Response, error) {
	codeStr := strconv.Itoa(statusCode)
	if resp := op.Responses[codeStr]; resp != nil {
		return resp, nil
	}
	if len(codeStr) >= 1 {
		rangeKey := codeStr[:1] + "XX"
		if resp := op.Responses[rangeKey]; resp != nil {
			return resp, nil
		}
		if resp := op.Responses[strings.ToLower(rangeKey)]; resp != nil {
			return resp, nil
		}
	}
	if resp := op.Responses["default"]; resp != nil {
		return resp, nil
	}
	return nil, &ValidationError{
		Sentinel:     ErrNoResponseCode,
		Part:         PartRouting,
		Address:      addr,
		ResponseCode: statusCode,
		Message:      fmt.Sprintf("OpenAPI spec contains no such operation [%s,%s,%d]", addr.Path, strings.ToLower(addr.Method), statusCode),
	}
}

// FindPathParams collects operation-level and path-level `in: path` parameters
// (operation overrides path).
//
// PHP equivalent: SpecFinder::findOperationAndPathLevelSpecs.
func (s *SpecFinder) FindPathParams(addr OperationAddress) (map[string]*Parameter, error) {
	return s.findParamsByIn(addr, "path")
}

// FindQuerySpecs collects operation-level and path-level `in: query` parameters.
//
// PHP equivalent: SpecFinder::findQuerySpecs.
func (s *SpecFinder) FindQuerySpecs(addr OperationAddress) (map[string]*Parameter, error) {
	return s.findParamsByIn(addr, "query")
}

// FindCookieSpecs collects operation-level and path-level `in: cookie` parameters.
//
// PHP equivalent: SpecFinder::findCookieSpecs.
func (s *SpecFinder) FindCookieSpecs(addr OperationAddress) (map[string]*Parameter, error) {
	return s.findParamsByIn(addr, "cookie")
}

// FindRequestHeaderSpecs collects operation-level and path-level `in: header`
// parameters.
//
// PHP equivalent: SpecFinder::findHeaderSpecs for request addresses.
func (s *SpecFinder) FindRequestHeaderSpecs(addr OperationAddress) (map[string]*Parameter, error) {
	return s.findParamsByIn(addr, "header")
}

// FindCallbackParams collects `in` parameters on a callback operation.
func (s *SpecFinder) FindCallbackParams(addr CallbackAddress, in string) (map[string]*Parameter, error) {
	op, err := s.FindCallbackOperationSpec(addr)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*Parameter)
	for _, p := range op.Parameters {
		if p != nil && p.In == in {
			out[p.Name] = p
		}
	}
	return out, nil
}

func (s *SpecFinder) findParamsByIn(addr OperationAddress, in string) (map[string]*Parameter, error) {
	op, err := s.FindOperationSpec(addr)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*Parameter)
	for _, p := range op.Parameters {
		if p != nil && p.In == in {
			out[p.Name] = p
		}
	}
	pi, err := s.FindPathSpec(addr)
	if err != nil {
		return nil, err
	}
	for _, p := range pi.Parameters {
		if p != nil && p.In == in {
			if _, exists := out[p.Name]; !exists {
				out[p.Name] = p
			}
		}
	}
	return out, nil
}

// FindSecuritySpecs returns the effective security requirements for addr
// (operation-level if set, including empty slice, else document-level).
//
// PHP equivalent: SpecFinder::findSecuritySpecs.
func (s *SpecFinder) FindSecuritySpecs(addr OperationAddress) ([]SecurityRequirement, error) {
	op, err := s.FindOperationSpec(addr)
	if err != nil {
		return nil, err
	}
	if op.Security != nil {
		return op.Security, nil
	}
	return s.doc.Security, nil
}

// FindSecuritySchemes returns the document's components.securitySchemes map.
//
// PHP equivalent: SpecFinder::findSecuritySchemesSpecs.
func (s *SpecFinder) FindSecuritySchemes() map[string]*SecurityScheme {
	if s == nil || s.doc == nil {
		return nil
	}
	return s.doc.Components.SecuritySchemes
}

// FindRequestBodySpec returns the [*RequestBody] specification (including
// Required and Content) for addr, or nil if the operation defines no request
// body.
//
// PHP equivalent: SpecFinder::findBodySpec for request addresses.
func (s *SpecFinder) FindRequestBodySpec(addr OperationAddress) (*RequestBody, error) {
	op, err := s.FindOperationSpec(addr)
	if err != nil {
		return nil, err
	}
	return op.RequestBody, nil
}

// FindCallbackRequestBodySpec returns the [*RequestBody] specification for cbAddr.
func (s *SpecFinder) FindCallbackRequestBodySpec(cbAddr CallbackAddress) (*RequestBody, error) {
	op, err := s.FindCallbackOperationSpec(cbAddr)
	if err != nil {
		return nil, err
	}
	return op.RequestBody, nil
}

// findMatchingServerBase locates the matching server base path (if any) for
// addr and concrete rawURI. Used by routed validation to strip configured
// server prefixes cleanly before parameter extraction.
func (s *SpecFinder) findMatchingServerBase(addr OperationAddress, rawURI string) string {
	if s == nil || s.doc == nil {
		return ""
	}
	pf := NewPathFinder(s.doc, rawURI, addr.Method)
	for _, srv := range pf.findServersForOperation(addr) {
		candidatePath := composeFullOperationPath(srv, addr)
		if IsPathMatchesSpec(candidatePath, pf.path) {
			return strings.TrimRight(extractURIPath(srv.URL), "/")
		}
	}
	return ""
}
