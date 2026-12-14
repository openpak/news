// SPDX-License-Identifier: AGPL-3.0-only
package main

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/openpak/news/internal/t99cup"
)

func registerT99Cup(mux *http.ServeMux, root string, reload func() error) {
	runner := t99cup.NewRunner(root, reload)

	mux.HandleFunc("GET /internal/v1/t99/cup/status", eventsAdminAuth(func(w http.ResponseWriter, _ *http.Request) {
		st, err := runner.Status()
		if err != nil {
			writeAdminJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeAdminJSON(w, http.StatusOK, st)
	}))

	mux.HandleFunc("POST /internal/v1/t99/cup/publish", eventsAdminAuth(func(w http.ResponseWriter, r *http.Request) {
		var plan t99cup.Plan
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		if err := dec.Decode(&plan); err != nil {
			writeAdminJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json: " + err.Error()})
			return
		}
		res, err := runner.Publish(plan, isDryRun(r))
		if err != nil {
			code := http.StatusInternalServerError
			if errors.Is(err, t99cup.ErrInvalidCup) {
				code = http.StatusBadRequest
			}
			writeAdminJSON(w, code, map[string]string{"error": err.Error()})
			return
		}
		writeAdminJSON(w, http.StatusOK, res)
	}))

	mux.HandleFunc("DELETE /internal/v1/t99/cup", eventsAdminAuth(func(w http.ResponseWriter, _ *http.Request) {
		res, err := runner.Delete()
		if err != nil {
			writeAdminJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeAdminJSON(w, http.StatusOK, res)
	}))
}
