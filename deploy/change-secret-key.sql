-- Forgets everything that was encrypted with the old LUXORA_SECRET_KEY.
-- Read "When the secret key must change" in deploy/README.md first.
begin;
update firms set ai_key_encrypted = null where ai_key_encrypted is not null;
update integrations set credentials_encrypted = null, updated_at = now(),
  status = case when status = 'connected' then 'needs_reconnecting' else status end,
  status_note = case when status = 'connected' then 'The installation''s secret key was changed. Reconnect to resume.' else status_note end
where credentials_encrypted is not null;
commit;
