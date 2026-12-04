# Progress

- Started tracing the list and summary code paths.
- Identified filter, pagination, manual refresh, import/cleanup, and scheduled collection refresh paths.
- Split lightweight page requests from global summaries, kept prior cards visible during loading, and replaced the per-card full resource scan with indexed lookups.
- Added regression coverage for shared resource de-duplication and the split API; checked formatting, JavaScript syntax, and patch whitespace. Per the user's standing instruction, did not run local tests or build.
- Compared old and indexed SQL on five live posts in a read-only transaction; results matched.
