// SPDX-License-Identifier: AGPL-3.0-only
package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/openpak/news/internal/datasetfiles"
	"github.com/openpak/news/internal/smb35sp"
	"github.com/openpak/news/internal/svraid"
	"github.com/openpak/news/internal/t99cup"
	"github.com/openpak/news/render/switchbcat"
)

func syntheticFlatBufferBytes() []byte {
	b := make([]byte, 12)
	binary.LittleEndian.PutUint32(b[0:4], 8)
	binary.LittleEndian.PutUint16(b[4:6], 4)
	binary.LittleEndian.PutUint16(b[6:8], 4)
	binary.LittleEndian.PutUint32(b[8:12], 4)
	return b
}

func TestT99CupAndSVRaidEndpoints(t *testing.T) {
	root := t.TempDir()
	src, err := datasetfiles.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	registerInternal(mux, src)
	registerT99Cup(mux, root, src.Reload)
	registerSMB35Special(mux, root, src.Reload)
	registerSVRaid(mux, root, "", src.Reload)
	mux.Handle("/", switchbcat.NewService(src, "", nil).Mux())

	do := func(method, path, key string, body any) *httptest.ResponseRecorder {
		var buf bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			buf = *bytes.NewReader(raw)
		}
		req := httptest.NewRequest(method, path, &buf)
		if key != "" {
			req.Header.Set("X-Internal-Key", key)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// Unset keys -> 404.
	t.Setenv("BCAT_EVENTS_ADMIN_KEY", "")
	t.Setenv("BCAT_S2_FEST_ADMIN_KEY", "")
	if c := do(http.MethodGet, "/internal/v1/t99/cup/status", "", nil).Code; c != http.StatusNotFound {
		t.Fatalf("unset key t99: want 404, got %d", c)
	}
	if c := do(http.MethodGet, "/internal/v1/sv/raid/status", "", nil).Code; c != http.StatusNotFound {
		t.Fatalf("unset key sv: want 404, got %d", c)
	}

	// Falls back to BCAT_S2_FEST_ADMIN_KEY; wrong key -> 401.
	t.Setenv("BCAT_S2_FEST_ADMIN_KEY", "fallback-secret")
	if c := do(http.MethodGet, "/internal/v1/t99/cup/status", "bad", nil).Code; c != http.StatusUnauthorized {
		t.Fatalf("wrong key: want 401, got %d", c)
	}
	if rec := do(http.MethodGet, "/internal/v1/t99/cup/status", "fallback-secret", nil); rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("fallback status: %d %q %s", rec.Code, rec.Header().Get("Cache-Control"), rec.Body.String())
	}

	// BCAT_EVENTS_ADMIN_KEY overrides fallback.
	t.Setenv("BCAT_EVENTS_ADMIN_KEY", "events-secret")
	if c := do(http.MethodGet, "/internal/v1/t99/cup/status", "fallback-secret", nil).Code; c != http.StatusUnauthorized {
		t.Fatalf("expected BCAT_EVENTS_ADMIN_KEY override: %d", c)
	}

	now := time.Now().UTC().Truncate(time.Second)
	t99Plan := t99cup.Plan{
		ID:        99,
		BeginDate: now.Add(-time.Minute),
		EndDate:   now.Add(24 * time.Hour),
		Condition: "100",
		Reward:    "theme99",
	}
	if dry := do(http.MethodPost, "/internal/v1/t99/cup/publish?dry_run=1", "events-secret", t99Plan); dry.Code != 200 || !bytes.Contains(dry.Body.Bytes(), []byte(`"dry_run":true`)) {
		t.Fatalf("t99 dry-run: %d %s", dry.Code, dry.Body.String())
	}
	if pub := do(http.MethodPost, "/internal/v1/t99/cup/publish", "events-secret", t99Plan); pub.Code != 200 || !bytes.Contains(pub.Body.Bytes(), []byte(`"ev0099"`)) {
		t.Fatalf("t99 publish: %d %s", pub.Code, pub.Body.String())
	}
	if dl := do(http.MethodGet, "/api/emulator/v1/bcat/titles/"+t99cup.TitleID+"/files/"+t99cup.EventInfoPath, "", nil); dl.Code != 200 || !bytes.Contains(dl.Body.Bytes(), []byte("{Id:99\x00")) {
		t.Fatalf("t99 download: %d %q", dl.Code, dl.Body.Bytes())
	}
	if del := do(http.MethodDelete, "/internal/v1/t99/cup", "events-secret", nil); del.Code != 200 || !bytes.Contains(del.Body.Bytes(), []byte(`"deleted":true`)) {
		t.Fatalf("t99 delete: %d %s", del.Code, del.Body.String())
	}

	idBytes := make([]byte, 4)
	binary.LittleEndian.PutUint32(idBytes, 12345)
	fb := base64.StdEncoding.EncodeToString(syntheticFlatBufferBytes())
	svReq := svraid.PublishRequest{
		Target:  "both",
		EventID: "RAIDS-99",
		Files: map[string]string{
			"event_raid_identifier":     base64.StdEncoding.EncodeToString(idBytes),
			"raid_enemy_array":          fb,
			"fixed_reward_item_array":   fb,
			"lottery_reward_item_array": fb,
			"raid_priority_array":       fb,
		},
	}
	if dry := do(http.MethodPost, "/internal/v1/sv/raid/publish?dry_run=1", "events-secret", svReq); dry.Code != 200 || !bytes.Contains(dry.Body.Bytes(), []byte(`"dry_run":true`)) {
		t.Fatalf("sv dry-run: %d %s", dry.Code, dry.Body.String())
	}
	if pub := do(http.MethodPost, "/internal/v1/sv/raid/publish", "events-secret", svReq); pub.Code != 200 || !bytes.Contains(pub.Body.Bytes(), []byte(svraid.ScarletTitleID)) {
		t.Fatalf("sv publish: %d %s", pub.Code, pub.Body.String())
	}
	if dl := do(http.MethodGet, "/api/emulator/v1/bcat/titles/"+svraid.ScarletTitleID+"/files/01/event_raid_identifier", "", nil); dl.Code != 200 || len(dl.Body.Bytes()) != 4 {
		t.Fatalf("sv download: %d len=%d", dl.Code, dl.Body.Len())
	}
	if del := do(http.MethodDelete, "/internal/v1/sv/raid?target=both", "events-secret", nil); del.Code != 200 || !bytes.Contains(del.Body.Bytes(), []byte(`"scarlet":true`)) {
		t.Fatalf("sv delete: %d %s", del.Code, del.Body.String())
	}

	smbReq := smb35sp.PublishRequest{Mode: "rotating"}
	if dry := do(http.MethodPost, "/internal/v1/smb35/special/publish?dry_run=1", "events-secret", smbReq); dry.Code != 200 || !bytes.Contains(dry.Body.Bytes(), []byte(`"dry_run":true`)) {
		t.Fatalf("smb35 dry-run: %d %s", dry.Code, dry.Body.String())
	}
	if pub := do(http.MethodPost, "/internal/v1/smb35/special/publish", "events-secret", smbReq); pub.Code != 200 || !bytes.Contains(pub.Body.Bytes(), []byte(`"sp_battle_info/master"`)) {
		t.Fatalf("smb35 publish: %d %s", pub.Code, pub.Body.String())
	}
	if dl := do(http.MethodGet, "/api/emulator/v1/bcat/titles/"+smb35sp.TitleID+"/files/"+smb35sp.MasterPath, "", nil); dl.Code != 200 || !bytes.Contains(dl.Body.Bytes(), []byte("{Id:")) {
		t.Fatalf("smb35 download: %d %q", dl.Code, dl.Body.Bytes())
	}
	if st := do(http.MethodGet, "/internal/v1/smb35/special/status", "events-secret", nil); st.Code != 200 || !bytes.Contains(st.Body.Bytes(), []byte(`"phase":"live"`)) {
		t.Fatalf("smb35 status: %d %s", st.Code, st.Body.String())
	}
	if del := do(http.MethodDelete, "/internal/v1/smb35/special", "events-secret", nil); del.Code != 200 || !bytes.Contains(del.Body.Bytes(), []byte(`"deleted":true`)) {
		t.Fatalf("smb35 delete: %d %s", del.Code, del.Body.String())
	}
}
