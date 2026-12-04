# Findings

- Unraid measurements: listing returned in 5.1–5.9 seconds on v0.3.5. The global asset aggregate alone took about 2 seconds, independent of the selected source.
- Keep the existing database memory settings and deployment topology unchanged.
- Preserve the existing combined API response for external callers; add a lightweight page-only option and a separate summary endpoint for the console.
- The dashboard's latest collection cards only need page data.
- Production `EXPLAIN ANALYZE` showed the previous per-post `OR` join scanned all 165,924 resources: ~290 ms in one sample. An equivalent indexed union took ~1.4 ms in the same sample, so 12 cards can multiply this avoidable cost.
- On five recent production posts, a read-only comparison of old and new resource ID sets showed zero missing and zero extra IDs; the full new query took ~0.7 ms for one sampled post.
