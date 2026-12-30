-- Which mailboxes a staff member sees the work of.
--
-- A firm has several mailboxes, and their work is not everyone's: the staff of the bank closings
-- need not read the email of the other closings. An administrator can limit a staff member to
-- chosen mailboxes. The daily report and the review queue then hold those mailboxes' share only,
-- and the API refuses the rest. Administrators always see every mailbox.

-- True for everyone until an administrator limits them, so nobody loses anything by this change.
-- A flag of its own, and not "no rows below": a person whose last mailbox is taken away must see
-- nothing, not everything.
alter table users add column all_mailboxes boolean not null default true;

create table user_mailboxes (
  firm_id uuid not null references firms (id) on delete cascade,
  user_id uuid not null,
  integration_id uuid not null,
  primary key (user_id, integration_id),
  foreign key (firm_id, user_id) references users (firm_id, id) on delete cascade,
  foreign key (firm_id, integration_id) references integrations (firm_id, id) on delete cascade
);
select secure_firm_table('user_mailboxes');
