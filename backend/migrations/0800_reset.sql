-- A firm's administrator can reset the firm's work data (PRD 1.7, POST /v1/settings/reset-data).
-- The owner decided on 29 December 2026 that a reset empties the audit log too: its lines hold
-- review titles and mailbox addresses of the data that is being removed (DECISIONS.md 8.6).
--
-- The program's role still cannot change or delete an audit line. This function is the one way.
-- It runs with the owner's rights, so row-level security does not apply to it: the condition on
-- the firm is the separation. Outside db.WithFirm there is no current firm and it removes nothing.

create function clear_audit_events() returns bigint
  language sql security definer
  set search_path = public, pg_temp
  as $$
    with gone as (delete from audit_events where firm_id = current_firm() returning 1)
    select count(*) from gone
  $$;

revoke all on function clear_audit_events() from public;
grant execute on function clear_audit_events() to luxora_app;
