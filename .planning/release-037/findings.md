# Findings

- main has existing UI commit d1e3180 ahead of origin; include it in the requested update.
- Pending image preview changes touch three console files.
- Unraid runs healthy application 0.3.6 and postgres:17-alpine in Compose project secar.
- Deployment directory: /mnt/user/appdata/compose/secar; .env symlinks to /mnt/user/appdata/secar/.env.
- PostgreSQL has a 256 MiB hard limit; application has no hard limit. Preserve settings.
