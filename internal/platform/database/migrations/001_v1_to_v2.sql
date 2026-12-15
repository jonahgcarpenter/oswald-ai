ALTER TABLE messages DROP COLUMN reasoning_content;
ALTER TABLE messages DROP COLUMN reasoning_details;
ALTER TABLE messages DROP COLUMN codex_reasoning_items;
ALTER TABLE messages DROP COLUMN codex_message_items;
ALTER TABLE messages ADD COLUMN agent_stop_reason TEXT;

ALTER TABLE session_model_usage ADD COLUMN usage_reported_calls INTEGER NOT NULL DEFAULT 0;
ALTER TABLE session_model_usage ADD COLUMN usage_complete_calls INTEGER NOT NULL DEFAULT 0;
