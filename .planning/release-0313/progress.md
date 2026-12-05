# Progress

- Fast-forwarded `feat/network-connectivity-test` into `main`.
- Updated version references in `config.go`, `Dockerfile`, `compose.yaml`, `.env.example`, and `README.md` to `0.3.13`.
- Wrote release notes for the network connectivity test.
- Committed `42e88cb`, pushed `main`, and pushed annotated tag `v0.3.13`.
- GitHub release run `47470935066` succeeded for tests, multi-architecture image, and prerelease.
- Verified `linux/amd64` and `linux/arm64` manifests for `ghcr.io/allen0039/secar:0.3.13`.
- Backed up Unraid to `mgb-light-20261205T030801Z.tar.gz`; checksum OK and master.key nonempty.
- Upgraded the Unraid Compose project `secar`; `/healthz` reports `status=ok`, `version=0.3.13`.
- Served `app.js`, `app.css`, `index.html`, `proxy.ts`, and `proxy.css` SHA256 values match the release commit.
- Probed the new API: `github` returned `ok` HTTP 200 via proxy in 681ms; unknown target returned 400.
- Removed the old `0.3.12` image, superseded backup, `.bak` configs, and staging tree; no dangling images.
