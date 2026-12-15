// Package gateway validates public image requests and private media capabilities.
package gateway

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cshum/imagor"
	"github.com/cshum/imagor/imagorpath"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// Processor is Imagor's typed request API; no internal HTTP listener is exposed.
type Processor interface {
	Do(*http.Request, imagorpath.Params) (*imagor.Blob, error)
}

// Handler holds what the image routes need.
type Handler struct {
	Processor Processor
	MediaKey  string
}

// Routes returns the gateway router: the homepage, the health endpoint and the image URL contract.
func (h Handler) Routes() http.Handler {
	r := chi.NewRouter()
	r.Use(defaultHeaders)
	r.Use(middleware.GetHead)
	r.NotFound(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "Not found", http.StatusNotFound)
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	})
	r.Get("/", home)
	r.Get("/healthz", health)
	r.Get("/{source}/*", h.image)
	return r
}

func defaultHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		next.ServeHTTP(w, r)
	})
}

func home(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, homepage)
	}
}

func health(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, "images\n")
	}
}

func (h Handler) image(w http.ResponseWriter, r *http.Request) {
	p, err := Request(r.URL, r.Header.Get("Accept"), h.MediaKey, time.Now())
	if err != nil {
		var e *requestError
		if errors.As(err, &e) {
			http.Error(w, e.message, e.status)
		} else {
			http.Error(w, "Invalid request", http.StatusBadRequest)
		}
		return
	}
	// Only the gateway calls Imagor.Do. Empty Params.Path uses Imagor's typed
	// API, so no internal URL signer or publicly reachable unsafe route is needed.
	inner := r.Clone(r.Context())
	inner.Header = make(http.Header)
	blob, err := h.Processor.Do(inner, p)
	if err != nil {
		status := imagor.WrapError(err).Code
		if status < 400 || status > 599 {
			status = 502
		}
		if status >= 500 {
			slog.Error("image processing failed", "source", strings.SplitN(p.Image, "/", 2)[0], "error", err)
		}
		http.Error(w, http.StatusText(status), status)
		return
	}
	if blob == nil {
		http.Error(w, "Image not found", http.StatusNotFound)
		return
	}
	reader, size, err := blob.NewReader()
	if err != nil {
		http.Error(w, "Image unavailable", http.StatusBadGateway)
		return
	}
	defer reader.Close()
	w.Header().Set("Content-Type", blob.ContentType())
	w.Header().Set("Vary", "Accept")
	if size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	if !strings.HasPrefix(p.Image, "etu/") {
		w.Header().Set("Cache-Control", "public, max-age=86400, stale-while-revalidate=604800")
	}
	if r.Method != http.MethodHead {
		if _, err := io.Copy(w, reader); err != nil {
			slog.Warn("image response interrupted", "error", err)
		}
	}
}

const homepage = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>images</title>
</head>
<body>
<h1>images</h1>
<p>Resizes and serves images for Nat Welch's sites. Image URLs start with <code>/photos/</code>, <code>/wallpapers/</code> or <code>/etu/</code>.</p>
<p><a href="https://github.com/icco/images">Source on GitHub</a></p>
</body>
</html>
`
