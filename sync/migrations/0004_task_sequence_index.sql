-- Deleting a change checks the sync_tasks foreign key on sequence. Without an
-- index each check scans every task row, which slows compaction and account
-- deletion as the database grows.
CREATE INDEX sync_tasks_sequence ON sync_tasks (sequence);
