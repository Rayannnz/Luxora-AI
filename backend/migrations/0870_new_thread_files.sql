-- The files a person attaches to the one new conversation of a matter (PRD FR-17).
--
-- They wait here, encrypted, for the job that creates the draft in Gmail, and no longer: once
-- the request has its draft, or ends without one, they are gone.

create table new_thread_files (
  firm_id uuid not null references firms (id) on delete cascade,
  matter_id uuid not null,
  position integer not null, -- the order in which the person chose them, from 1
  name text not null,
  content_type text not null,
  size_bytes bigint not null,
  content_encrypted bytea not null, -- internal/secrets, bound to the firm, the matter and the position
  created_at timestamptz not null default now(),
  primary key (firm_id, matter_id, position),
  foreign key (firm_id, matter_id) references matter_conversations (firm_id, matter_id) on delete cascade
);
select secure_firm_table('new_thread_files');

-- A request ends in many places: the draft exists, the job gave up, a person decided otherwise,
-- the mailbox was deleted. The rule stands here once, so that no place can forget the files, and
-- they go in the same transaction. It runs with the rights of whoever changes the request, so
-- row-level security applies to it.
create function drop_new_thread_files() returns trigger
  language plpgsql
  as $$
begin
  delete from new_thread_files where firm_id = new.firm_id and matter_id = new.matter_id;
  return null;
end $$;

create trigger new_thread_files_end after update on matter_conversations
  for each row when (new.status <> 'consolidation_requested' or new.new_draft_id is not null)
  execute function drop_new_thread_files();
