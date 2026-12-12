package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"p1labelstudio/internal/p1"
)

// validPrinter reports whether the printer is configured on this server.
func (s *Server) validPrinter(id string) bool {
	_, ok := s.cfg.PrinterTokens[id]
	return ok
}

// renderErr answers a request that could not be rendered: 400 with the reason, except
// for storage failures.
func (s *Server) renderErr(w http.ResponseWriter, err error) {
	var pe *storeFailure
	if errors.As(err, &pe) {
		s.internal(w, err)
		return
	}
	writeErr(w, http.StatusBadRequest, err.Error())
}

type storeFailure struct{ err error }

func (e *storeFailure) Error() string { return e.err.Error() }
func (e *storeFailure) Unwrap() error { return e.err }

// POST /jobs
func (s *Server) postJob(w http.ResponseWriter, r *http.Request) {
	var req JobRequest
	if !decode(w, r, maxJobBody, &req, true) {
		return
	}
	if !s.validPrinter(req.Printer) {
		writeErr(w, http.StatusBadRequest, "unknown printer")
		return
	}
	s.submitMu.Lock()
	defer s.submitMu.Unlock()
	jobs, _, err := s.renderRequest(req)
	if err != nil {
		s.renderErr(w, err)
		return
	}
	ids, err := s.store.InsertJobs(req.Printer, jobs, s.Now(), s.cfg.MaxPendingJobs)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ids": ids})
}

// POST /preview: the PNG of the label (one pixel per dot); a counter shows the next
// number without using it.
func (s *Server) preview(w http.ResponseWriter, r *http.Request) {
	var req JobRequest
	if !decode(w, r, maxJobBody, &req, true) {
		return
	}
	if !s.validPrinter(req.Printer) {
		writeErr(w, http.StatusBadRequest, "unknown printer")
		return
	}
	req.Copies = 1
	_, bm, err := s.renderRequest(req)
	if err != nil {
		s.renderErr(w, err)
		return
	}
	b, err := encodePNG(bm)
	if err != nil {
		s.internal(w, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.Write(b)
}

// GET /jobs?printer=&status=&limit=
func (s *Server) listJobs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	printer, status := q.Get("printer"), q.Get("status")
	if printer != "" && !s.validPrinter(printer) {
		writeErr(w, http.StatusBadRequest, "unknown printer")
		return
	}
	switch status {
	case "", StatusPending, StatusSent, StatusDone, StatusFailed:
	default:
		writeErr(w, http.StatusBadRequest, "status must be pending, sent, done or failed")
		return
	}
	limit := 50
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 500 {
			writeErr(w, http.StatusBadRequest, "limit must be between 1 and 500")
			return
		}
		limit = n
	}
	jobs, err := s.store.ListJobs(printer, status, limit)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": jobs})
}

// DELETE /jobs/{id}: pending jobs only.
func (s *Server) deleteJob(w http.ResponseWriter, r *http.Request) {
	id, ok := jobID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeletePending(id); err != nil {
		s.storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// GET /printers/{id}/pending: how many jobs wait. It marks nothing as sent.
func (s *Server) pending(w http.ResponseWriter, r *http.Request, printer string) {
	n, err := s.store.PendingCount(printer)
	if err != nil {
		s.internal(w, err)
		return
	}
	if n == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"count": n})
}

// GET /printers/{id}/next: the oldest pending job as raw bytes; it becomes "sent".
func (s *Server) next(w http.ResponseWriter, r *http.Request, printer string) {
	j, b, err := s.store.ClaimNext(printer, s.Now())
	if err != nil {
		s.storeErr(w, err)
		return
	}
	if j == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("X-Job-Id", strconv.FormatInt(j.ID, 10))
	h.Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(http.StatusOK)
	w.Write(b)
}

type ackRequest struct {
	OK     bool     `json:"ok"`
	Status []string `json:"status"`
	Error  string   `json:"error"`
}

// POST /jobs/{id}/ack, by the printer that owns the job.
func (s *Server) ackJob(w http.ResponseWriter, r *http.Request, p principal) {
	id, ok := jobID(w, r)
	if !ok {
		return
	}
	var req ackRequest
	if !decode(w, r, maxSmallBody, &req, false) {
		return
	}
	if len(req.Status) > 8 {
		req.Status = req.Status[:8]
	}
	for i, v := range req.Status {
		req.Status[i] = clip(v, 64)
	}
	req.Error = clip(req.Error, 500)
	j, err := s.store.GetJob(id)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	if j.Printer != p.id {
		forbidden(w)
		return
	}
	if !req.OK && req.Error == "" {
		req.Error = "the printer reported a failure"
	}
	j, err = s.store.Ack(id, req.OK, req.Status, req.Error, s.Now())
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

// POST /jobs/{id}/requeue: a copy of a done or failed job, pending again. A client may
// requeue any job, a printer only its own.
func (s *Server) requeueJob(w http.ResponseWriter, r *http.Request, p principal) {
	id, ok := jobID(w, r)
	if !ok {
		return
	}
	if !p.client {
		j, err := s.store.GetJob(id)
		if err != nil {
			s.storeErr(w, err)
			return
		}
		if j.Printer != p.id {
			forbidden(w)
			return
		}
	}
	nj, err := s.store.Requeue(id, s.Now(), s.cfg.MaxPendingJobs)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, nj)
}

func clip(s string, n int) string {
	if len(s) > n {
		return strings.ToValidUTF8(s[:n], "")
	}
	return s
}

// GET /printers
func (s *Server) listPrinters(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"printers": s.cfg.PrinterIDs()})
}

// GET /printers/{id}/settings
func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.validPrinter(id) {
		writeErr(w, http.StatusNotFound, "unknown printer")
		return
	}
	set, err := s.printerSettings(id)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sanitizeSettings(set))
}

// PUT /printers/{id}/settings
func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.validPrinter(id) {
		writeErr(w, http.StatusNotFound, "unknown printer")
		return
	}
	set := p1.DefaultSettings()
	if !decode(w, r, maxSmallBody, &set, true) {
		return
	}
	set = sanitizeSettings(set)
	if err := validateSettings(set); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	raw, err := jsonBytes(set)
	if err != nil {
		s.internal(w, err)
		return
	}
	if err := s.store.SetPrinterSettings(id, raw, s.Now()); err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, set)
}
