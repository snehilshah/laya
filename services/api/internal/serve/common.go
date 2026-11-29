// Package serve hosts the HTTP entry points exposed by both CLIs.
// Each binary registers only its own handlers; this file holds the
// shared plumbing (CORS, JSON helpers, error envelope).
package serve

import (
	"encoding/json"
	"fmt"
	"github.com/snehilshah/laya/services/api/internal/appdir"
	"net/http"
	"os"
	"runtime/debug"
)

// EnableCORS adds permissive CORS headers. The Laya web app
// sets the actual origin via env var.
func EnableCORS(next http.Handler) http.Handler {
	origin := appdir.Getenv("WEB_ORIGIN")
	if origin == "" {
		origin = "*"
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers",
			"Content-Type, X-Spotify-Creds, X-Spotify-Client-ID, X-Spotify-Device-ID, X-Spotify-Username, X-Deemix-ARL")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// WriteJSON sends v as JSON with the given status.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// ErrEnvelope is the canonical error shape returned by every handler.
// Web clients should display .Message verbatim; .Detail is for logs.
type ErrEnvelope struct {
	Error ErrBody `json:"error"`
}

type ErrBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Detail  string `json:"detail,omitempty"`
}

// WriteErr sends a structured error envelope. code is a stable machine
// tag (snake_case); msg is short user-facing text. Use WriteErrDetail
// when you also want to attach a raw cause string for diagnostics.
func WriteErr(w http.ResponseWriter, status int, code, msg string) {
	WriteErrDetail(w, status, code, msg, "")
}

func WriteErrDetail(w http.ResponseWriter, status int, code, msg, detail string) {
	WriteJSON(w, status, ErrEnvelope{Error: ErrBody{Code: code, Message: msg, Detail: detail}})
}

// WriteErrFromGo wraps a Go error with the given code.
func WriteErrFromGo(w http.ResponseWriter, status int, code string, err error) {
	if err == nil {
		WriteErr(w, status, code, "unknown error")
		return
	}
	WriteErrDetail(w, status, code, err.Error(), "")
}

// Recover wraps a handler so panics become JSON 500s instead of empty
// responses. Without this a panic in a goroutine-less HTTP handler
// returns no body, and the web client sees "no response in result".
func Recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				stack := string(debug.Stack())
				fmt.Fprintf(os.Stderr, "panic in %s: %v\n%s\n", r.URL.Path, rec, stack)
				WriteErrDetail(w, http.StatusInternalServerError, "panic",
					fmt.Sprintf("panic in %s: %v", r.URL.Path, rec), stack)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// Health is a tiny ping endpoint registered by both CLIs.
func Health(w http.ResponseWriter, _ *http.Request) {
	WriteJSON(w, 200, map[string]string{"status": "ok"})
}
