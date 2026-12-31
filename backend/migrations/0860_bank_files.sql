-- The firm's bank closing files: a list that staff keep by hand (Bank closing status).
--
-- Nothing here comes from Clio or Gmail. clio_number is what a person typed and names no row of
-- matters. An empty text means "not filled in": old files lack most fields, so only the API says
-- what a new one needs. The month and year of the closing are worked out from closed_on.
create table bank_files (
  id uuid primary key default gen_random_uuid(),
  firm_id uuid not null references firms (id) on delete cascade,
  status text not null default 'Active'
    check (status in ('Scheduled', 'Active', 'Adjourned', 'Hold', 'Closed', 'Dead')),
  clio_number text not null default '',
  received_on date,
  property_address text not null,
  client text not null default '',
  lender text not null default '',
  referred_by text not null default '',
  file_category text not null default '',
  issues text not null default '',
  title_ctc text not null default '',   -- a date or a short note
  lender_ctc text not null default '',  -- the same
  closed_on date,
  remarks text not null default '',
  -- One more at every save. A person who saves what they saw at an older version is refused.
  version integer not null default 1,
  created_by uuid,
  created_at timestamptz not null default now(),
  updated_by uuid,
  updated_at timestamptz not null default now(),
  unique (firm_id, id),
  foreign key (firm_id, created_by) references users (firm_id, id),
  foreign key (firm_id, updated_by) references users (firm_id, id)
);
select secure_firm_table('bank_files');
