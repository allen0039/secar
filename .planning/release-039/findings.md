# Findings

- GitHub release workflow triggers on `v*` tags and publishes a multi-architecture image plus prerelease.
- Unraid project `secar` runs from `/mnt/user/appdata/compose/secar/docker-compose.yml`.
- The deployment `.env` pins the previous image version and is owned by root with mode 0600.
- The mgbd application data uses volume `mgb-light-data`; PostgreSQL uses `mgb-light-pg-data`.
- Only the `0.3.8` application image is expected on Unraid before this upgrade.
