# Findings

- HEAD bb60d06 is already tagged v0.3.11 and matches origin/main.
- Pending work is the settings/proxy redesign across `web/console`, `web/settings`, and `web/console_test.go`.
- Only frontend files and tests change; no database migration or API contract change.
- Unraid runs healthy `ghcr.io/allen0039/secar:0.3.11` in Compose project `secar`; PostgreSQL stays on `postgres:17-alpine`.
- Deployment directory: `/mnt/user/appdata/compose/secar`; `.env` and `compose.yaml` live there.
- Existing backup `mgb-light-20261204T133817Z.tar.gz` is present.
