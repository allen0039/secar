# Findings

- GitHub release workflow triggers on `v*` tags and publishes a multi-architecture image plus prerelease.
- Unraid project `secar` runs from `/mnt/user/appdata/compose/secar/docker-compose.yml`.
- The deployment `.env` is a symlink to `/mnt/user/appdata/secar/.env` and pins `0.3.7`.
- The mgbd application data uses volume `mgb-light-data`; PostgreSQL uses `mgb-light-pg-data`.
- Only the `0.3.7` application image is currently present on Unraid.
- Backups were verified before upgrade and then deleted at the user's request; none are retained.
