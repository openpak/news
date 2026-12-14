// SPDX-License-Identifier: AGPL-3.0-only
package main

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/openpak/news/internal/svraid"
)

func registerSVRaid(mux *http.ServeMux, root, packsDir string, reload func() error) {
	runner := svraid.NewRunner(root, packsDir, reload)

	mux.HandleFunc("GET /internal/v1/sv/raid/status", eventsAdminAuth(func(w http.ResponseWriter, _ *http.Request) {
		st, err := runner.Status()
		if err != nil {
			writeAdminJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeAdminJSON(w, http.StatusOK, st)
	}))

	mux.HandleFunc("POST /internal/v1/sv/raid/publish", eventsAdminAuth(func(w http.ResponseWriter, r *http.Request) {
		var req svraid.PublishRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20))
		if err := dec.Decode(&req); err != nil {
			writeAdminJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json: " + err.Error()})
			return
		}
		res, err := runner.Publish(req, isDryRun(r))
		if err != nil {
			code := http.StatusInternalServerError
			if errors.Is(err, svraid.ErrInvalidRaid) {
				code = http.StatusBadRequest
			}
			writeAdminJSON(w, code, map[string]string{"error": err.Error()})
			return
		}
		writeAdminJSON(w, http.StatusOK, res)
	}))

	mux.HandleFunc("DELETE /internal/v1/sv/raid", eventsAdminAuth(func(w http.ResponseWriter, r *http.Request) {
		res, err := runner.Delete(r.URL.Query().Get("target"))
		if err != nil {
			code := http.StatusInternalServerError
			if errors.Is(err, svraid.ErrInvalidRaid) {
				code = http.StatusBadRequest
			}
			writeAdminJSON(w, code, map[string]string{"error": err.Error()})
			return
		}
		writeAdminJSON(w, http.StatusOK, res)
	}))
}
