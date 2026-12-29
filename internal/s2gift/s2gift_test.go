// SPDX-License-Identifier: AGPL-3.0-only
package s2gift

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"reflect"
	"testing"
)

func TestEncodeDecodeRoundTrip(t *testing.T) {
	entries := []Entry{
		FoodTicket(1, TicketExp25, 3),
		FoodTicket(2, TicketCash25, 3),
		DrinkTicket(3, AbilityNames["swim_speed"], 2),
		AbilityChunks(4, AbilityNames["ink_saver_main"], 10),
		Gear(GearHead, 21001),
	}
	raw, err := Encode(entries)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != HeaderSize+len(entries)*EntrySize {
		t.Fatalf("len = %d, want %d", len(raw), HeaderSize+len(entries)*EntrySize)
	}
	if !bytes.Equal(raw[0:4], []byte("BZGN")) {
		t.Fatalf("magic = %q", raw[0:4])
	}
	if got := binary.LittleEndian.Uint32(raw[0x10:0x14]); got != 5 {
		t.Fatalf("header count = %d, want 5", got)
	}
	decoded, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded, entries) {
		t.Fatalf("round-trip mismatch:\n got  %+v\n want %+v", decoded, entries)
	}
}

func TestBinaryLayoutExactBytes(t *testing.T) {
	// Single 2.5x EXP food ticket: claim_id=7, subtype=0, ticket_type=5, ability=0, count=3.
	raw, err := Encode([]Entry{FoodTicket(7, TicketExp25, 3)})
	if err != nil {
		t.Fatal(err)
	}
	want := make([]byte, 48)
	copy(want[0x00:0x04], "BZGN")
	want[0x10] = 1    // entry_count = 1
	want[0x20] = 1    // kind = 1 (consumable)
	want[0x24] = 7    // claim_id = 7
	want[0x28] = 0    // subtype = 0 (ticket)
	want[0x29] = 5    // ticket_type = 5 (2.5x EXP)
	want[0x2A] = 0    // ability_id = 0
	want[0x2C] = 3    // count = 3
	if !bytes.Equal(raw, want) {
		t.Fatalf("encoded bytes mismatch:\n got  %x\n want %x", raw, want)
	}
}

func TestEncodeValidation(t *testing.T) {
	badCases := map[string][]Entry{
		"empty":              nil,
		"claim_id_too_high":  {FoodTicket(MaxClaimID+1, TicketExp20, 1)},
		"count_zero":         {FoodTicket(1, TicketExp20, 0)},
		"count_too_high":     {FoodTicket(1, TicketExp20, MaxCount+1)},
		"bad_ticket_type":    {FoodTicket(1, 7, 1)},
		"food_with_ability":  {{Kind: KindConsumable, ClaimID: 1, Subtype: SubtypeTicket, TicketType: TicketExp20, AbilityID: 1, Count: 1}},
		"drink_bad_ability":  {DrinkTicket(1, 14, 1)},
		"chunk_with_ticket":  {{Kind: KindConsumable, ClaimID: 1, Subtype: SubtypeChunk, TicketType: 1, AbilityID: 2, Count: 5}},
		"chunk_bad_ability":  {AbilityChunks(1, 14, 5)},
		"bad_subtype":        {{Kind: KindConsumable, ClaimID: 1, Subtype: 2, Count: 1}},
		"bad_gear_kind":      {Gear(3, 100)},
		"zero_gear_id":       {Gear(GearClothes, 0)},
		"duplicate_claim_id": {FoodTicket(42, TicketExp20, 1), FoodTicket(42, TicketCash20, 1)},
	}
	for name, entries := range badCases {
		if _, err := Encode(entries); err == nil {
			t.Errorf("%s: expected error, got nil", name)
		}
	}
}

func TestMoreHelper(t *testing.T) {
	m, err := More([]Entry{FoodTicket(10, TicketExp25, 2)}, "Claim in Splatoon 2")
	if err != nil {
		t.Fatal(err)
	}
	if m.Type != "game" || m.Text != "Claim in Splatoon 2" || len(m.ApplicationIDs) != 3 {
		t.Fatalf("unexpected more: %+v", m)
	}
	raw, err := base64.StdEncoding.DecodeString(m.ApplicationArgB64)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(raw)
	if err != nil || len(got) != 1 || got[0].ClaimID != 10 {
		t.Fatalf("decoded more arg = %+v, %v", got, err)
	}
}
