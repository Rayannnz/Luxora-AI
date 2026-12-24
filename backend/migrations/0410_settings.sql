-- One row per run of the AI evaluation set (PRD FR-14), with the provider it ran against. It
-- replaces firms.ai_evaluated_at and firms.ai_evaluation_passed, which nothing uses any more.
create table ai_evaluations (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  provider text not null,
  endpoint text not null,
  model text not null,
  -- failed: the run could not be completed, which says nothing about the model.
  status text not null default 'running' check (status in ('running', 'finished', 'failed')),
  total integer not null,
  answered integer not null default 0,
  passed integer not null default 0,
  -- Why a failed run stopped, written for the administrator.
  problem text not null default '',
  job_id bigint,
  started_at timestamptz not null,
  finished_at timestamptz,
  check (passed <= answered and answered <= total)
);
select secure_firm_table('ai_evaluations');
create unique index ai_evaluations_one_running on ai_evaluations (firm_id) where status = 'running';
create index ai_evaluations_time on ai_evaluations (firm_id, started_at desc);
