-- How many reminder days pass before a call task replaces the next reminder (PRD section 6A,
-- step 9). It was fixed at three. A firm's administrator can now choose it in Settings, from
-- one to ten. Every firm starts with three, so nothing changes until someone changes it.
alter table firms add column reminder_days smallint not null default 3
  check (reminder_days between 1 and 10);
