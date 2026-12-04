# Progress

- Updated version references in `config.go`, `Dockerfile`, `compose.yaml`, `.env.example`, and `README.md` to `0.3.12`.
- Wrote release notes for the settings page redesign.
- Committed `625e333`, pushed `main`, and pushed annotated tag `v0.3.12`.
- GitHub release run `47401588153` succeeded for tests, multi-architecture image, and prerelease.
- Verified `linux/amd64` and `linux/arm64` manifests for `ghcr.io/allen0039/secar:0.3.12`.
- Backed up Unraid to `mgb-light-20261204T185719Z.tar.gz`; checksum OK, master.key nonempty, migration `018`.
- Upgraded the Unraid Compose project `secar`; `/healthz` reports `status=ok`, `version=0.3.12`.
- Served `app.js`, `app.css`, `index.html`, `proxy.ts`, and `proxy.css` SHA256 values match the release commit; settings jumpbar and section anchors present.
- Removed the old `0.3.11` image and staging tree, deleted stale backup bundles and `.bak` configs, and left no dangling images.
