# Findings

- `feat/network-connectivity-test` (a145908) fast-forwarded into main; cloud CI run 47470490755 passed.
- The feature adds server-side probe catalog/handlers plus console and proxy-page dialogs; no DB migration.
- Unraid runs healthy `ghcr.io/allen0039/secar:0.3.12` in Compose project `secar`; PostgreSQL stays on `postgres:17-alpine`.
- Deployment directory: `/mnt/user/appdata/compose/secar`.
- Upgrade backup: `mgb-light-20261205T030801Z.tar.gz` (checksum OK, master.key 45 bytes).
