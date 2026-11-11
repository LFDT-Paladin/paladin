BEGIN;

-- A transaction is complete once this node holds its receipt. Receipts are never removed, so a completed transaction
-- stays completed.
ALTER TABLE transactions ADD "completed" BOOLEAN NOT NULL DEFAULT FALSE;

UPDATE transactions SET "completed" = TRUE WHERE EXISTS (
  SELECT 1 FROM transaction_receipts r WHERE r."transaction" = transactions."id"
);

-- Polling for incomplete transactions reads only this index, however many completed transactions the node holds.
CREATE INDEX transactions_incomplete ON transactions ("created") WHERE "completed" IS FALSE;

COMMIT;
