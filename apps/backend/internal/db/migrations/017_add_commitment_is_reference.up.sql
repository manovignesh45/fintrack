-- A reference-only commitment (DTH, mobile recharge, EB bill) has no meaningful
-- due date and is never paid through the app. It only counts in the monthly
-- total. due_day keeps its stored value so switching back restores it.
ALTER TABLE commitments ADD COLUMN IF NOT EXISTS is_reference BOOLEAN NOT NULL DEFAULT FALSE;
