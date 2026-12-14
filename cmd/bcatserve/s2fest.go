// SPDX-License-Identifier: AGPL-3.0-only
package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"

	"github.com/openpak/news/internal/s2fest"
)

func registerS2Fest(mux *http.ServeMux, root string, reload func() error) {
	runner := s2fest.NewRunner(root, reload)

	auth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			want := strings.TrimSpace(os.Getenv("BCAT_S2_FEST_ADMIN_KEY"))
			if want == "" {
				writeS2JSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
				return
			}
			got := sha256.Sum256([]byte(r.Header.Get("X-Internal-Key")))
			exp := sha256.Sum256([]byte(want))
			if subtle.ConstantTimeCompare(got[:], exp[:]) != 1 {
				writeS2JSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
				return
			}
			next(w, r)
		}
	}

	mux.HandleFunc("GET /internal/v1/s2/festival/current", auth(func(w http.ResponseWriter, _ *http.Request) {
		cur, err := runner.Current()
		if err != nil {
			writeS2JSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeS2JSON(w, http.StatusOK, map[string]any{"festival": cur})
	}))

	mux.HandleFunc("POST /internal/v1/s2/festival/dry-run", auth(func(w http.ResponseWriter, r *http.Request) {
		plan, ok := decodeS2Plan(w, r)
		if !ok {
			return
		}
		res, err := runner.DryRun(plan)
		if err != nil {
			writeS2Err(w, err)
			return
		}
		writeS2JSON(w, http.StatusOK, res)
	}))

	mux.HandleFunc("POST /internal/v1/s2/festival/publish", auth(func(w http.ResponseWriter, r *http.Request) {
		plan, ok := decodeS2Plan(w, r)
		if !ok {
			return
		}
		res, err := runner.Publish(plan)
		if err != nil {
			writeS2Err(w, err)
			return
		}
		writeS2JSON(w, http.StatusOK, res)
	}))
}

func decodeS2Plan(w http.ResponseWriter, r *http.Request) (s2fest.Plan, bool) {
	var plan s2fest.Plan
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	if err := dec.Decode(&plan); err != nil {
		writeS2JSON(w, http.StatusBadRequest, map[string]string{"error": "bad json: " + err.Error()})
		return plan, false
	}
	return plan, true
}

func writeS2Err(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	if errors.Is(err, s2fest.ErrBadPlan) {
		status = http.StatusBadRequest
	}
	writeS2JSON(w, status, map[string]string{"error": err.Error()})
}

func writeS2JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
