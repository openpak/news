// SPDX-License-Identifier: AGPL-3.0-only
package main

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/openpak/news/internal/smb35sp"
)

func registerSMB35Special(mux *http.ServeMux, root string, reload func() error) *smb35sp.Runner {
	runner := smb35sp.NewRunner(root, reload)

	mux.HandleFunc("GET /internal/v1/smb35/special/status", eventsAdminAuth(func(w http.ResponseWriter, _ *http.Request) {
		st, err := runner.Status()
		if err != nil {
			writeAdminJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeAdminJSON(w, http.StatusOK, st)
	}))

	mux.HandleFunc("POST /internal/v1/smb35/special/publish", eventsAdminAuth(func(w http.ResponseWriter, r *http.Request) {
		var req smb35sp.PublishRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		if err := dec.Decode(&req); err != nil {
			writeAdminJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json: " + err.Error()})
			return
		}
		res, err := runner.Publish(req, isDryRun(r))
		if err != nil {
			code := http.StatusInternalServerError
			if errors.Is(err, smb35sp.ErrInvalidSpecial) {
				code = http.StatusBadRequest
			}
			writeAdminJSON(w, code, map[string]string{"error": err.Error()})
			return
		}
		writeAdminJSON(w, http.StatusOK, res)
	}))

	mux.HandleFunc("DELETE /internal/v1/smb35/special", eventsAdminAuth(func(w http.ResponseWriter, _ *http.Request) {
		res, err := runner.Delete()
		if err != nil {
			writeAdminJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeAdminJSON(w, http.StatusOK, res)
	}))

	return runner
}
