# Progress

- Split the downloads view into delivery history and added a dedicated task center with a log drawer.
- Updated version references to `0.3.9` and wrote release notes.
- Committed `7f6e388`, pushed `main`, and pushed annotated tag `v0.3.9`.
- GitHub release run `47317036277` succeeded for tests, multi-architecture image, and prerelease.
- Verified amd64 and arm64 image manifests for `ghcr.io/allen0039/secar:0.3.9`.
- Upgraded the Unraid Compose project `secar`; `/healthz` reports `status=ok`, `version=0.3.9`, and migration `017_task_logs`.
- Served `app.js`, `app.css`, and the console homepage SHA256 values match the release commit; task center and delivery history are present.
- Preserved `mgb-light-data` and `mgb-light-pg-data`; the application container remains read-only with a writable `/data` volume.
- Removed the old `0.3.8` image, empty staging files, and local test images; only the `0.3.9` application image remains.
