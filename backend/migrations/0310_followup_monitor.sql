-- The follow-up monitor (PRD section 6A as of version 1.3). The follow-up tasks are no longer
-- checked once a day: through the firm's business hours they are compared with Clio every few
-- minutes, and a follow-up is looked at again when a message arrives in its conversation.
-- daily_runs keeps one row per firm per day, which holds that day's report.

-- When the tasks were last read from Clio and compared. Null until the first check of the day
-- has finished.
alter table daily_runs add column checked_at timestamptz;

-- A group is one person on one matter for one day. It is looked at as often as needed.
alter table follow_up_groups add column person_key text;
-- What Clio said about the group when it was last queued. A check that finds the same leaves a
-- finished group alone.
alter table follow_up_groups add column fingerprint text;
-- Raised each time the group must be looked at again. A job that ends with an older number has
-- missed something, and looks again.
alter table follow_up_groups add column wanted integer not null default 0;
-- The conversation the last look found. A new message in it queues the group again.
alter table follow_up_groups add column provider_thread_id text;
-- The reminder draft this group made, so that it can be taken back when the person replies
-- before it is sent: Gmail's id of the draft, and a hash of its words, so that a draft a person
-- has changed is left alone.
alter table follow_up_groups add column draft_id text;
alter table follow_up_groups add column draft_hash text;

-- Whether the firm's own messages in that conversation name the matter's number or its client.
-- Only such a conversation counts as the matter's for the reply workflow.
alter table follow_up_groups add column thread_tied boolean not null default false;
-- When the group was last looked at. Arriving mail brings it back at once, but not more often
-- than every few minutes.
alter table follow_up_groups add column looked_at timestamptz;

create index follow_up_groups_waiting on follow_up_groups (firm_id) where status = 'waiting';
create unique index follow_up_groups_one_per_person
  on follow_up_groups (daily_run_id, provider_matter_id, person_key);
create index follow_up_groups_thread on follow_up_groups (firm_id, provider_thread_id);
