-- The execution ledger learns to say "someone is doing this now", and a review item learns
-- to say "this is already waiting".

alter table action_executions drop constraint action_executions_execution_status_check;
alter table action_executions add constraint action_executions_execution_status_check
  check (execution_status in ('pending', 'running', 'succeeded', 'failed'));
alter table action_executions add column started_at timestamptz;
alter table action_executions add column attempts integer not null default 0;

-- The same problem found again tomorrow must not queue a second item while the first waits.
alter table review_items add column dedupe_key text;
create unique index review_items_one_pending on review_items (firm_id, dedupe_key)
  where status = 'pending' and dedupe_key is not null;
