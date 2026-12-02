-- The exact build that answered (Ollama digest, served model id). NULL when unknown, older answers included,
-- so counting distinct versions ignores them.
ALTER TABLE runs ADD COLUMN model_version text;
