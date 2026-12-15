BEGIN;
DROP INDEX transactions_incomplete;
ALTER TABLE transactions DROP COLUMN "completed";
COMMIT;
