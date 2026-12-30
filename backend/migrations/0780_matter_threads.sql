-- The conversations of a matter, and what the firm decided about them (PRD 1.6, FR-17).
--
-- One row for each conversation in a mailbox that belongs to a matter. It holds who is in the
-- conversation and when, never what was said: the text is read from Gmail when a person looks.
create table matter_threads (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  integration_id uuid not null,
  provider_thread_id text not null,
  matter_id uuid not null,
  -- How we know that the conversation is this matter's: a method of rules.MatchEmail,
  -- 'follow_up' for the conversation of a follow-up, or 'chosen' when a person said so.
  link_method text not null,
  link_confidence numeric(4, 3) not null check (link_confidence between 0 and 1),
  -- 'not_related' once a person said that the conversation is not this matter's. The rules
  -- never link it again.
  state text not null default 'linked' check (state in ('linked', 'not_related')),
  subject text not null default '',
  people jsonb not null default '[]',   -- [{"email", "firm"}]: everyone in From, To and Cc
  senders jsonb not null default '[]',  -- who of the firm sent in it, as rules.Attribution names them
  -- The Message-ID headers. The same conversation in another mailbox of the firm has the same.
  message_ids text[] not null default '{}',
  message_count integer not null default 0,
  first_message_at timestamptz,
  last_message_at timestamptz,
  summarised_at timestamptz,            -- null until the conversation was read once
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now(),
  unique (integration_id, provider_thread_id),
  unique (firm_id, id),
  foreign key (firm_id, integration_id) references integrations (firm_id, id) on delete cascade,
  foreign key (firm_id, matter_id) references matters (firm_id, id) on delete cascade
);
create index matter_threads_matter on matter_threads (matter_id);
select secure_firm_table('matter_threads');

-- What exists already. A conversation that a person or the rules matched to a matter: the last
-- match counts, as store.ThreadMatter reads it.
insert into matter_threads (firm_id, integration_id, provider_thread_id, matter_id, link_method, link_confidence, subject, last_message_at)
select distinct on (e.integration_id, e.provider_thread_id)
       e.firm_id, e.integration_id, e.provider_thread_id, x.matter_id,
       case when x.review_status = 'chosen' then 'chosen' else x.match_method end, x.confidence, e.subject, e.received_at
from email_task_matches x
join email_messages e on e.id = x.email_message_id and e.firm_id = x.firm_id
where x.review_status in ('accepted', 'chosen') and x.matter_id is not null
order by e.integration_id, e.provider_thread_id, x.created_at desc;

-- And the conversation of a follow-up, where the firm's own messages in it name the matter and
-- no second matter is followed up in it: what store.FollowUpMatter counts as the matter's.
insert into matter_threads (firm_id, integration_id, provider_thread_id, matter_id, link_method, link_confidence)
select g.firm_id, g.integration_id, g.provider_thread_id, (array_agg(m.id))[1], 'follow_up', 1
from follow_up_groups g
join matters m on m.firm_id = g.firm_id and m.provider_matter_id = g.provider_matter_id
where g.provider_thread_id is not null and g.integration_id is not null
group by g.firm_id, g.integration_id, g.provider_thread_id
having count(distinct g.provider_matter_id) = 1 and bool_or(g.thread_tied)
on conflict (integration_id, provider_thread_id) do nothing;

-- One row for a matter once a person decided something about its conversations.
create table matter_conversations (
  firm_id uuid not null references firms (id) on delete cascade,
  matter_id uuid not null,
  status text not null default 'open'
    check (status in ('open', 'reviewed', 'keep_separate', 'consolidation_requested', 'consolidation_completed')),
  decided_by uuid,
  decided_at timestamptz,
  -- How many conversations the matter had at the decision. One more, and it is open again.
  conversations_at_decision integer not null default 0,
  updated_at timestamptz not null default now(),
  primary key (firm_id, matter_id),
  foreign key (firm_id, matter_id) references matters (firm_id, id) on delete cascade,
  foreign key (firm_id, decided_by) references users (firm_id, id)
);
select secure_firm_table('matter_conversations');
