ALTER TABLE transactions ADD "completed" BOOLEAN NOT NULL DEFAULT FALSE;
UPDATE transactions SET "completed" = TRUE WHERE EXISTS (
  SELECT 1 FROM transaction_receipts r WHERE r."transaction" = transactions."id"
);
CREATE INDEX transactions_incomplete ON transactions ("created") WHERE "completed" IS FALSE;
