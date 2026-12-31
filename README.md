# News Server

OpenPak's News Server.

| | |
| --- | --- |
| Network | All OpenPak networks (platform-neutral); Switch emulator BCAT delivery |
| Role | News service: articles targeted by platform, title, region and language, plus per-title BCAT datasets for emulators |
| Depends on | PostgreSQL; [`nx-baas`](https://github.com/openpak/nx-baas) (optional push target) |
| Used by | OpenPak website, apps and title servers (read API) |
| Image | `ghcr.io/openpak/news` |
| Licence | AGPL-3.0-only |

## What it serves

| Endpoint | What |
| --- | --- |
| `news.v1.News` gRPC (operators only) | Authoring: articles, images, datasets |
| `GET /v1/articles` | Read API for the website, apps and title servers |
| `GET /api/emulator/v1/bcat/...` | Per-title Switch BCAT delivery manifests and dataset files for emulators and recomps (aliases Splatoon 2 US `01003bc0000a0000` and JP `01003c700009c000` onto the shared `0100f8f0000a2000` dataset) |
| `GET /images/<key>` | Article images referenced by the read API |
| Internal admin API (`newscdn -data`) | Website dashboard publishing, internal network only |

## Run

```sh
cp example.env .env  # fill in; never commit real values
go run ./cmd/news
```

## Docs

- [Protocol](docs/protocol.md)
- [Deploy](docs/deploy.md)
- [Admin API](docs/admin-api.md)
- [Emulator BCAT delivery](docs/emulator-bcat-delivery.md)
- [Native game BCAT](docs/native-game-bcat.md)
- [Native News article delivery](docs/native-news-article-delivery.md)
- [Native News authoring guide](docs/native-news-authoring-guide.md)
- [Native News catch-all](docs/native-news-catchall.md)
- [Native News container](docs/native-news-container.md)
- [Native News local format](docs/native-news-local-format.md)
- [Native News probe 01](docs/native-news-probe-01.md)
- [Native News reopen](docs/native-news-reopen.md)
- [NX BCAT split](docs/nx-bcat-split.md)
- [NB-00 spike](docs/spike-nb00.md)
- [NB-00 spike review](docs/spike-nb00-review.md)

PRDs: openpak/prds (private)

## Local testing and contributing

Run the clean-checkout check without owner credentials or production access:

```sh
GOWORK=off go vet ./... && GOWORK=off go test -race ./...
```

Use `example.env` and a throwaway local PostgreSQL for local runs.

- **Quickstart & starter tasks:** [Repository quickstarts](https://docs.openpak.org/contributors/quickstarts/) · [Contributor backlog](https://docs.openpak.org/contributors/backlog/) · [Ports](https://docs.openpak.org/contributors/ports/)
- **Owner & triage:** `core` team · [Issues](https://github.com/openpak/news/issues) · [CONTRIBUTING.md](https://github.com/openpak/.github/blob/main/CONTRIBUTING.md) · [SECURITY.md](https://github.com/openpak/.github/blob/main/SECURITY.md)

## Licence

AGPL-3.0-only. See [LICENSE](LICENSE).

## Live event dataset publishers (`bcatserve`)

`bcatserve` exposes optional internal event publishers (authenticated via `X-Internal-Key` using `BCAT_EVENTS_ADMIN_KEY`, or falling back to `BCAT_S2_FEST_ADMIN_KEY`; `404` when unset):
- Splatoon 2 Splatfests (`/internal/v1/s2/festival/{current,dry-run,publish}`, requires `BCAT_S2_FEST_ADMIN_KEY`)
- Tetris 99 Maximus Cups (`/internal/v1/t99/cup/{status,publish}` with `?dry_run=1`, `DELETE /internal/v1/t99/cup`)
- Super Mario Bros. 35 Special Battles (`/internal/v1/smb35/special/{status,publish}` with `?dry_run=1`, `DELETE /internal/v1/smb35/special`; auto-rotates weekly across 12 curated presets unless `BCAT_SMB35_AUTO_ROTATE=0`)
- Pokémon Scarlet & Violet Tera Raid Battle Events (`/internal/v1/sv/raid/{status,publish}` with `?dry_run=1`, `DELETE /internal/v1/sv/raid`, optional `BCAT_SV_PACKS_DIR`)

See [native game BCAT](docs/native-game-bcat.md) and [deploy guide](docs/deploy.md) for payload contracts, dataset permissions, and container user details.

## Container user

The optional News CDN container runs as UID and GID 65532. Grant access to any mounted content using the corresponding host mapping.

## Offline event tooling

[Stage a Splatoon 3 festival](tools/s3fest/README.md) from original source
folders and verify the four regional datasets before isolated testing.
The tool runs separately from the service and never publishes an event.
