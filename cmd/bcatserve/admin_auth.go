// SPDX-License-Identifier: AGPL-3.0-only
package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"os"
	"strings"
)

func eventsAdminKey() string {
	if k := strings.TrimSpace(os.Getenv("BCAT_EVENTS_ADMIN_KEY")); k != "" {
		return k
	}
	return strings.TrimSpace(os.Getenv("BCAT_S2_FEST_ADMIN_KEY"))
}

func eventsAdminAuth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		want := eventsAdminKey()
		if want == "" {
			http.NotFound(w, r)
			return
		}
		got := strings.TrimSpace(r.Header.Get("X-Internal-Key"))
		wantHash := sha256.Sum256([]byte(want))
		gotHash := sha256.Sum256([]byte(got))
		if subtle.ConstantTimeCompare(wantHash[:], gotHash[:]) != 1 {
			writeAdminJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		h(w, r)
	}
}

func writeAdminJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func isDryRun(r *http.Request) bool {
	v := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("dry_run")))
	return v == "1" || v == "true" || v == "yes"
}
