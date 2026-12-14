-- Section budgets: each section's relative share of an edition (0 = only leftovers).
ALTER TABLE sections ADD COLUMN share REAL NOT NULL DEFAULT 1;
