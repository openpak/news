// SPDX-License-Identifier: AGPL-3.0-only
package smb35sp

import (
	"bytes"
	"errors"
	"testing"
	"time"
)

func TestEncodeParseRoundTripAndValidation(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	plans := []Plan{
		{
			ID:          1,
			BoardID:     201,
			ReleaseDate: now.Add(-48 * time.Hour),
			BeginDate:   now.Add(-24 * time.Hour),
			EndDate:     now.Add(48 * time.Hour),
			CourseSets:  []string{"T35/C100/fire\nall", "T40/C50/star\n1-1/1-2\n8-4"},
		},
		{
			ID:          2,
			BoardID:     202,
			ReleaseDate: now.Add(24 * time.Hour),
			BeginDate:   now.Add(48 * time.Hour),
			EndDate:     now.Add(120 * time.Hour),
			CourseSets:  []string{"T35/C0\nrandB"},
		},
	}

	raw, parsed, vf, vu, err := encodeWithNow(plans, now)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if len(parsed) != 2 || parsed[0].ID != 1 || parsed[0].BoardID != 201 || len(parsed[0].CourseSets) != 2 {
		t.Fatalf("parsed: %+v", parsed)
	}
	if !bytes.HasPrefix(raw, []byte("{Id:1\x00BoardId:201\x00")) {
		t.Fatalf("unexpected wire prefix: %q", raw[:32])
	}
	if raw[len(raw)-1] != 0 {
		t.Fatalf("expected trailing NUL terminator")
	}
	if !vu.After(vf) {
		t.Fatalf("validity window invalid: %v..%v", vf, vu)
	}

	// Reject reserved standard category 100.
	bad := plans[0]
	bad.BoardID = StandardCatID
	if _, _, _, _, err := encodeWithNow([]Plan{bad}, now); !errors.Is(err, ErrInvalidSpecial) {
		t.Fatalf("expected ErrInvalidSpecial for board_id=100, got %v", err)
	}

	// Reject duplicate BoardID.
	dup := []Plan{plans[0], plans[1]}
	dup[1].BoardID = dup[0].BoardID
	if _, _, _, _, err := encodeWithNow(dup, now); !errors.Is(err, ErrInvalidSpecial) {
		t.Fatalf("expected ErrInvalidSpecial for duplicate board_id, got %v", err)
	}

	// Reject invalid stage code 9-1.
	badCourse := plans[0]
	badCourse.CourseSets = []string{"T35/C0\n9-1"}
	if _, _, _, _, err := encodeWithNow([]Plan{badCourse}, now); !errors.Is(err, ErrInvalidSpecial) {
		t.Fatalf("expected ErrInvalidSpecial for 9-1, got %v", err)
	}
}

func TestRotatingScheduleAndRunnerLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	plans := RotatingSchedule(now)
	if len(plans) != 3 {
		t.Fatalf("expected 3 battles, got %d", len(plans))
	}
	_, parsed, _, _, err := encodeWithNow(plans, now)
	if err != nil {
		t.Fatalf("rotating encode: %v", err)
	}
	cur, phase := selectActive(parsed, now)
	if cur == nil || phase != "live" {
		t.Fatalf("expected live current battle, got cur=%+v phase=%q", cur, phase)
	}

	root := t.TempDir()
	reloads := 0
	runner := NewRunner(root, func() error { reloads++; return nil })

	updated, err := runner.EnsureRotating(now)
	if err != nil || !updated || reloads != 1 {
		t.Fatalf("EnsureRotating first: updated=%v reloads=%d err=%v", updated, reloads, err)
	}
	// Second call while live is a no-op.
	updated, err = runner.EnsureRotating(now)
	if err != nil || updated || reloads != 1 {
		t.Fatalf("EnsureRotating second: updated=%v reloads=%d err=%v", updated, reloads, err)
	}

	st, err := runner.Status()
	if err != nil || !st.Active || !st.HasMaster || len(st.Battles) != 3 {
		t.Fatalf("status: %+v err=%v", st, err)
	}

	del, err := runner.Delete()
	if err != nil || !del.Deleted || reloads != 2 {
		t.Fatalf("delete: %+v reloads=%d err=%v", del, reloads, err)
	}
}
