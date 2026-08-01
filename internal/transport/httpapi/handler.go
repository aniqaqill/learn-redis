package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/aniqaqill/learn-redis/internal/booking"
	"github.com/aniqaqill/learn-redis/internal/observability"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type Handler struct {
	service *booking.Service
	metrics *observability.Metrics
}

func New(service *booking.Service, metrics *observability.Metrics) http.Handler {
	handler := &Handler{service: service, metrics: metrics}
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(metrics.Registry, promhttp.HandlerOpts{}))
	mux.HandleFunc("GET /healthz", handler.health)
	mux.Handle("GET /v1/events/{event_id}", handler.observe("get_event", http.HandlerFunc(handler.getEvent)))
	mux.Handle("POST /v1/bookings", handler.observe("create_booking", http.HandlerFunc(handler.createBooking)))
	mux.Handle("GET /v1/bookings/{booking_id}", handler.observe("get_booking", http.HandlerFunc(handler.getBooking)))
	return mux
}

func (h *Handler) getEvent(w http.ResponseWriter, r *http.Request) {
	bypass := strings.EqualFold(r.URL.Query().Get("source"), "postgres")
	result, err := h.service.GetEvent(r.Context(), r.PathValue("event_id"), bypass)
	if err != nil {
		h.writeError(w, err)
		return
	}
	w.Header().Set("X-Cache", strings.ToUpper(result.Cache))
	h.writeJSON(w, http.StatusOK, result)
}

func (h *Handler) createBooking(w http.ResponseWriter, r *http.Request) {
	var request booking.CreateRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		h.writeError(w, fmt.Errorf("%w: decode JSON: %v", booking.ErrInvalid, err))
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		h.writeError(w, fmt.Errorf("%w: request body must contain one JSON object", booking.ErrInvalid))
		return
	}
	request.IdempotencyKey = r.Header.Get("Idempotency-Key")
	result, err := h.service.CreateBooking(r.Context(), request, "http")
	if err != nil {
		h.writeError(w, err)
		return
	}
	status := http.StatusCreated
	if result.Replayed {
		status = http.StatusOK
	}
	h.writeJSON(w, status, result)
}

func (h *Handler) getBooking(w http.ResponseWriter, r *http.Request) {
	result, err := h.service.GetBooking(r.Context(), r.PathValue("booking_id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, result)
}

func (h *Handler) health(w http.ResponseWriter, r *http.Request) {
	if err := h.service.Health(r.Context()); err != nil {
		h.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unhealthy", "error": err.Error()})
		return
	}
	h.writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handler) observe(operation string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		wrapped := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(wrapped, r)
		h.metrics.ObserveTransport("http", operation, statusClass(wrapped.status), time.Since(started))
	})
}

func (h *Handler) writeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	code := "internal_error"
	switch {
	case errors.Is(err, booking.ErrInvalid):
		status, code = http.StatusBadRequest, "invalid_request"
	case errors.Is(err, booking.ErrNotFound):
		status, code = http.StatusNotFound, "not_found"
	case errors.Is(err, booking.ErrSoldOut):
		status, code = http.StatusConflict, "sold_out"
	case errors.Is(err, booking.ErrRequestInProgress):
		status, code = http.StatusConflict, "request_in_progress"
	case errors.Is(err, booking.ErrIdempotencyReuse):
		status, code = http.StatusConflict, "idempotency_key_reused"
	}
	h.writeJSON(w, status, map[string]string{"code": code, "error": err.Error()})
}

func (h *Handler) writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func statusClass(status int) string {
	return fmt.Sprintf("%dxx", status/100)
}
