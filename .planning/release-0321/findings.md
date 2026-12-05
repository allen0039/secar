# Findings

- `origin/main` and `origin/allen0039/dingyue` both point at 240b064; dingyue is fully merged.
- v0.3.20 tag points at 1650750; 19 commits follow it.
- Feature set: Emby monitoring foundation, unified subscription engine v2, Emby upgrade/cleanup loop.
- Migrations 019_emby_monitoring, 020_subscriptions_v2, 021_upgrade_cleanup, 022_upgrade_cleanup_path_token are included.
- No database rollback script; backup is required before upgrade.
