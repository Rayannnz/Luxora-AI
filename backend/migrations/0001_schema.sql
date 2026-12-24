-- The first schema: every table in PRD section 10, plus what the web app's screens need.
--
-- Firm separation (PRD FR-13) is enforced here, in the database:
--   * The application connects as luxora_app. That role owns nothing, so row-level security
--     always applies to it. The program refuses to start as any other kind of role.
--   * Every table with a firm_id column lets luxora_app see and write only the rows of the firm
--     named in the transaction setting app.firm_id. With no firm set, it sees nothing.
--   * A reference from one firm table to another carries firm_id, so a row can never point at
--     another firm's row.
-- A later migration that adds a firm table must call: select secure_firm_table('table_name');

do $$
begin
  if not exists (select from pg_roles where rolname = 'luxora_app') then
    create role luxora_app login;
  end if;
end $$;

create function current_firm() returns uuid
  language sql stable
  as $$ select nullif(current_setting('app.firm_id', true), '')::uuid $$;

create table firms (
  id uuid primary key default gen_random_uuid(),
  name text not null,
  timezone text not null default 'America/New_York',
  opens_at time not null default '09:00',
  closes_at time not null default '19:00',
  working_days text[] not null default '{mon,tue,wed,thu,fri}',
  sign_off_line text not null default '',
  footer text not null default '',
  follow_up_task_rule text not null default '',
  attorney_roles text[] not null default '{}',
  custom_field_names jsonb not null default '{}',
  ai_provider text not null default 'local' check (ai_provider in ('local', 'bedrock', 'openai')),
  ai_endpoint text not null default '',
  ai_model text not null default '',
  ai_key_encrypted bytea,
  ai_timeout_seconds integer not null default 120 check (ai_timeout_seconds between 5 and 600),
  ai_context_tokens integer not null default 16384 check (ai_context_tokens between 1024 and 1000000),
  ai_concurrent_jobs integer not null default 1 check (ai_concurrent_jobs between 1 and 32),
  ai_evaluated_at timestamptz,
  ai_evaluation_passed boolean,
  gmail_poll_seconds integer not null default 60 check (gmail_poll_seconds between 30 and 3600),
  -- The firm-local date of the last daily follow-up run that was started.
  last_daily_run_on date,
  created_at timestamptz not null default now(),
  check (closes_at > opens_at)
);

create table users (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  email text not null,
  name text not null default '',
  role text not null check (role in ('administrator', 'staff')),
  google_subject text,
  last_sign_in_at timestamptz,
  created_at timestamptz not null default now(),
  unique (firm_id, id)
);
-- ponytail: one firm per email address. Add a firm chooser if a person ever works at two firms.
create unique index users_email_key on users (lower(email));

create table sessions (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  user_id uuid not null,
  -- Only a hash of the session token is stored.
  token_hash bytea not null unique,
  created_at timestamptz not null default now(),
  last_seen_at timestamptz not null default now(),
  expires_at timestamptz not null,
  foreign key (firm_id, user_id) references users (firm_id, id) on delete cascade
);

-- One row per Gmail mailbox, and one for Clio.
create table integrations (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  provider text not null check (provider in ('gmail', 'clio')),
  name text not null,
  account_reference text,
  status text not null default 'not_connected'
    check (status in ('connected', 'needs_reconnecting', 'not_connected')),
  status_note text not null default '',
  scopes text[] not null default '{}',
  credentials_encrypted bytea,
  -- For Gmail, the last history position read.
  sync_position text,
  -- True for the mailbox that follow-up reminders are sent from.
  sends_reminders boolean not null default false,
  region text not null default 'us',
  last_successful_sync_at timestamptz,
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now(),
  unique (firm_id, id)
);

create table gmail_labels (
  firm_id uuid not null references firms (id) on delete cascade,
  integration_id uuid not null,
  label_name text not null check (label_name in ('Task Draft (Clio)', 'Email Replies')),
  label_id text,
  found boolean not null default false,
  checked_at timestamptz,
  primary key (integration_id, label_name),
  foreign key (firm_id, integration_id) references integrations (firm_id, id) on delete cascade
);

create table matters (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  provider_matter_id text not null,
  display_reference text not null default '',
  description text not null default '',
  status text not null default '',
  etag text,
  provider_updated_at timestamptz,
  last_synced_at timestamptz not null default now(),
  unique (firm_id, provider_matter_id),
  unique (firm_id, id)
);

-- PRD section 10 calls this task_custom_fields. Discovery found the fields are on the matter.
create table matter_custom_fields (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  matter_id uuid not null,
  field_id text not null,
  field_name text not null,
  field_value text not null default '',
  last_synced_at timestamptz not null default now(),
  unique (matter_id, field_id),
  foreign key (firm_id, matter_id) references matters (firm_id, id) on delete cascade
);

create table matter_contacts (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  matter_id uuid not null,
  provider_contact_id text not null,
  name text not null default '',
  role text not null default '',
  is_client boolean not null default false,
  email text not null default '',
  phone text not null default '',
  last_synced_at timestamptz not null default now(),
  unique (matter_id, provider_contact_id, role),
  foreign key (firm_id, matter_id) references matters (firm_id, id) on delete cascade
);

create table clio_tasks (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  provider_task_id text not null,
  matter_id uuid,
  name text not null,
  description text not null default '',
  due_date date,
  complete boolean not null default false,
  provider_status text not null default '',
  priority text not null default '',
  assignee_reference text not null default '',
  assignee_name text not null default '',
  due_status text not null
    check (due_status in ('due_today', 'overdue', 'upcoming', 'completed', 'inactive', 'needs_review')),
  etag text,
  provider_updated_at timestamptz,
  last_synced_at timestamptz not null default now(),
  unique (firm_id, provider_task_id),
  unique (firm_id, id),
  foreign key (firm_id, matter_id) references matters (firm_id, id)
);
create index clio_tasks_due on clio_tasks (firm_id, due_status);

-- No message body is stored here. Bodies are read from Gmail when they are needed.
create table email_messages (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  integration_id uuid not null,
  provider_message_id text not null,
  provider_thread_id text not null,
  sender text not null default '',
  subject text not null default '',
  received_at timestamptz not null,
  processing_status text not null default 'new'
    check (processing_status in ('new', 'queued', 'processed', 'skipped', 'needs_review', 'failed')),
  created_at timestamptz not null default now(),
  unique (integration_id, provider_message_id),
  unique (firm_id, id),
  foreign key (firm_id, integration_id) references integrations (firm_id, id) on delete cascade
);
create index email_messages_status on email_messages (firm_id, processing_status);

create table email_task_matches (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  email_message_id uuid not null,
  clio_task_id uuid,
  matter_id uuid,
  match_method text not null,
  confidence numeric(4, 3) not null check (confidence between 0 and 1),
  evidence jsonb not null default '[]',
  review_status text not null default 'pending',
  created_at timestamptz not null default now(),
  foreign key (firm_id, email_message_id) references email_messages (firm_id, id) on delete cascade,
  foreign key (firm_id, clio_task_id) references clio_tasks (firm_id, id),
  foreign key (firm_id, matter_id) references matters (firm_id, id)
);

create table instruction_versions (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  version integer not null,
  body text not null,
  created_by uuid,
  created_by_name text not null default '',
  active boolean not null default false,
  created_at timestamptz not null default now(),
  unique (firm_id, version)
);
create unique index instruction_versions_one_active on instruction_versions (firm_id) where active;

-- One row per firm per day. The report column is the daily report the web app shows.
create table daily_runs (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  run_date date not null,
  status text not null default 'running' check (status in ('running', 'completed', 'failed')),
  started_at timestamptz not null default now(),
  finished_at timestamptz,
  report jsonb not null default '{}',
  unique (firm_id, run_date)
);

-- Everything that waits for a person: PRD's ai_recommendations plus the items the system
-- could not handle. The web app shows the number as R-<number>.
create table review_items (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  number bigint generated always as identity unique,
  kind text not null check (kind in ('clio_change', 'draft_check', 'unclear_match', 'manual')),
  status text not null default 'pending'
    check (status in ('pending', 'approved', 'rejected', 'matched', 'reviewed', 'superseded')),
  title text not null,
  reason text not null,
  matter_id uuid,
  clio_task_id uuid,
  email_message_id uuid,
  integration_id uuid,
  provider_thread_id text,
  person text,
  due_status text
    check (due_status is null or due_status in ('due_today', 'overdue', 'upcoming', 'completed', 'inactive', 'needs_review')),
  gmail_label text check (gmail_label is null or gmail_label in ('Task Draft (Clio)', 'Email Replies')),
  confidence numeric(4, 3) check (confidence is null or confidence between 0 and 1),
  instruction_version integer,
  model_identifier text,
  -- Evidence, a snapshot of the relevant Clio fields, candidate matches, the draft text, the
  -- proposed change. Never credentials.
  payload jsonb not null default '{}',
  created_at timestamptz not null default now(),
  decided_at timestamptz,
  decided_by uuid,
  unique (firm_id, id),
  foreign key (firm_id, matter_id) references matters (firm_id, id),
  foreign key (firm_id, clio_task_id) references clio_tasks (firm_id, id),
  foreign key (firm_id, email_message_id) references email_messages (firm_id, id),
  foreign key (firm_id, integration_id) references integrations (firm_id, id)
);
create index review_items_queue on review_items (firm_id, status, created_at desc);

create table approvals (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  review_item_id uuid not null,
  reviewer_id uuid not null,
  decision text not null check (decision in ('approve', 'reject', 'match', 'no_match', 'reviewed')),
  edited_response text,
  candidate_id text,
  reviewed_at timestamptz not null default now(),
  unique (firm_id, id),
  foreign key (firm_id, review_item_id) references review_items (firm_id, id) on delete cascade,
  foreign key (firm_id, reviewer_id) references users (firm_id, id)
);

-- The execution ledger. The unique idempotency key is what makes "no action is done twice" true.
create table action_executions (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  approval_id uuid,
  review_item_id uuid,
  action_type text not null,
  target_provider text not null,
  target_record_id text,
  idempotency_key text not null,
  execution_status text not null default 'pending'
    check (execution_status in ('pending', 'succeeded', 'failed')),
  provider_response_reference text,
  gmail_label_name text,
  gmail_label_id text,
  error text,
  created_at timestamptz not null default now(),
  executed_at timestamptz,
  unique (firm_id, idempotency_key),
  foreign key (firm_id, approval_id) references approvals (firm_id, id),
  foreign key (firm_id, review_item_id) references review_items (firm_id, id)
);

create table reminder_events (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  clio_task_id uuid,
  matter_id uuid,
  provider_thread_id text,
  recipient_reference text not null default '',
  -- A draft is not a reminder: only reminder_sent counts toward the three reminder days.
  event_type text not null check (event_type in (
    'original_request', 'reminder_drafted', 'reminder_sent', 'response_received',
    'staff_engagement', 'call_task_proposed', 'call_task_created')),
  event_date date not null,
  provider_message_id text,
  created_at timestamptz not null default now(),
  foreign key (firm_id, clio_task_id) references clio_tasks (firm_id, id),
  foreign key (firm_id, matter_id) references matters (firm_id, id)
);
-- At most one reminder draft per thread per day (PRD section 6A, step 8).
create unique index reminder_events_one_draft_per_day
  on reminder_events (firm_id, provider_thread_id, event_date)
  where event_type = 'reminder_drafted';

-- Append-only: luxora_app may insert and read, never change or delete.
create table audit_events (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  actor_type text not null check (actor_type in ('user', 'system')),
  actor_id uuid,
  actor_name text not null default 'System',
  event_type text not null,
  resource_type text not null default '',
  resource_id text not null default '',
  -- A short sentence for the audit log screen. No email text, no tokens, no keys.
  summary text not null default '',
  metadata_redacted jsonb not null default '{}',
  created_at timestamptz not null default now()
);
create index audit_events_time on audit_events (firm_id, created_at desc);

create table ai_calls (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  purpose text not null,
  provider text not null,
  model text not null,
  prompt_tokens integer,
  completion_tokens integer,
  latency_ms integer,
  outcome text not null
    check (outcome in ('ok', 'invalid_output', 'refused', 'truncated', 'error', 'timeout')),
  attempt integer not null default 1,
  review_item_id uuid,
  created_at timestamptz not null default now()
);

-- The per-firm limit on AI jobs running at once (PRD FR-14). A job takes a free slot or waits.
create table ai_leases (
  firm_id uuid not null references firms (id) on delete cascade,
  slot integer not null,
  holder text not null,
  expires_at timestamptz not null,
  primary key (firm_id, slot)
);

-- Row-level security.

create function secure_firm_table(target regclass) returns void
  language plpgsql
  as $$
begin
  execute format('alter table %s enable row level security', target);
  execute format(
    'create policy firm_isolation on %s using (firm_id = current_firm()) with check (firm_id = current_firm())',
    target);
  execute format('grant select, insert, update, delete on %s to luxora_app', target);
end $$;

do $$
declare
  t text;
begin
  for t in
    select table_name from information_schema.columns
    where table_schema = 'public' and column_name = 'firm_id'
  loop
    perform secure_firm_table(t::regclass);
  end loop;
end $$;

alter table firms enable row level security;
create policy firm_isolation on firms using (id = current_firm()) with check (id = current_firm());
grant select, update on firms to luxora_app;

revoke update, delete on audit_events from luxora_app;

-- The few lookups that must happen before a firm is known. They run with the owner's rights
-- and return only what the caller needs.

create function system_firms()
  returns table (
    id uuid, timezone text, opens_at time, closes_at time, working_days text[],
    gmail_poll_seconds integer, last_daily_run_on date)
  language sql stable security definer
  set search_path = public, pg_temp
  as $$
    select id, timezone, opens_at, closes_at, working_days, gmail_poll_seconds, last_daily_run_on
    from firms
  $$;

create function auth_find_user(p_email text)
  returns table (id uuid, firm_id uuid, email text, name text, role text)
  language sql stable security definer
  set search_path = public, pg_temp
  as $$
    select id, firm_id, email, name, role from users where lower(email) = lower(p_email)
  $$;

create function auth_find_session(p_token_hash bytea)
  returns table (session_id uuid, user_id uuid, firm_id uuid, email text, name text, role text, expires_at timestamptz)
  language sql stable security definer
  set search_path = public, pg_temp
  as $$
    select s.id, u.id, u.firm_id, u.email, u.name, u.role, s.expires_at
    from sessions s join users u on u.id = s.user_id and u.firm_id = s.firm_id
    where s.token_hash = p_token_hash and s.expires_at > now()
  $$;

revoke all on function system_firms() from public;
revoke all on function auth_find_user(text) from public;
revoke all on function auth_find_session(bytea) from public;
grant execute on function system_firms() to luxora_app;
grant execute on function auth_find_user(text) to luxora_app;
grant execute on function auth_find_session(bytea) to luxora_app;
