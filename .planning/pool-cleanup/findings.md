# Findings

- The resource pool displays the `sehuatang` and `agaghhh` sources.
- Resource links are globally deduplicated and can be shared across posts.
- Delivery history requires the referenced resource to exist.
- Legacy CSV import reports only record exceptional rows, so they cannot establish batch ownership.
- v0.3.4 changes UI confirmation only. Keep the existing migration and volumes, and run tests/build only in GitHub Actions.
