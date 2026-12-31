-- The email dashboard and the email replies (PRD 2.0, FR-18 and FR-19).
--
-- One row for each conversation that the check of a mailbox has read. It holds who wrote last,
-- when, and what the firm did after it, never what was said: the text is read from Gmail when a
-- person asks for it.
create table email_threads (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  integration_id uuid not null,
  provider_thread_id text not null,
  subject text not null default '',
  -- The last email in it that the firm did not send. incoming_at is null for a conversation of
  -- the firm's own mail only: nothing in it can wait for the firm.
  from_name text not null default '',
  from_email text not null default '',
  incoming_message_id text not null default '',  -- Gmail's id of that email
  incoming_header_id text not null default '',   -- its Message-ID header, for a search in Gmail
  incoming_at timestamptz,
  -- True while somebody else wrote last: the conversation waits for the firm.
  waiting boolean not null default false,
  -- Gmail's UNREAD label, at the last look.
  unread boolean not null default false,
  -- The firm's last email in the conversation, and who sent it (rules.SentBy).
  replied_at timestamptz,
  replied_by jsonb,
  -- A draft waits in the conversation in Gmail.
  has_draft boolean not null default false,
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now(),
  unique (integration_id, provider_thread_id),
  unique (firm_id, id),
  foreign key (firm_id, integration_id) references integrations (firm_id, id) on delete cascade
);
create index email_threads_incoming on email_threads (firm_id, incoming_at desc);
select secure_firm_table('email_threads');

-- The three lists of people whose email the firm wants to see first. A kind has its own list:
-- the same address may stand on two of them, and is then shown under both.
create table watched_contacts (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  kind text not null check (kind in ('priority', 'vip', 'lead')),
  name text not null,
  email text not null,
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now(),
  unique (firm_id, id)
);
create unique index watched_contacts_address on watched_contacts (firm_id, kind, lower(email));
select secure_firm_table('watched_contacts');
