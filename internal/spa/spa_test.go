package spa

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

func TestHandlerCachingAndFallback(t *testing.T) {
	h := Handler(fstest.MapFS{
		"index.html":       {Data: []byte("<html>app</html>")},
		"assets/app-1a.js": {Data: []byte("js")},
		"favicon.svg":      {Data: []byte("<svg/>")},
	})
	cases := []struct {
		path, body, cache string
	}{
		{"/", "app", "no-cache"},
		{"/assets/app-1a.js", "js", "public, max-age=31536000, immutable"},
		{"/favicon.svg", "svg", "no-cache"},
		// A deep link is index.html too, and must be as uncacheable as the
		// real thing.
		{"/apps/nextcloud/settings", "app", "no-cache"},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", c.path, nil))
		if rec.Code != 200 {
			t.Errorf("%s: status %d", c.path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), c.body) {
			t.Errorf("%s: body %q, want %q", c.path, rec.Body.String(), c.body)
		}
		if got := rec.Header().Get("Cache-Control"); got != c.cache {
			t.Errorf("%s: Cache-Control %q, want %q", c.path, got, c.cache)
		}
	}
}

func TestFromDistFallsBackToThePlaceholder(t *testing.T) {
	placeholder := fstest.MapFS{"dist/index.html": {Data: []byte("no frontend built")}}
	rec := httptest.NewRecorder()
	FromDist(placeholder).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(rec.Body.String(), "no frontend built") {
		t.Errorf("placeholder not served: %q", rec.Body.String())
	}
	built := fstest.MapFS{
		"dist/index.html":     {Data: []byte("no frontend built")},
		"dist/app/index.html": {Data: []byte("the app")},
	}
	rec = httptest.NewRecorder()
	FromDist(built).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(rec.Body.String(), "the app") {
		t.Errorf("build not served: %q", rec.Body.String())
	}
}

// The CSP fog serves forbids inline script, so neither index.html may carry
// one — the theme bootstrap that used to sit inline is /theme-boot.js. Both
// the sources and, when a frontend has been built, the built pages are read:
// Vite has been known to inline a modulepreload polyfill. A built page is
// stored gzipped (frontend/scripts/precompress.mjs).
func TestIndexHTMLHasNoInlineScript(t *testing.T) {
	pages := []string{
		"../../frontend/index.html",
		"../../frontend/setup/index.html",
		"../ui/dist/index.html",
		"../ui/dist/app/index.html",
		"../setupui/dist/index.html",
		"../setupui/dist/app/index.html",
	}
	scriptTag := regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script>`)
	handler := regexp.MustCompile(`(?i)\son[a-z]+\s*=`)
	checked := 0
	for _, p := range pages {
		b, err := os.ReadFile(p)
		if err != nil {
			gz, gzErr := os.ReadFile(p + ".gz")
			if gzErr != nil {
				continue // dist/app exists only after a frontend build
			}
			if b, err = gunzip(gz); err != nil {
				t.Fatalf("%s.gz: %v", p, err)
			}
		}
		checked++
		for _, m := range scriptTag.FindAllStringSubmatch(string(b), -1) {
			if !strings.Contains(strings.ToLower(m[1]), "src=") || strings.TrimSpace(m[2]) != "" {
				t.Errorf("%s: inline script the CSP would block: %.80q", p, m[0])
			}
		}
		if handler.MatchString(string(b)) {
			t.Errorf("%s: inline event handler the CSP would block", p)
		}
		if strings.Contains(string(b), "javascript:") {
			t.Errorf("%s: javascript: URL the CSP would block", p)
		}
	}
	if checked < 2 {
		t.Fatalf("read %d index.html files; the frontend sources moved?", checked)
	}
}

func gzipped(t *testing.T, s string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
	zw.Write([]byte(s))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func gunzip(b []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(zr)
}

// A file the build stored as name.gz goes out as those bytes to a client
// that takes gzip, inflated to one that doesn't, and under its own name's
// type either way — the fallback and the cache rules as for a plain file.
func TestHandlerServesPrecompressed(t *testing.T) {
	js := strings.Repeat("console.log('fog');\n", 50)
	jsGz := gzipped(t, js)
	h := Handler(fstest.MapFS{
		"index.html.gz":        {Data: gzipped(t, "<html>app</html>")},
		"assets/app-1a.js.gz":  {Data: jsGz},
		"assets/font-1a.woff2": {Data: []byte("wOF2")},
	})
	get := func(method, p, enc string, hdr ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, p, nil)
		if enc != "" {
			req.Header.Set("Accept-Encoding", enc)
		}
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	rec := get("GET", "/assets/app-1a.js", "br, gzip, deflate")
	if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), jsGz) {
		t.Fatalf("gzip GET: status %d, %d bytes", rec.Code, rec.Body.Len())
	}
	for k, want := range map[string]string{
		"Content-Encoding": "gzip",
		"Content-Type":     "text/javascript; charset=utf-8",
		"Content-Length":   strconv.Itoa(len(jsGz)),
		"Vary":             "Accept-Encoding",
		"Cache-Control":    "public, max-age=31536000, immutable",
	} {
		if got := rec.Header().Get(k); got != want {
			t.Errorf("gzip GET: %s %q, want %q", k, got, want)
		}
	}
	if rec.Header().Get("Accept-Ranges") != "" {
		t.Errorf("gzip GET offers ranges")
	}
	gzTag := rec.Header().Get("ETag")

	// Revalidation answers 304 against the tag it handed out.
	if rec := get("GET", "/assets/app-1a.js", "gzip", "If-None-Match", gzTag); rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
		t.Errorf("If-None-Match: status %d, %d bytes", rec.Code, rec.Body.Len())
	}
	// HEAD: the headers and no body.
	if rec := get("HEAD", "/assets/app-1a.js", "gzip"); rec.Code != 200 || rec.Body.Len() != 0 || rec.Header().Get("Content-Length") != strconv.Itoa(len(jsGz)) {
		t.Errorf("gzip HEAD: status %d, %d bytes, length %q", rec.Code, rec.Body.Len(), rec.Header().Get("Content-Length"))
	}
	// A range over gzip bytes is no use; the whole file comes back.
	if rec := get("GET", "/assets/app-1a.js", "gzip", "Range", "bytes=0-9"); rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), jsGz) {
		t.Errorf("gzip Range: status %d, %d bytes", rec.Code, rec.Body.Len())
	}

	// No gzip, or gzip refused: the plain text, with ranges over it.
	for _, enc := range []string{"", "identity", "gzip;q=0, *"} {
		rec := get("GET", "/assets/app-1a.js", enc)
		if rec.Code != 200 || rec.Body.String() != js || rec.Header().Get("Content-Encoding") != "" {
			t.Errorf("%q: status %d, encoding %q, body %.20q", enc, rec.Code, rec.Header().Get("Content-Encoding"), rec.Body.String())
		}
		if rec.Header().Get("Vary") != "Accept-Encoding" || rec.Header().Get("Content-Type") != "text/javascript; charset=utf-8" {
			t.Errorf("%q: Vary %q, Content-Type %q", enc, rec.Header().Get("Vary"), rec.Header().Get("Content-Type"))
		}
		if tag := rec.Header().Get("ETag"); tag == "" || tag == gzTag {
			t.Errorf("%q: ETag %q shared with the gzip bytes", enc, tag)
		}
	}
	if rec := get("GET", "/assets/app-1a.js", "", "Range", "bytes=0-6"); rec.Code != http.StatusPartialContent || rec.Body.String() != "console" {
		t.Errorf("plain Range: status %d, body %q", rec.Code, rec.Body.String())
	}

	// The fallback and index.html are the stored page, uncacheable.
	for _, p := range []string{"/", "/index.html", "/apps/nextcloud/settings", "/assets"} {
		rec := get("GET", p, "gzip")
		body, err := gunzip(rec.Body.Bytes())
		if rec.Code != 200 || err != nil || string(body) != "<html>app</html>" {
			t.Errorf("%s: status %d, body %q (%v)", p, rec.Code, body, err)
		}
		if rec.Header().Get("Cache-Control") != "no-cache" || rec.Header().Get("Content-Type") != "text/html; charset=utf-8" {
			t.Errorf("%s: Cache-Control %q, Content-Type %q", p, rec.Header().Get("Cache-Control"), rec.Header().Get("Content-Type"))
		}
	}

	// A file stored plain is served plain, gzip or not.
	rec = get("GET", "/assets/font-1a.woff2", "gzip")
	if rec.Body.String() != "wOF2" || rec.Header().Get("Content-Encoding") != "" || rec.Header().Get("Vary") != "" || rec.Header().Get("Content-Type") != "font/woff2" {
		t.Errorf("woff2: body %q, headers %v", rec.Body.String(), rec.Header())
	}
}

func TestAcceptsGzip(t *testing.T) {
	for enc, want := range map[string]bool{
		"":                     false,
		"gzip":                 true,
		"gzip, deflate, br":    true,
		"br;q=1.0, gzip;q=0.8": true,
		"GZIP":                 true,
		"gzip;q=0":             false,
		"identity":             false,
		"*":                    true,
		"*;q=0":                false,
		"*, gzip;q=0":          false,
		"gzip;q=0.5, *;q=0":    true,
		"deflate, x-gzip":      true,
	} {
		r := httptest.NewRequest("GET", "/", nil)
		if enc != "" {
			r.Header.Set("Accept-Encoding", enc)
		}
		if got := acceptsGzip(r); got != want {
			t.Errorf("%q: %v, want %v", enc, got, want)
		}
	}
}
