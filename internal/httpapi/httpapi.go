package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/pickIQ/oredis/internal/response"
	"github.com/pickIQ/oredis/internal/store"
)

type valueResponse struct {
	Value string `json:"value"`
}

type setRequest struct {
	Value      string `json:"value"`
	TTLSeconds int    `json:"ttl_seconds"`
}

type Handler struct {
	store store.Store
}

func NewHandler(s store.Store) *Handler {
	return &Handler{
		store: s,
	}
}

func healthzHandler(w http.ResponseWriter, r *http.Request) {
	response.JSON(w, http.StatusOK, map[string]string{"status": "alive"})
}

func versionHandler(w http.ResponseWriter, r *http.Request) {
	response.JSON(w, http.StatusOK, map[string]string{"version": "0.1.0"})

}

func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	value, found := h.store.Get(key)

	if found {
		response.JSON(w, http.StatusOK, valueResponse{Value: value})
	} else {
		response.Error(w, http.StatusNotFound, "key not found")
	}
}

func (h *Handler) GetAll(w http.ResponseWriter, r *http.Request) {
	includeExpired := false
	if v := r.URL.Query().Get("include_expired"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			response.Error(w, http.StatusBadRequest, "invalid include_expired value")
			return
		}
		includeExpired = b
	}
	response.JSON(w, http.StatusOK, h.store.GetAll(includeExpired))
}

func (h *Handler) Set(w http.ResponseWriter, r *http.Request) {
	var req setRequest
	key := r.PathValue("key")

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			response.Error(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		response.Error(w, http.StatusBadRequest, "invalid input data")
		return
	}
	if err := h.store.Set(key, req.Value, time.Duration(req.TTLSeconds)*time.Second); err != nil {
		switch {
		case errors.Is(err, store.ErrValueTooLarge):
			response.Error(w, http.StatusRequestEntityTooLarge, "value too large")
		case errors.Is(err, store.ErrMemoryLimit):
			response.Error(w, http.StatusInsufficientStorage, "memory limit reached")
		default:
			response.Error(w, http.StatusInternalServerError, "something went wrong")
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	result := h.store.Delete(key)

	if !result {
		response.Error(w, http.StatusNotFound, "key not found or expired")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func panicHandler(w http.ResponseWriter, r *http.Request) {
	panic("тестовая паника")
}
func NewRouter(s store.Store) http.Handler {
	h := NewHandler(s)
	mux := http.NewServeMux()

	mux.HandleFunc("GET /keys", h.GetAll)
	mux.HandleFunc("GET /keys/{key}", h.Get)
	mux.HandleFunc("PUT /keys/{key}", h.Set)
	mux.HandleFunc("DELETE /keys/{key}", h.Delete)
	mux.HandleFunc("/healthz", healthzHandler)
	mux.HandleFunc("/version", versionHandler)
	mux.HandleFunc("/panic", panicHandler)

	return mux
}
