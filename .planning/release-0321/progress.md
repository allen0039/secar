# Progress

- Fast-forwarded local `main` to `origin/main` at `240b064`; confirmed dingyue is merged.
- Updated version references in `config.go`, `Dockerfile`, `compose.yaml`, and `README.md` to `0.3.21`.
- Wrote release notes for Emby monitoring, subscription v2, and upgrade cleanup.
- Committed `f9b74f9`, pushed `main`, and pushed annotated tag `v0.3.21`.
- GitHub release run `47546306436` succeeded for tests, multi-architecture image, and prerelease.
- Verified `linux/amd64` and `linux/arm64` manifests for `ghcr.io/allen0039/secar:0.3.21`; image revision is `f9b74f9`.
- Backed up Unraid to `mgb-light-20261205T171116Z.tar.gz`; checksum OK and master.key nonempty.
- Upgraded the Unraid Compose project `secar`; internal health reports `status=ok`, `version=0.3.21`.
- `mgbd doctor` reports migration `022_upgrade_cleanup_path_token` and 0 failures.
- Removed the old `0.3.20` image, superseded backup, `.bak` configs, staging tree, and stale `/tmp/secar_resp`; no dangling images.
