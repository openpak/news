// SPDX-License-Identifier: AGPL-3.0-only
// Command s2gift builds or inspects Splatoon 2 Switch News gift crate payloads
// ("BZGN") and prints a ready-to-use Switch News "more" button JSON object.
//
// Examples:
//
//	s2gift -text "Claim in Splatoon 2" -ticket 1:exp25:3 -ticket 2:cash25:3 -chunk 3:swim_speed:10
//	s2gift -drink 4:ink_saver_main:2 -gear head:21001 -b64
//	s2gift -decode-b64 QlpHTg...
package main

import (
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"

	"github.com/openpak/news/internal/s2gift"
)

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func main() {
	log.SetFlags(0)
	var tickets, drinks, chunks, gears stringList
	flag.Var(&tickets, "ticket", "food ticket: <claim_id>:<exp15|exp20|exp25|cash15|cash20|cash25>:<count> (repeatable)")
	flag.Var(&drinks, "drink", "drink ticket: <claim_id>:<ability_name_or_0..13>:<count> (repeatable)")
	flag.Var(&chunks, "chunk", "ability chunks: <claim_id>:<ability_name_or_0..13>:<count> (repeatable)")
	flag.Var(&gears, "gear", "promo gear: <head|clothes|shoes>:<gear_id> (repeatable)")
	text := flag.String("text", "", "optional Switch News button label (more.text)")
	b64Only := flag.Bool("b64", false, "print only the base64 application_arg_b64 value")
	outFile := flag.String("out", "", "write raw binary BZGN payload to file")
	decodeB64 := flag.String("decode-b64", "", "decode and inspect a base64 BZGN payload")
	decodeFile := flag.String("decode-file", "", "decode and inspect a raw binary BZGN file")
	flag.Parse()

	if *decodeB64 != "" || *decodeFile != "" {
		var raw []byte
		var err error
		if *decodeB64 != "" {
			raw, err = base64.StdEncoding.DecodeString(strings.TrimSpace(*decodeB64))
		} else {
			raw, err = os.ReadFile(*decodeFile)
		}
		if err != nil {
			log.Fatalf("decode input: %v", err)
		}
		entries, err := s2gift.Decode(raw)
		if err != nil {
			log.Fatalf("invalid BZGN payload: %v", err)
		}
		fmt.Printf("valid BZGN payload (%d bytes, %d entries):\n", len(raw), len(entries))
		for i, e := range entries {
			fmt.Printf("  [%d] %s\n", i, e)
		}
		return
	}

	var entries []s2gift.Entry
	for _, spec := range tickets {
		e, err := parseTicket(spec)
		if err != nil {
			log.Fatalf("-ticket %q: %v", spec, err)
		}
		entries = append(entries, e)
	}
	for _, spec := range drinks {
		e, err := parseAbilityConsumable(spec, true)
		if err != nil {
			log.Fatalf("-drink %q: %v", spec, err)
		}
		entries = append(entries, e)
	}
	for _, spec := range chunks {
		e, err := parseAbilityConsumable(spec, false)
		if err != nil {
			log.Fatalf("-chunk %q: %v", spec, err)
		}
		entries = append(entries, e)
	}
	for _, spec := range gears {
		e, err := parseGear(spec)
		if err != nil {
			log.Fatalf("-gear %q: %v", spec, err)
		}
		entries = append(entries, e)
	}
	if len(entries) == 0 {
		flag.Usage()
		os.Exit(2)
	}

	raw, err := s2gift.Encode(entries)
	if err != nil {
		log.Fatalf("encode: %v", err)
	}
	if *outFile != "" {
		if err := os.WriteFile(*outFile, raw, 0644); err != nil {
			log.Fatalf("write %s: %v", *outFile, err)
		}
		fmt.Fprintf(os.Stderr, "wrote %d bytes (%d entries) to %s\n", len(raw), len(entries), *outFile)
		return
	}
	if *b64Only {
		fmt.Println(base64.StdEncoding.EncodeToString(raw))
		return
	}
	more, err := s2gift.More(entries, *text)
	if err != nil {
		log.Fatalf("more: %v", err)
	}
	out, err := json.MarshalIndent(map[string]any{"more": more}, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(string(out))
}

func parseUint32(s string) (uint32, error) {
	v, err := strconv.ParseUint(s, 10, 32)
	return uint32(v), err
}

func parseAbility(s string) (uint8, error) {
	if id, ok := s2gift.AbilityNames[strings.ToLower(s)]; ok {
		return id, nil
	}
	v, err := strconv.ParseUint(s, 10, 8)
	if err != nil || v > uint64(s2gift.MaxAbilityID) {
		return 0, fmt.Errorf("unknown ability %q (use 0..%d or name like swim_speed)", s, s2gift.MaxAbilityID)
	}
	return uint8(v), nil
}

func parseTicket(spec string) (s2gift.Entry, error) {
	parts := strings.Split(spec, ":")
	if len(parts) != 3 {
		return s2gift.Entry{}, fmt.Errorf("expected <claim_id>:<type>:<count>")
	}
	claimID, err := parseUint32(parts[0])
	if err != nil {
		return s2gift.Entry{}, fmt.Errorf("claim_id: %w", err)
	}
	tt, ok := s2gift.TicketNames[strings.ToLower(parts[1])]
	if !ok {
		return s2gift.Entry{}, fmt.Errorf("unknown ticket type %q (expected exp15, exp20, exp25, cash15, cash20, cash25)", parts[1])
	}
	count, err := parseUint32(parts[2])
	if err != nil {
		return s2gift.Entry{}, fmt.Errorf("count: %w", err)
	}
	return s2gift.FoodTicket(claimID, tt, count), nil
}

func parseAbilityConsumable(spec string, isDrink bool) (s2gift.Entry, error) {
	parts := strings.Split(spec, ":")
	if len(parts) != 3 {
		return s2gift.Entry{}, fmt.Errorf("expected <claim_id>:<ability>:<count>")
	}
	claimID, err := parseUint32(parts[0])
	if err != nil {
		return s2gift.Entry{}, fmt.Errorf("claim_id: %w", err)
	}
	ab, err := parseAbility(parts[1])
	if err != nil {
		return s2gift.Entry{}, err
	}
	count, err := parseUint32(parts[2])
	if err != nil {
		return s2gift.Entry{}, fmt.Errorf("count: %w", err)
	}
	if isDrink {
		return s2gift.DrinkTicket(claimID, ab, count), nil
	}
	return s2gift.AbilityChunks(claimID, ab, count), nil
}

func parseGear(spec string) (s2gift.Entry, error) {
	parts := strings.Split(spec, ":")
	if len(parts) != 2 {
		return s2gift.Entry{}, fmt.Errorf("expected <head|clothes|shoes>:<gear_id>")
	}
	kind, ok := s2gift.GearKindNames[strings.ToLower(parts[0])]
	if !ok {
		return s2gift.Entry{}, fmt.Errorf("unknown gear kind %q (expected head, clothes, shoes)", parts[0])
	}
	id, err := parseUint32(parts[1])
	if err != nil {
		return s2gift.Entry{}, fmt.Errorf("gear_id: %w", err)
	}
	return s2gift.Gear(kind, id), nil
}
