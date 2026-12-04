# Progress

- Inspected the collection API, CSV importer, schema, and console.
- Implemented source, batch, and whole-pool cleanup in a background task, with confirmation and transactional deletes.
- Added ownership for newly imported CSV and exchange data and started the dedicated PostgreSQL test service.
- All Go tests, focused race tests, and the JavaScript syntax check passed. Removed the test container.
- Published v0.3.3 and its amd64/arm64 image. Backed up and upgraded Unraid, verified migration 016 and the console control, and removed the old image and staging files.
