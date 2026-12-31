-- The custom reminder of one follow-up task: the day a staff member chose for it on the Tasks
-- screen. Until that day the follow-up monitor neither reminds nor proposes a call for the task.
--
-- provider_task_id is Clio's id of the task, as in follow_up_groups. A task has one row at most.
create table task_reminders (
  firm_id uuid not null references firms (id) on delete cascade,
  provider_task_id text not null,
  remind_on date not null,
  set_by uuid not null,
  set_at timestamptz not null default now(),
  -- The firm's day on which the reminder was written, as a draft or sent. From the next day on the
  -- row counts for nothing, until a person sets another date.
  written_on date,
  primary key (firm_id, provider_task_id),
  foreign key (firm_id, set_by) references users (firm_id, id)
);
select secure_firm_table('task_reminders');
