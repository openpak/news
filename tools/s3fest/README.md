# Stage a Splatoon 3 festival offline

This experimental tool packages original resources for a three-team event. It
writes files only. It never contacts a server or changes an active festival.
Running the example does not produce a playable event. The client still needs
the right resource names, formats, content and phase assignments.

## Inputs

Use Python 3.14 with the Python `cryptography` package installed. Run
`python3 -m unittest` in this directory for a synthetic test. It needs no game
files, network connection or festival secrets.

For staging, keep inputs and output outside the checkout.

- Copy [example.json](example.json) and choose a new ID, a lowercase resource ID,
  three team IDs and ordered UTC times. The schedule covers AP, EU, JP and US.
- Under a source directory create five folders named `base`, `bh`, `wa`, `wb`
  and `wc`. Place original resources in each, preserving their paths within
  that archive. Every folder must contain at least one regular file. Symlinks
  and path hash collisions are rejected.
- Supply a compatible format table as a local file of exactly 256 lowercase
  hexadecimal ASCII characters without a newline. This is the client's lookup
  table for expanding the logical filename into an IV. It is separate from
  event keys. No game data or table is distributed here. The synthetic table
  in the tests exercises the algorithm only.

Choose a new, private output path. Never use a mounted production dataset.
The following commands assume the environment variables point to your inputs
and a destination that does not exist yet.

```sh
python3 festpack.py build "$PLAN" "$SOURCE" "$TABLE" "$OUTPUT"
python3 festpack.py verify "$PLAN" "$SOURCE" "$TABLE" "$OUTPUT"
```

Each build generates fresh random keys and a new content revision. Keep the
original bundle for any reschedule. Verification rebuilds the source archives,
decrypts the staged files, checks Zstandard output against the source bytes,
and compares all region copies, summaries and manifest hashes. File checksums
detect accidental changes. They cannot authenticate untrusted bundles.

## Test handoff

| File beneath the output | Destination |
| --- | --- |
| `datasets/0100c2500fc20000/` | Isolated BCAT dataset root under the title ID. Contains 24 files and the manifest. |
| `private/npln.json` | Private NPLN admin request body. Contains all six keys. Keep mode 0600. |
| `private/npln.sha256` | Private checksum of the admin request including its result key. |
| `schedule.json` | Key-free NPLN schedule for comparison. |
| `pakka.json` | Key-free Pakka Splatfest plan with the same resource ID and revision. |

Mount only `datasets` in an isolated BCAT service. On an isolated Splatoon 3
NPLN instance, validate the private definition with `POST /internal/v1/fests/validate`
before using `PUT /internal/v1/fests`. After this initial import, Pakka can
reschedule the same ID, resource and revision without handling key material.
Never put the private definition in BCAT, issue attachments or chat.

## Compatibility limits

The writer builds little-endian SARC archives, compresses them with Zstandard
and prefixes the AES-128-CBC payload with the compressed byte length. It
uses zero fill to the next block boundary. Logical names use
`<resource>.pack.zs` and `<resource>_<part>.pack.zs` for the other four parts.
The candidate assignments are notice for base, start for bh, and the respective
team keys for wa, wb and wc. NPLN also requires a result key. The five archive
checks do not establish how the game uses that sixth key.

Verify these assumptions in Harbor with complete original content. Check
announcement, team selection, battle, results and return to normal matchmaking
in isolation before considering any public rollout. A successful round trip
or an accepted NPLN request alone cannot establish client compatibility.
