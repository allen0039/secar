# Findings

- The console already lists tasks and polls a task API; reuse those entry points and the existing theme.
- Keep the two-container deployment and avoid adding a log service.
- Capture existing progress callbacks in the task manager. Archive only a bounded timeline and metadata in PostgreSQL when a task finishes; restore summaries on startup and fetch archived logs on demand.
- Hide successful no-op scheduler checks from history. Add row counts during the CSV analysis pass, where a total is not yet known.
