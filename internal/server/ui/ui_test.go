package ui

import (
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

const (
	serverImport      = "github.com/telmengedar/processor/internal/server"
	workflowapiImport = "github.com/telmengedar/processor/internal/server/workflowapi"
	uiImport          = "github.com/telmengedar/processor/internal/server/ui"
)

func get(t *testing.T, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	response := httptest.NewRecorder()
	Handler().ServeHTTP(response, httptest.NewRequest(method, target, nil))
	return response
}

func embeddedFiles(t *testing.T) []string {
	t.Helper()
	var names []string
	err := fs.WalkDir(embedded, "static", func(name string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			names = append(names, strings.TrimPrefix(name, "static/"))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func TestHandlerServesTheIndexAtTheRootOfThePrefixAsHTML(t *testing.T) {
	t.Parallel()

	want, err := embedded.ReadFile("static/index.html")
	if err != nil {
		t.Fatalf("scenario broken: no embedded index.html: %v", err)
	}
	response := get(t, http.MethodGet, "/ui/")
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "text/html; charset=utf-8" || response.Body.String() != string(want) {
		t.Fatalf("/ui/ answered %d %q with %d bytes, want 200 text/html with the %d bytes of index.html", response.Code, response.Header().Get("Content-Type"), response.Body.Len(), len(want))
	}
	if response.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("the index is cached as %q, want it revalidated on every load", response.Header().Get("Cache-Control"))
	}
}

func TestHandlerServesEveryEmbeddedFileWithItsContentType(t *testing.T) {
	t.Parallel()

	names := embeddedFiles(t)
	if !slices.ContainsFunc(names, func(name string) bool { return path.Ext(name) == ".js" }) || !slices.ContainsFunc(names, func(name string) bool { return path.Ext(name) == ".css" }) {
		t.Fatalf("scenario broken: the embedded tree %v has no script or stylesheet", names)
	}
	for _, name := range names {
		want, err := embedded.ReadFile("static/" + name)
		if err != nil {
			t.Fatal(err)
		}
		response := get(t, http.MethodGet, "/ui/"+name)
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != contentTypes[path.Ext(name)] || response.Body.String() != string(want) {
			t.Errorf("/ui/%s answered %d %q with %d bytes, want 200 %q with %d bytes", name, response.Code, response.Header().Get("Content-Type"), response.Body.Len(), contentTypes[path.Ext(name)], len(want))
		}
	}
	if got := contentTypes[".js"]; !strings.HasPrefix(got, "text/javascript") {
		t.Fatalf("modules are served as %q, which the browser refuses to run as a module", got)
	}
}

func TestHandlerAnswersNotFoundForWhatItDoesNotEmbed(t *testing.T) {
	t.Parallel()

	if len(embeddedFiles(t)) == 0 {
		t.Fatal("scenario broken: nothing is embedded")
	}
	for _, target := range []string{"/ui/missing.js", "/ui/js/", "/ui/js", "/ui/../ui.go", "/ui/static/index.html", "/ui//index.html", "/index.html", "/ui", "/workflow/processes"} {
		if response := get(t, http.MethodGet, target); response.Code != http.StatusNotFound {
			t.Errorf("%s answered %d, want 404", target, response.Code)
		}
	}
}

func TestHandlerAnswersOnlyGetAndHead(t *testing.T) {
	t.Parallel()

	if response := get(t, http.MethodGet, "/ui/"); response.Code != http.StatusOK {
		t.Fatalf("scenario broken: GET /ui/ answered %d", response.Code)
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions} {
		response := get(t, method, "/ui/")
		if response.Code != http.StatusMethodNotAllowed || response.Header().Get("Allow") != "GET, HEAD" {
			t.Errorf("%s answered %d with Allow %q, want 405 with Allow GET, HEAD", method, response.Code, response.Header().Get("Allow"))
		}
	}
}

func TestHandlerAnswersHeadWithTheHeadersOfGetAndNoBody(t *testing.T) {
	t.Parallel()

	full := get(t, http.MethodGet, "/ui/")
	if full.Body.Len() == 0 {
		t.Fatal("scenario broken: the index is empty")
	}
	head := get(t, http.MethodHead, "/ui/")
	if head.Code != http.StatusOK || head.Body.Len() != 0 || head.Header().Get("Content-Length") != strconv.Itoa(full.Body.Len()) || head.Header().Get("Content-Type") != full.Header().Get("Content-Type") {
		t.Fatalf("HEAD answered %d with %d body bytes, length %q, type %q; want 200, none, %d, %q", head.Code, head.Body.Len(), head.Header().Get("Content-Length"), head.Header().Get("Content-Type"), full.Body.Len(), full.Header().Get("Content-Type"))
	}
}

func directives(policy string) map[string]string {
	parsed := map[string]string{}
	for _, part := range strings.Split(policy, ";") {
		name, value, _ := strings.Cut(strings.TrimSpace(part), " ")
		parsed[name] = value
	}
	return parsed
}

func TestEveryAnswerCarriesTheSecurityHeaders(t *testing.T) {
	t.Parallel()

	wantPolicy := map[string]string{
		"default-src":     "'none'",
		"script-src":      "'self'",
		"style-src":       "'self'",
		"img-src":         "'self'",
		"connect-src":     "'self'",
		"base-uri":        "'none'",
		"form-action":     "'none'",
		"frame-ancestors": "'none'",
	}
	statuses := map[int]bool{}
	for _, c := range []struct{ method, target string }{
		{http.MethodGet, "/ui/"}, {http.MethodHead, "/ui/"}, {http.MethodGet, "/ui/missing"}, {http.MethodPost, "/ui/"}, {http.MethodGet, "/elsewhere"},
	} {
		response := get(t, c.method, c.target)
		statuses[response.Code] = true
		header := response.Header()
		if header.Get("X-Content-Type-Options") != "nosniff" || header.Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("%s %s answered %d with nosniff %q and referrer policy %q", c.method, c.target, response.Code, header.Get("X-Content-Type-Options"), header.Get("Referrer-Policy"))
		}
		if got := directives(header.Get("Content-Security-Policy")); !samePolicy(got, wantPolicy) {
			t.Errorf("%s %s answered %d with policy %v, want %v", c.method, c.target, response.Code, got, wantPolicy)
		}
	}
	if !statuses[http.StatusOK] || !statuses[http.StatusNotFound] || !statuses[http.StatusMethodNotAllowed] {
		t.Fatalf("scenario broken: the probes answered only %v", statuses)
	}
}

func samePolicy(got, want map[string]string) bool {
	if len(got) != len(want) {
		return false
	}
	for name, value := range want {
		if got[name] != value {
			return false
		}
	}
	return true
}

var (
	absoluteURL = regexp.MustCompile(`(?i)https?://(www\.w3\.org/)?`)
	forbidden   = regexp.MustCompile(`localStorage|indexedDB|document\.cookie|[?&#]token=|innerHTML|outerHTML|insertAdjacentHTML|document\.write`)
)

func contentViolations(files fs.FS) []string {
	var found []string
	_ = fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		body, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		for _, match := range absoluteURL.FindAllStringSubmatch(string(body), -1) {
			if match[1] == "" {
				found = append(found, name+": absolute URL "+match[0])
			}
		}
		for _, match := range forbidden.FindAllString(string(body), -1) {
			found = append(found, name+": "+match)
		}
		return nil
	})
	return found
}

func TestTheEmbeddedFilesReachNoOtherOriginAndKeepTheTokenAndMarkupOutOfTheirReach(t *testing.T) {
	t.Parallel()

	files, err := fs.Sub(embedded, "static")
	if err != nil {
		t.Fatal(err)
	}
	if len(embeddedFiles(t)) == 0 {
		t.Fatal("scenario broken: nothing is embedded")
	}
	if found := contentViolations(files); len(found) != 0 {
		t.Fatalf("embedded files break the token and markup rules: %v", found)
	}
	mutants := map[string]string{
		"a CDN script":     `<script src="https://cdn.example.org/lib.js"></script>`,
		"a plain URL":      `fetch("http://example.org/x")`,
		"local storage":    `localStorage.setItem("t", token)`,
		"a cookie":         `document.cookie = "t=" + token`,
		"indexed storage":  `indexedDB.open("t")`,
		"a token in a URL": `location.hash = "#token=" + token`,
		"markup from text": `node.innerHTML = name`,
		"markup insertion": `node.insertAdjacentHTML("beforeend", name)`,
	}
	for name, source := range mutants {
		if len(contentViolations(fstest.MapFS{"mutant.js": {Data: []byte(source)}})) == 0 {
			t.Errorf("%s: not noticed", name)
		}
	}
	if found := contentViolations(fstest.MapFS{"clean.js": {Data: []byte(`const SVG = "http://www.w3.org/2000/svg"; sessionStorage.getItem("t")`)}}); len(found) != 0 {
		t.Fatalf("the SVG namespace or session storage is reported: %v", found)
	}
}

func importsOf(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var imports []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, entry.Name()), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range file.Imports {
			imported, _ := strconv.Unquote(spec.Path.Value)
			imports = append(imports, imported)
		}
	}
	return imports
}

func TestTheUIPackageImportsNeitherTheServerNorTheWorkflowAPIAndTheServerNeverImportsIt(t *testing.T) {
	t.Parallel()

	own := importsOf(t, ".")
	if !slices.Contains(own, "embed") {
		t.Fatalf("scenario broken: the package's imports %v were not read", own)
	}
	for _, banned := range []string{serverImport, workflowapiImport} {
		if slices.Contains(own, banned) {
			t.Errorf("the UI package imports %s", banned)
		}
	}
	server := importsOf(t, "..")
	if !slices.Contains(server, "net/http") {
		t.Fatalf("scenario broken: the server's imports %v were not read", server)
	}
	if slices.Contains(server, uiImport) {
		t.Errorf("the server imports %s, so it would know the UI mount", uiImport)
	}
}
