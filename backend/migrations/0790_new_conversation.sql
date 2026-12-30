-- One new conversation for a matter, and the context a person reads before starting it
-- (PRD 1.6, FR-17).
--
-- A staff member picks conversations of a matter and the people in them, and asks for one new
-- conversation with those people. The system writes it as a draft in Gmail. A person sends it.

alter table matter_conversations
  -- The context: what the chosen conversations say, written by the firm's AI for its own staff.
  -- It is the model's text about the firm's email, so it is as private as the email.
  add column context_state text not null default 'none'
    check (context_state in ('none', 'writing', 'ready', 'failed')),
  add column context_text text not null default '',
  add column context_open jsonb not null default '[]',
  add column context_model text not null default '',
  add column context_problem text not null default '',   -- a sentence of ours, when it failed
  add column context_threads text[] not null default '{}', -- our ids of the conversations it was asked for
  -- The new conversation, from the moment a person asked for it.
  add column new_mailbox_id uuid,
  add column new_subject text not null default '',
  -- The opening text a person wrote. Kept until the draft exists, then emptied: from then on
  -- the draft in Gmail is the email, and a person may change it there.
  add column new_text text not null default '',
  add column new_to jsonb not null default '[]',   -- addresses
  add column new_cc jsonb not null default '[]',
  add column new_threads text[] not null default '{}', -- our ids of the conversations it replaces
  add column new_draft_id text,    -- Gmail's ids, once the draft exists
  add column new_thread_id text,
  add column new_problem text not null default '', -- a sentence of ours, when the draft could not be created
  add column new_requested_by uuid,
  add column new_requested_at timestamptz,
  add constraint matter_conversations_new_mailbox foreign key (firm_id, new_mailbox_id) references integrations (firm_id, id) on delete set null (new_mailbox_id),
  add constraint matter_conversations_new_by foreign key (firm_id, new_requested_by) references users (firm_id, id);
