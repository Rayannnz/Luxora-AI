-- When a matter's related contacts were last read from Clio. Reading them costs one request
-- per matter, so it happens at most once a day. A matter can have no contacts at all, so the
-- contact rows themselves cannot say when they were read.
alter table matters add column contacts_synced_at timestamptz;
