package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"p1labelstudio/internal/p1"
)

// Body size limits.
const (
	maxJobBody   = 2 << 20  // POST /jobs, PUT /templates, POST /preview (inline templates may embed an image)
	maxSmallBody = 64 << 10 // ack, settings
)

// Server is the HTTP API. Create it with New.
type Server struct {
	cfg   Config
	store *Store
	auth  *authenticator
	// Now is the clock; tests replace it.
	Now func() time.Time
	// Logf logs one line (never a token). nil = log.Printf.
	Logf func(format string, args ...any)

	submitMu sync.Mutex // counter numbers are chosen and stored together
	mux      *http.ServeMux
}

// New creates the server for a configuration and an open store, and makes sure every
// configured printer has a profile.
func New(cfg Config, st *Store) (*Server, error) {
	s := &Server{cfg: cfg, store: st, auth: newAuthenticator(cfg), Now: time.Now}
	def, err := json.Marshal(sanitizeSettings(p1.DefaultSettings()))
	if err != nil {
		return nil, err
	}
	for _, id := range cfg.PrinterIDs() {
		if err := st.EnsurePrinter(id, def, s.Now()); err != nil {
			return nil, err
		}
	}
	s.routes()
	return s, nil
}

func (s *Server) logf(format string, args ...any) {
	if s.Logf != nil {
		s.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

// Handler is the whole API, with the security headers and the access log.
func (s *Server) Handler() http.Handler { return s.logged(s.secured(s.mux)) }

func (s *Server) routes() {
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, "ok\n")
	})
	s.webRoutes(m)

	m.HandleFunc("POST /jobs", s.client(s.postJob))
	m.HandleFunc("GET /jobs", s.client(s.listJobs))
	m.HandleFunc("DELETE /jobs/{id}", s.client(s.deleteJob))
	m.HandleFunc("POST /jobs/{id}/ack", s.printerAny(s.ackJob))
	m.HandleFunc("POST /jobs/{id}/requeue", s.anyone(s.requeueJob))
	m.HandleFunc("POST /preview", s.client(s.preview))

	m.HandleFunc("GET /printers", s.client(s.listPrinters))
	m.HandleFunc("GET /printers/{id}/settings", s.client(s.getSettings))
	m.HandleFunc("PUT /printers/{id}/settings", s.client(s.putSettings))
	m.HandleFunc("GET /printers/{id}/pending", s.ownPrinter(s.pending))
	m.HandleFunc("GET /printers/{id}/next", s.ownPrinter(s.next))

	m.HandleFunc("GET /templates", s.client(s.listTemplates))
	m.HandleFunc("GET /templates/{name}/fields", s.client(s.templateFields))
	m.HandleFunc("PUT /templates/{name}", s.client(s.putTemplate))
	m.HandleFunc("DELETE /templates/{name}", s.client(s.deleteTemplate))
	s.mux = m
}

// ---- middleware ---------------------------------------------------------------

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(c int) {
	w.code = c
	w.ResponseWriter.WriteHeader(c)
}

// logged writes one line per request: method, path, status, duration. Headers are never
// logged, so a token cannot end up in the log.
func (s *Server) logged(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t0 := time.Now()
		sw := &statusWriter{ResponseWriter: w, code: 200}
		next.ServeHTTP(sw, r)
		if r.URL.Path != "/healthz" {
			s.logf("%s %s -> %d (%s)", r.Method, r.URL.Path, sw.code, time.Since(t0).Round(time.Millisecond))
		}
	})
}

const csp = "default-src 'self'; img-src 'self' blob:; script-src 'self'; style-src 'self'; connect-src 'self'; " +
	"frame-ancestors 'none'; base-uri 'none'; form-action 'self'; object-src 'none'"

// secured adds the security headers to every response.
func (s *Server) secured(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cache-Control", "no-store")
		if s.cfg.Domain != "" {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

// ---- helpers ------------------------------------------------------------------

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func (s *Server) internal(w http.ResponseWriter, err error) {
	s.logf("internal error: %v", err)
	writeErr(w, http.StatusInternalServerError, "internal error")
}

// storeErr maps a store error to a response.
func (s *Server) storeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		writeErr(w, http.StatusNotFound, "not found")
	case errors.Is(err, ErrConflict):
		writeErr(w, http.StatusConflict, "the job is not in a state that allows this")
	case errors.Is(err, ErrLimit):
		writeErr(w, http.StatusTooManyRequests, "too many jobs or templates")
	default:
		s.internal(w, err)
	}
}

// decode reads a JSON body of at most limit bytes (413 if bigger, 400 if invalid).
func decode(w http.ResponseWriter, r *http.Request, limit int64, v any, strict bool) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	if strict {
		dec.DisallowUnknownFields()
	}
	err := dec.Decode(v)
	if err == nil {
		if _, err2 := dec.Token(); err2 != io.EOF {
			err = errors.New("more than one JSON value")
		}
	}
	if err != nil {
		var mb *http.MaxBytesError
		if errors.As(err, &mb) {
			writeErr(w, http.StatusRequestEntityTooLarge, "the request body is too big (limit "+strconv.FormatInt(limit, 10)+" bytes)")
		} else {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		}
		return false
	}
	return true
}

func jobID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusNotFound, "not found")
		return 0, false
	}
	return id, true
}

// ---- authentication ------------------------------------------------------------

// authenticate identifies the caller from its bearer token (401 otherwise).
func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) (principal, bool) {
	h := r.Header.Get("Authorization")
	tok, ok := strings.CutPrefix(h, "Bearer ")
	if ok {
		if p, found := s.auth.lookup(strings.TrimSpace(tok)); found {
			return p, true
		}
	}
	w.Header().Set("WWW-Authenticate", `Bearer realm="p1server"`)
	writeErr(w, http.StatusUnauthorized, "missing or invalid token")
	return principal{}, false
}

func forbidden(w http.ResponseWriter) {
	writeErr(w, http.StatusForbidden, "this token cannot do that")
}

// client: client tokens only.
func (s *Server) client(h func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := s.authenticate(w, r)
		if !ok {
			return
		}
		if !p.client {
			forbidden(w)
			return
		}
		h(w, r)
	}
}

// ownPrinter: the printer named in the path, with its own token.
func (s *Server) ownPrinter(h func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := s.authenticate(w, r)
		if !ok {
			return
		}
		id := r.PathValue("id")
		if p.client || p.id != id {
			forbidden(w)
			return
		}
		h(w, r, id)
	}
}

// printerAny: any printer token; the handler checks the job belongs to it.
func (s *Server) printerAny(h func(http.ResponseWriter, *http.Request, principal)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := s.authenticate(w, r)
		if !ok {
			return
		}
		if p.client {
			forbidden(w)
			return
		}
		h(w, r, p)
	}
}

// anyone: a client or a printer; the handler checks ownership for printers.
func (s *Server) anyone(h func(http.ResponseWriter, *http.Request, principal)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := s.authenticate(w, r)
		if !ok {
			return
		}
		h(w, r, p)
	}
}

// ---- background work -----------------------------------------------------------

// Maintain fails the sent jobs that were never acknowledged, and deletes old finished jobs.
// Run it from RunMaintenance, or directly in tests.
func (s *Server) Maintain() {
	now := s.Now()
	if n, err := s.store.ExpireSent(now.Add(-s.cfg.AckTimeout), now); err != nil {
		s.logf("expire: %v", err)
	} else if n > 0 {
		s.logf("%d job(s) sent without an ack are now failed", n)
	}
	if _, err := s.store.Prune(now.Add(-s.cfg.Retention)); err != nil {
		s.logf("prune: %v", err)
	}
}

// RunMaintenance calls Maintain every 30 seconds until ctx ends.
func (s *Server) RunMaintenance(ctx context.Context) {
	s.Maintain()
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Maintain()
		}
	}
}
