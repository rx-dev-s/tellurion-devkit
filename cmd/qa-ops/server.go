package main

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
)

type apiServer struct {
	gw    *Gateway
	token []byte
}

func NewHandler(gw *Gateway, token string) http.Handler {
	return &apiServer{gw: gw, token: []byte(token)}
}

func (s *apiServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/healthz":
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	case "/v1/actions":
		s.handleAction(w, r)
		return
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
	}
}

func (s *apiServer) handleAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
		return
	}
	if !s.authorized(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request", "detail": err.Error()})
		return
	}
	var req Request
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request", "detail": err.Error()})
		return
	}
	actor := strings.TrimSpace(r.Header.Get("X-Actor"))
	if actor == "" {
		actor = "qa-ops-client"
	}
	res, err := s.gw.Perform(r.Context(), req, actor)
	if err != nil {
		code := errorCode(err)
		writeJSON(w, statusForCode(code), map[string]any{
			"status":   res.Status,
			"error":    code,
			"detail":   err.Error(),
			"audit_id": res.AuditID,
		})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *apiServer) authorized(r *http.Request) bool {
	header := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	got := []byte(strings.TrimSpace(strings.TrimPrefix(header, prefix)))
	return subtle.ConstantTimeCompare(got, s.token) == 1
}

func statusForCode(code string) int {
	switch code {
	case "invalid_request":
		return http.StatusBadRequest
	case "forbidden_target", "forbidden_namespace", "replicas_out_of_range", "ttl_out_of_range":
		return http.StatusForbidden
	case "audit_unavailable":
		return http.StatusServiceUnavailable
	case "execution_failed", "verification_failed":
		return http.StatusBadGateway
	default:
		return http.StatusInternalServerError
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		log.Printf("write response failed: %v", err)
	}
}
