# Changelog — news

Generated from git history on 2026-09-15. `git log` stays the source
of truth; this file is the readable summary.

## Unreleased

- Fix Switch News `more` wire encoding (`internal/newsformat/format.go`, `internal/newsseed/build.go`, `openpak/prds#801`): nest `more` fields under the button kind key (`more.game`, `more.shop`, `more.browser`) to match qlaunch `sub_bd6fa0` (previously emitted a flat `more.type` map that qlaunch silently skipped, hiding action buttons on hardware), and cap `more.text` at 63 characters to fit qlaunch's 64-UTF-16-unit buffer.
- Switch News gift crates & Splatoon 2 `"BZGN"` builder (`internal/newsformat`, `internal/newsseed`, `internal/s2gift`, `cmd/s2gift`, `openpak/prds#801`): support optional `more.text` button labels and `more.application_arg_b64` binary launch parameters (emitted as MessagePack `bin`, max 16 KiB, for `type: "game"`) across `newsformat`, `newsseed`, and the `newscdn` admin API; add `internal/s2gift` and CLI `/s2gift` to build and inspect Splatoon 2 Delivery Box gift crate payloads (Crusty Sean EXP/Cash/Drink tickets, ability chunks, and promotional gear).
- Super Mario Bros. 35 Special Battle BCAT publisher & weekly auto-rotation (`internal/smb35sp`, `cmd/bcatserve/smb35sp.go`, `openpak/prds#671`): encode, parse, and validate `0100277011f1a000/files/sp_battle_info/master` (`v1.0.2` wire format), serve `BCAT_EVENTS_ADMIN_KEY`-gated `/internal/v1/smb35/special/{status,publish}` (`?dry_run=1`) and `DELETE /internal/v1/smb35/special`, and automatically publish/refresh a rotating 12-preset weekly Special Battle schedule on startup and every 6 hours unless `BCAT_SMB35_AUTO_ROTATE=0`.
- Splatoon 2 read-only schedules API (`cmd/bcatserve/s2schedules.go`, `openpak/prds#613`): serve `GET /api/v1/s2/schedules.json` decoding current and upcoming Regular/Ranked/League VS rotations (`VSSetting_0.byaml`), Salmon Run shifts (`CoopSetting.byaml`), and active Splatfest metadata (`Festival.byaml`) for OpenSplat and companion services.
- Splatoon 2 channel auto-subscription (`channels/lineup.json`, `openpak/prds#613`): include EU (`0100f8f0000a2000`) and JP (`01003c700009c000`) alongside US (`01003bc0000a0000`) in `openpak_splatoon_2`'s `application_ids`.

## v0.5.1 — 2026-12-14

- Handle termination during service restarts. The newscdn process drains its console and optional administration listeners together.

## v0.5.0 — 2026-12-14
- Added generic atomic BCAT dataset writer (`internal/bcatwrite`), Tetris 99 Maximus Cup (`010040600c5ce000`, `event_info_02/event.dat`) encoder/parser/runner (`internal/t99cup`), and Pokémon Scarlet/Violet Tera Raid BCAT pack validator/runner (`internal/svraid`, `0100a3d008c5c000` / `01008f6008c5e000`).
- Added `BCAT_EVENTS_ADMIN_KEY` (falling back to `BCAT_S2_FEST_ADMIN_KEY`) internal endpoints `/internal/v1/t99/cup/{status,publish}` (`?dry_run=1`, `DELETE /internal/v1/t99/cup`) and `/internal/v1/sv/raid/{status,publish}` (`?dry_run=1`, `DELETE /internal/v1/sv/raid`) to `bcatserve`.

## v0.4.0 — 2026-12-14
- Added template-based Splatoon 2 `fesdata/Festival.byaml` generator (`internal/byml`, `internal/s2fest`), hot-reloadable `datasetfiles.Source.Reload()` + `render/nativebcat` mod-time cache invalidation, and `BCAT_S2_FEST_ADMIN_KEY`-gated `bcatserve` internal endpoints (`/internal/v1/s2/festival/{current,dry-run,publish}`).

## v0.3.2 — 2026-11-29
- Raised the article `lifetime_days` cap from `1..30` to `1..3650` (openpak/prds#178) so evergreen OpenPak channel articles do not silently expire after 30 days on consoles and Harbor.

## v0.3.1 — 2026-11-04
- newscdn keeps its state document (served build, revision, history, push results) in Postgres (table `news_state`, small pool) when `NEWS_STATE_DATABASE_URL` is set; a legacy `<data>/state.json` is imported once if the database has none, and kept. builds/ and channels/ stay files (operator content). Tests need `NEWS_TEST_DATABASE_URL` and skip without it (openpak/prds#85).

## v0.3.0 — 2026-11-03
- Per-request logging: one slog line per HTTP request (method, path, status, ms) and per gRPC unary call (method, code, ms) on stderr via internal/httplog. Query strings, headers and bodies are never logged; /healthz and /metrics are skipped. Covers news, newscdn (public and admin) and bcatserve.

## v0.2.6 — 2026-11-02

- The image also ships `/bcatserve`, `/newscdn` (with `cjpeg`) and `/bcat-public.pem`, so the `openpak-bcat` and `openpak-news-experiment` containers run from it. Default entrypoint unchanged.

## v0.2.5 — 2026-11-02

- Release from main; replaces the hand-built production image.

## v0.2.3 — 2026-10-03

- The decoded copies now include each live article's summary (`<topic>/<id>/summary.plain`, served at `/openpak/v1/local/<topic>/news/<id>/summary`): the firmware's channel page downloads one per tile.

## v0.2.2 — 2026-10-03

- Decoded copies for clients without the News key (an emulator answering the firmware's News downloads itself): the signers (`sign-seed.sh`, the admin publisher) leave `catalog.plain` and each live channel's `detail.plain`, `icon.plain`, `archives.plain` beside the containers, and `newscdn` serves them at `/openpak/v1/local/catalog` and `/openpak/v1/local/<topic>/{detail,icon,archives}`. Optional: a tree without them serves no such route. Containers and console routes are unchanged.

## v0.2.1 — 2026-10-03

- Articles without an essential pickup window no longer carry `essential_pickup`. Since v0.2.0 they carried `{pickup_limit: 0, priority_after}`, which qlaunch 22.5.0's handler (0x090867c0) rejects; its article parsers then stop before `subject`, so tiles and article pages showed images and no text. Found on the firmware HOME menu running in the emulator; the same code runs on a console. Every article is rebuilt (and marked overwrite) at the next publish.

## v0.2.0 — 2026-09-23

- Native News admin API (`newscdn -data`, `docs/admin-api.md`; not deployed):
  - channel and article CRUD over a writable `/data` source (the channels/ format), with image uploads for channel icons and article banners
  - `POST /publish` builds with `internal/newsseed`, signs and verifies every container in-process against the committed console key, and swaps the served tree atomically; `POST /rollback`, `GET /status`, last N builds kept
  - overwrite continuity across publishes and rollbacks (baseline = newest build's manifest)
  - pushes `{topic_id, revision}` to nx-baas for changed topics (failures logged, not fatal)
  - article `published_at` (stamped at first publish), `priority`, `pickup_days`, `essential_pickup`; channel icon upload
  - `cmd/newsseed` build logic moved to `internal/newsseed` (byte-identical output); the image is Alpine + cjpeg
- Native News, from the 22.5.0 firmware audit (not deployed, untested on hardware):
  - bcat-list per topic (`/api/nx/v1/list/<topic>`), signed like every other container, in the parser's key order; entries link each article container with its exact size
  - list `overwrite` on content change, retirement and unretirement; `service_status: "expired"` for removed channels
  - auto-subscription topic arrays (`/api/nx/v1/titles/<tid>/topics`) from channel `application_ids`; `/api/nx/v2/latest_news/<n>` answers with the newest summary
  - strong ETags, 304 and Range/If-Range on every News response; the list, titles and latest_news routes never fall back to nx-baas
  - priority 100 (qlaunch lists 50 < priority < 1000), nested `essential_pickup`, article `more` links, channel `shop_query`; `latest_news_urls` dropped
  - probe v0.22 subscribes with status 2 (1 means unsubscribed) using the bare topic id
  - docs: `provenance.md`, reception path, corrected freshness-gating and archive-route claims

- Native News, 2026-09-16 hardware run: seed expanded to 33 articles with real screenshots,
  plaintext article payloads and native v1 archive/article routes in `newsexperiment`,
  news-probe v0.21 (subscription and reception over IPC), `news-list-no-dauth` edge-token patch
- ci: tests on self-hosted runners, fixed-port integration tests serialized, registry auth
  scoped to release steps
- release: job-scoped registry auth file [fce777c]
- release: build on the self-hosted runner with podman; private-repo minutes are metered [c3c596f]
- Native News: containers, the CDN fixture, patch tooling and the hardware notes [b067f92]


## v0.1.0 — 2026-09-07

- Ship a container image on tag: rootless-ready Dockerfile + ghcr release workflow [4ba1611]
- news: apply NB-00 review — console surfaces NO-GO, emulator delivery is the Switch channel [c09b998]
- news: platform-neutral news service + Switch BCAT renderer (PRD NB-00..NB-08) [df0ae6a]

