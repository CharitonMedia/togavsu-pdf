ALTER TABLE workspace_documents
  ADD COLUMN recovery_file_id TEXT,
  ADD COLUMN recovery_version_id TEXT,
  ADD COLUMN recovery_claim TEXT;

CREATE INDEX workspace_documents_recovery_idx
  ON workspace_documents (user_id, recovery_file_id, recovery_version_id)
  WHERE recovery_file_id IS NOT NULL;
