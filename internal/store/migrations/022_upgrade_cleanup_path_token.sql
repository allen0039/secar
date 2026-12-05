-- Persist the delivery-specific path identity for an upgrade. Verification
-- requires this token to be present in the delivered version folder, so a
-- same-tier residue at the bare tier folder can never be accepted. Rows created
-- before this column keep an empty token and safely wait instead of cleaning.
ALTER TABLE upgrade_cleanups
    ADD COLUMN IF NOT EXISTS new_path_token TEXT NOT NULL DEFAULT '';
