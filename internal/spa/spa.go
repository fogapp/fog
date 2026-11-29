// Package spa serves a built single-page frontend: fogd's own UI
// (internal/ui) and the installer wizard (internal/setupui). It lives apart
// from both so neither binary carries the other's embedded frontend.
package spa

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

// FromDist serves the Vite build under dist/app when one was built in, and
// otherwise the tracked placeholder at dist/index.html, which says so
// instead of rendering blank.
func FromDist(dist fs.FS) http.Handler {
	if app, err := fs.Sub(dist, "dist/app"); err == nil {
		if _, ok := lookup(app, "index.html"); ok {
			return Handler(app)
		}
	}
	placeholder, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // embed guarantees dist exists at compile time
	}
	return Handler(placeholder)
}

// Handler serves files out of root, and index.html for any path that isn't
// one, so client-side routing survives a refresh or a pasted deep link.
//
// The build (frontend/scripts/precompress.mjs) stores every compressible
// file as name.gz alone, so the binary carries it once. A client that
// accepts gzip — every browser — gets those bytes as they are, with
// Content-Encoding: gzip; one that does not gets them inflated here. Files
// stored plain (fonts, images, the placeholder) are served as they are.
//
// Hashed assets can be cached forever; index.html must not be — including
// when it arrives as the fallback for a deep link, or a browser that cached
// it there would keep loading the previous release's asset names.
func Handler(root fs.FS) http.Handler {
	etags := &etagCache{}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" {
			p = "index.html"
		}
		f, ok := lookup(root, p)
		if !ok {
			// SPA fallback — serve index.html and let the router handle it.
			p = "index.html"
			if f, ok = lookup(root, p); !ok {
				http.NotFound(w, r)
				return
			}
		}
		if strings.HasPrefix(p, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		serveFile(w, r, root, p, f, etags)
	})
}

// stored is how one served path sits in the build: name is the file in
// root, gzipped when it is name+".gz".
type stored struct {
	name    string
	gzipped bool
}

// lookup finds p in root, plain or as p.gz. Directories are not files: a
// path naming one falls back to index.html like any other unknown path.
func lookup(root fs.FS, p string) (stored, bool) {
	if st, err := fs.Stat(root, p); err == nil && !st.IsDir() {
		return stored{name: p}, true
	}
	if st, err := fs.Stat(root, p+".gz"); err == nil && !st.IsDir() {
		return stored{name: p + ".gz", gzipped: true}, true
	}
	return stored{}, false
}

func serveFile(w http.ResponseWriter, r *http.Request, root fs.FS, p string, f stored, etags *etagCache) {
	data, err := fs.ReadFile(root, f.name)
	if err != nil {
		http.Error(w, "unreadable file", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	ctype := mime.TypeByExtension(path.Ext(p))
	if ctype == "" {
		ctype = http.DetectContentType(data)
	}
	if f.gzipped {
		h.Add("Vary", "Accept-Encoding")
	}
	etag := etags.get(f.name, data)
	if f.gzipped && acceptsGzip(r) {
		// The encoded bytes are their own representation: a tag of their
		// own, and no ranges over them (a range of gzip bytes is no use to
		// a browser, and Content-Range would describe the wrong thing).
		etag = etag[:len(etag)-1] + `-gz"`
		h.Set("ETag", etag)
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			if etagMatches(r.Header.Get("If-None-Match"), etag) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		h.Set("Content-Type", ctype)
		h.Set("Content-Encoding", "gzip")
		h.Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			w.Write(data)
		}
		return
	}
	if f.gzipped {
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err == nil {
			data, err = io.ReadAll(zr)
		}
		if err != nil {
			http.Error(w, "corrupt file", http.StatusInternalServerError)
			return
		}
	}
	// ServeContent answers If-None-Match against the tag, Range, and HEAD.
	h.Set("ETag", etag)
	h.Set("Content-Type", ctype)
	http.ServeContent(w, r, p, time.Time{}, bytes.NewReader(data))
}

// acceptsGzip reports whether the request's Accept-Encoding takes gzip:
// named with a q above zero, or else covered by * with one.
func acceptsGzip(r *http.Request) bool {
	gzipQ, starQ := -1.0, -1.0
	for _, v := range r.Header.Values("Accept-Encoding") {
		for part := range strings.SplitSeq(v, ",") {
			name, params, _ := strings.Cut(part, ";")
			q := 1.0
			for param := range strings.SplitSeq(params, ";") {
				k, val, ok := strings.Cut(strings.TrimSpace(param), "=")
				if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
					if f, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil {
						q = f
					}
				}
			}
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "gzip", "x-gzip":
				gzipQ = q
			case "*":
				starQ = q
			}
		}
	}
	if gzipQ >= 0 {
		return gzipQ > 0
	}
	return starQ > 0
}

// etagMatches is If-None-Match's weak comparison: a list of tags, or *.
func etagMatches(header, etag string) bool {
	for t := range strings.SplitSeq(header, ",") {
		t = strings.TrimPrefix(strings.TrimSpace(t), "W/")
		if t == "*" || t == etag {
			return true
		}
	}
	return false
}

// etagCache holds each stored file's tag, a hash of its stored bytes,
// computed on first request: the files never change while the binary runs.
type etagCache struct {
	tags sync.Map // stored name -> quoted tag
}

func (c *etagCache) get(name string, data []byte) string {
	if t, ok := c.tags.Load(name); ok {
		return t.(string)
	}
	sum := sha256.Sum256(data)
	t := `"` + base64.RawURLEncoding.EncodeToString(sum[:12]) + `"`
	c.tags.Store(name, t)
	return t
}
