-- When a user was removed. Mail from their address counts as the firm's only when Gmail received
-- it before this moment: a removed person may still control the address. Null for everyone else.
alter table users add column removed_at timestamptz;

-- For those already removed, the audit log knows when. Without a record, the time is now.
update users u set removed_at = coalesce((
    select max(a.created_at) from audit_events a
    where a.firm_id = u.firm_id and a.event_type = 'user.removed' and a.resource_id = u.id::text
  ), now())
where u.role = 'none';
