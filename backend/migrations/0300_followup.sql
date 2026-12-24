-- The daily follow-up run (PRD section 6A) as restart-safe jobs.

alter table daily_runs add constraint daily_runs_firm_id_id_key unique (firm_id, id);
-- What the retrieving job found, once it is done: its part of the report. Null until then.
alter table daily_runs add column collected jsonb;
-- When the run was queued, by the database's clock. Clio records read since then are not read again.
alter table daily_runs add column queued_at timestamptz not null default now();
alter table daily_runs add column collect_job_id bigint;

-- One row per person per matter per run. Each has one job.
create table follow_up_groups (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  daily_run_id uuid not null,
  position integer not null,
  provider_matter_id text not null,
  person jsonb not null,
  provider_task_ids text[] not null,
  -- failed: the job gave up. The report says so, and the job can still be replayed.
  status text not null default 'waiting' check (status in ('waiting', 'done', 'failed')),
  -- This group's part of the daily report.
  outcome jsonb,
  job_id bigint,
  created_at timestamptz not null default now(),
  unique (daily_run_id, position),
  foreign key (firm_id, daily_run_id) references daily_runs (firm_id, id) on delete cascade
);
select secure_firm_table('follow_up_groups');

-- Replies judged not to be about what the firm asked for, such as an out-of-office answer.
-- Every later run must know them, or each one would restart the count of reminder days.
create table off_topic_replies (
  firm_id uuid not null references firms (id) on delete cascade,
  provider_thread_id text not null,
  provider_message_id text not null,
  created_at timestamptz not null default now(),
  primary key (firm_id, provider_thread_id, provider_message_id)
);
select secure_firm_table('off_topic_replies');
