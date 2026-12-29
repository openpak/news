// SPDX-License-Identifier: AGPL-3.0-only
// Package s2gift builds and parses Splatoon 2's Switch News gift crate launch
// parameters ("BZGN").
//
// When a player launches Splatoon 2 from a Switch News article whose "more"
// button carries a binary application_arg, the game reads the payload through
// nn::oe::TryPopLaunchParameter (4096-byte buffer), checks the 32-byte "BZGN"
// header, and delivers each 16-byte item into the Inkopolis Square Delivery
// Box without requiring any client modification.
//
// Wire layout (verified against Splatoon 2 v5.5.2, little-endian):
//
//	Header (32 bytes):
//	  0x00..0x04  uint32  Magic = 0x4E475A42 ("BZGN")
//	  0x04..0x10  [12]byte reserved (0)
//	  0x10..0x14  uint32  EntryCount (1..254)
//	  0x14..0x20  [12]byte reserved (0)
//
//	Entry (16 bytes each, starting at 0x20):
//	  Kind == 0 (Promo Gear):
//	    0x00..0x04  uint32  0
//	    0x04..0x08  uint32  GearKind (0=Head, 1=Clothes, 2=Shoes)
//	    0x08..0x0C  uint32  GearID (game checks GearInfo.HowToGet in {1, 2})
//	    0x0C..0x10  uint32  0
//
//	  Kind == 1 (Crusty Sean Ticket or Ability Chunk):
//	    0x00..0x04  uint32  1
//	    0x04..0x08  uint32  ClaimID (0..1023; bitset in SaveDataCmn prevents double claim)
//	    0x08        uint8   Subtype (0=Ticket, 1=Ability Chunk)
//	    0x09        uint8   TicketType (0..6 for Subtype 0; 0 for Subtype 1)
//	    0x0A        uint8   AbilityID (0..13 for Drink ticket or Chunk; 0 for food tickets)
//	    0x0B        uint8   0
//	    0x0C..0x10  uint32  Count (1..99)
package s2gift

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"strings"

	"github.com/openpak/news/internal/newsseed"
)

const (
	// Magic is the little-endian "BZGN" header signature.
	Magic uint32 = 0x4E475A42

	// HeaderSize is the byte size of the BZGN header.
	HeaderSize = 32

	// EntrySize is the byte size of each BZGN item record.
	EntrySize = 16

	// MaxPayloadBytes is Splatoon 2's TryPopLaunchParameter buffer limit.
	MaxPayloadBytes = 0x1000

	// MaxEntries is the maximum number of items in one BZGN payload (254).
	MaxEntries = (MaxPayloadBytes - HeaderSize) / EntrySize

	// MaxClaimID is the highest one-time claim bit index in SaveDataCmn.
	MaxClaimID uint32 = 0x3FF

	// MaxCount is the per-entry item stack limit.
	MaxCount uint32 = 99

	// MaxAbilityID is the highest drink/chunk ability index (0..13).
	MaxAbilityID uint8 = 13
)

// Splatoon 2 regional title IDs (EUR, USA, JPN). Listing all three in
// more.application_ids lets one Switch News article launch whichever regional
// copy the player has installed.
const (
	TitleIDEUR = "0100f8f0000a2000"
	TitleIDUSA = "01003bc0000a0000"
	TitleIDJPN = "01003c700009c000"
)

// AllTitleIDs returns all three Splatoon 2 regional title IDs in a fresh slice.
func AllTitleIDs() []string {
	return []string{TitleIDEUR, TitleIDUSA, TitleIDJPN}
}

// Entry kind values.
const (
	KindGear       uint32 = 0
	KindConsumable uint32 = 1
)

// GearKind values for KindGear entries.
const (
	GearHead    uint32 = 0
	GearClothes uint32 = 1
	GearShoes   uint32 = 2
)

// Subtype values for KindConsumable entries.
const (
	SubtypeTicket uint8 = 0
	SubtypeChunk  uint8 = 1
)

// Crusty Sean ticket types for SubtypeTicket entries.
const (
	TicketExp15  uint8 = 0 // 1.5x EXP
	TicketExp20  uint8 = 1 // 2.0x EXP
	TicketCash15 uint8 = 2 // 1.5x Cash
	TicketCash20 uint8 = 3 // 2.0x Cash
	TicketDrink  uint8 = 4 // Ability drink ticket (uses AbilityID 0..13)
	TicketExp25  uint8 = 5 // 2.5x EXP
	TicketCash25 uint8 = 6 // 2.5x Cash
)

// TicketNames maps CLI/human ticket identifiers to TicketType values.
var TicketNames = map[string]uint8{
	"exp15":  TicketExp15,
	"exp20":  TicketExp20,
	"exp25":  TicketExp25,
	"cash15": TicketCash15,
	"cash20": TicketCash20,
	"cash25": TicketCash25,
}

// AbilityNames maps CLI/human ability identifiers to Splatoon 2 ability IDs (0..13).
var AbilityNames = map[string]uint8{
	"ink_saver_main":  0,
	"ink_saver_sub":   1,
	"ink_recovery":    2,
	"run_speed":       3,
	"swim_speed":      4,
	"special_charge":  5,
	"special_saver":   6,
	"special_power":   7,
	"quick_respawn":   8,
	"quick_superjump": 9,
	"sub_power":       10,
	"ink_resistance":  11,
	"bomb_defense":    12,
	"main_power":      13,
}

// GearKindNames maps CLI/human gear slot names to GearKind values.
var GearKindNames = map[string]uint32{
	"head":    GearHead,
	"clothes": GearClothes,
	"shoes":   GearShoes,
}

// Entry is one item inside a Splatoon 2 BZGN gift crate.
type Entry struct {
	Kind uint32 // KindGear (0) or KindConsumable (1)

	// KindGear fields:
	GearKind uint32
	GearID   uint32

	// KindConsumable fields:
	ClaimID    uint32
	Subtype    uint8
	TicketType uint8
	AbilityID  uint8
	Count      uint32
}

// FoodTicket constructs a Crusty Sean EXP or Cash food ticket entry.
func FoodTicket(claimID uint32, ticketType uint8, count uint32) Entry {
	return Entry{
		Kind:       KindConsumable,
		ClaimID:    claimID,
		Subtype:    SubtypeTicket,
		TicketType: ticketType,
		Count:      count,
	}
}

// DrinkTicket constructs a Crusty Sean ability drink ticket entry.
func DrinkTicket(claimID uint32, abilityID uint8, count uint32) Entry {
	return Entry{
		Kind:       KindConsumable,
		ClaimID:    claimID,
		Subtype:    SubtypeTicket,
		TicketType: TicketDrink,
		AbilityID:  abilityID,
		Count:      count,
	}
}

// AbilityChunks constructs an ability chunk gift entry.
func AbilityChunks(claimID uint32, abilityID uint8, count uint32) Entry {
	return Entry{
		Kind:      KindConsumable,
		ClaimID:   claimID,
		Subtype:   SubtypeChunk,
		AbilityID: abilityID,
		Count:     count,
	}
}

// Gear constructs a promotional gear gift entry.
func Gear(gearKind, gearID uint32) Entry {
	return Entry{
		Kind:     KindGear,
		GearKind: gearKind,
		GearID:   gearID,
	}
}

// Validate checks a single entry against Splatoon 2's parser constraints.
func (e Entry) Validate() error {
	switch e.Kind {
	case KindGear:
		if e.GearKind > GearShoes {
			return fmt.Errorf("gear_kind %d out of range 0..2", e.GearKind)
		}
		if e.GearID == 0 {
			return fmt.Errorf("gear_id must be non-zero")
		}
		if e.ClaimID != 0 || e.Subtype != 0 || e.TicketType != 0 || e.AbilityID != 0 || e.Count != 0 {
			return fmt.Errorf("gear entry must not set consumable fields")
		}
		return nil
	case KindConsumable:
		if e.GearKind != 0 || e.GearID != 0 {
			return fmt.Errorf("consumable entry must not set gear fields")
		}
		if e.ClaimID > MaxClaimID {
			return fmt.Errorf("claim_id %d out of range 0..%d", e.ClaimID, MaxClaimID)
		}
		if e.Count < 1 || e.Count > MaxCount {
			return fmt.Errorf("count %d out of range 1..%d", e.Count, MaxCount)
		}
		switch e.Subtype {
		case SubtypeTicket:
			if e.TicketType > TicketCash25 {
				return fmt.Errorf("ticket_type %d out of range 0..%d", e.TicketType, TicketCash25)
			}
			if e.TicketType == TicketDrink {
				if e.AbilityID > MaxAbilityID {
					return fmt.Errorf("drink ability_id %d out of range 0..%d", e.AbilityID, MaxAbilityID)
				}
			} else if e.AbilityID != 0 {
				return fmt.Errorf("food ticket must have ability_id 0 (got %d)", e.AbilityID)
			}
		case SubtypeChunk:
			if e.TicketType != 0 {
				return fmt.Errorf("ability chunk must have ticket_type 0 (got %d)", e.TicketType)
			}
			if e.AbilityID > MaxAbilityID {
				return fmt.Errorf("chunk ability_id %d out of range 0..%d", e.AbilityID, MaxAbilityID)
			}
		default:
			return fmt.Errorf("consumable subtype %d must be 0 (ticket) or 1 (chunk)", e.Subtype)
		}
		return nil
	default:
		return fmt.Errorf("unknown entry kind %d (expected 0 or 1)", e.Kind)
	}
}

// Encode serialises entries into a validated Splatoon 2 "BZGN" binary payload.
func Encode(entries []Entry) ([]byte, error) {
	if len(entries) == 0 || len(entries) > MaxEntries {
		return nil, fmt.Errorf("entry count %d out of range 1..%d", len(entries), MaxEntries)
	}
	seenClaims := map[uint32]int{}
	for i, e := range entries {
		if err := e.Validate(); err != nil {
			return nil, fmt.Errorf("entry %d: %w", i, err)
		}
		if e.Kind == KindConsumable {
			if prev, dup := seenClaims[e.ClaimID]; dup {
				return nil, fmt.Errorf("entry %d duplicates claim_id %d already used by entry %d", i, e.ClaimID, prev)
			}
			seenClaims[e.ClaimID] = i
		}
	}
	buf := make([]byte, HeaderSize+len(entries)*EntrySize)
	binary.LittleEndian.PutUint32(buf[0x00:0x04], Magic)
	binary.LittleEndian.PutUint32(buf[0x10:0x14], uint32(len(entries)))
	for i, e := range entries {
		off := HeaderSize + i*EntrySize
		binary.LittleEndian.PutUint32(buf[off+0x00:off+0x04], e.Kind)
		switch e.Kind {
		case KindGear:
			binary.LittleEndian.PutUint32(buf[off+0x04:off+0x08], e.GearKind)
			binary.LittleEndian.PutUint32(buf[off+0x08:off+0x0C], e.GearID)
		case KindConsumable:
			binary.LittleEndian.PutUint32(buf[off+0x04:off+0x08], e.ClaimID)
			buf[off+0x08] = e.Subtype
			buf[off+0x09] = e.TicketType
			buf[off+0x0A] = e.AbilityID
			binary.LittleEndian.PutUint32(buf[off+0x0C:off+0x10], e.Count)
		}
	}
	return buf, nil
}

// Decode parses and validates a Splatoon 2 "BZGN" binary payload.
func Decode(raw []byte) ([]Entry, error) {
	if len(raw) < HeaderSize+EntrySize || len(raw) > MaxPayloadBytes {
		return nil, fmt.Errorf("payload size %d out of range %d..%d", len(raw), HeaderSize+EntrySize, MaxPayloadBytes)
	}
	if magic := binary.LittleEndian.Uint32(raw[0x00:0x04]); magic != Magic {
		return nil, fmt.Errorf("bad magic 0x%08x (want 0x%08x)", magic, Magic)
	}
	for i := 0x04; i < 0x10; i++ {
		if raw[i] != 0 {
			return nil, fmt.Errorf("non-zero reserved header byte at 0x%02x", i)
		}
	}
	count := binary.LittleEndian.Uint32(raw[0x10:0x14])
	if count == 0 || int(count) > MaxEntries {
		return nil, fmt.Errorf("entry count %d out of range 1..%d", count, MaxEntries)
	}
	for i := 0x14; i < 0x20; i++ {
		if raw[i] != 0 {
			return nil, fmt.Errorf("non-zero reserved header byte at 0x%02x", i)
		}
	}
	wantLen := HeaderSize + int(count)*EntrySize
	if len(raw) != wantLen {
		return nil, fmt.Errorf("payload length %d does not match header count %d (want %d)", len(raw), count, wantLen)
	}
	entries := make([]Entry, count)
	for i := uint32(0); i < count; i++ {
		off := HeaderSize + int(i)*EntrySize
		kind := binary.LittleEndian.Uint32(raw[off : off+4])
		var e Entry
		e.Kind = kind
		switch kind {
		case KindGear:
			e.GearKind = binary.LittleEndian.Uint32(raw[off+4 : off+8])
			e.GearID = binary.LittleEndian.Uint32(raw[off+8 : off+12])
			if binary.LittleEndian.Uint32(raw[off+12:off+16]) != 0 {
				return nil, fmt.Errorf("entry %d: non-zero reserved gear trailing word", i)
			}
		case KindConsumable:
			e.ClaimID = binary.LittleEndian.Uint32(raw[off+4 : off+8])
			e.Subtype = raw[off+8]
			e.TicketType = raw[off+9]
			e.AbilityID = raw[off+10]
			if raw[off+11] != 0 {
				return nil, fmt.Errorf("entry %d: non-zero reserved byte at +0x0b", i)
			}
			e.Count = binary.LittleEndian.Uint32(raw[off+12 : off+16])
		default:
			return nil, fmt.Errorf("entry %d: unknown kind %d", i, kind)
		}
		if err := e.Validate(); err != nil {
			return nil, fmt.Errorf("entry %d: %w", i, err)
		}
		entries[i] = e
	}
	return entries, nil
}

// More builds a Switch News "more" button specification targeting all three
// Splatoon 2 regional editions (EUR, USA, JPN) with the encoded BZGN crate.
func More(entries []Entry, buttonText string) (*newsseed.More, error) {
	raw, err := Encode(entries)
	if err != nil {
		return nil, err
	}
	return &newsseed.More{
		Type:              "game",
		Text:              strings.TrimSpace(buttonText),
		ApplicationIDs:    AllTitleIDs(),
		ApplicationArgB64: base64.StdEncoding.EncodeToString(raw),
	}, nil
}

// String returns a human-readable summary of an Entry.
func (e Entry) String() string {
	switch e.Kind {
	case KindGear:
		kind := fmt.Sprintf("kind(%d)", e.GearKind)
		switch e.GearKind {
		case GearHead:
			kind = "head"
		case GearClothes:
			kind = "clothes"
		case GearShoes:
			kind = "shoes"
		}
		return fmt.Sprintf("gear:%s:%d", kind, e.GearID)
	case KindConsumable:
		if e.Subtype == SubtypeChunk {
			return fmt.Sprintf("chunk:claim=%d:ability=%s(%d):count=%d", e.ClaimID, abilityLabel(e.AbilityID), e.AbilityID, e.Count)
		}
		if e.TicketType == TicketDrink {
			return fmt.Sprintf("drink:claim=%d:ability=%s(%d):count=%d", e.ClaimID, abilityLabel(e.AbilityID), e.AbilityID, e.Count)
		}
		return fmt.Sprintf("ticket:claim=%d:type=%s(%d):count=%d", e.ClaimID, ticketLabel(e.TicketType), e.TicketType, e.Count)
	default:
		return fmt.Sprintf("unknown(kind=%d)", e.Kind)
	}
}

func ticketLabel(t uint8) string {
	for k, v := range TicketNames {
		if v == t {
			return k
		}
	}
	return fmt.Sprintf("type%d", t)
}

func abilityLabel(a uint8) string {
	for k, v := range AbilityNames {
		if v == a {
			return k
		}
	}
	return fmt.Sprintf("ability%d", a)
}
