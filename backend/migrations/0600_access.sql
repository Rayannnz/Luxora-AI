-- Sign-in, sessions with an idle limit, and removing a user.

-- A removed user keeps their row, with the role "none". Approvals and the audit log still name
-- them, the rules still recognise their address in old messages, and an approval of theirs that
-- was not carried out yet is refused, because "none" may not approve.
alter table users drop constraint users_role_check;
alter table users add constraint users_role_check check (role in ('administrator', 'staff', 'none'));

-- The address of a removed user can be added again, in the same firm or in another.
drop index users_email_key;
create unique index users_email_key on users (lower(email)) where role <> 'none';

create or replace function auth_find_user(p_email text)
  returns table (id uuid, firm_id uuid, email text, name text, role text)
  language sql stable security definer
  set search_path = public, pg_temp
  as $$
    select id, firm_id, email, name, role from users
    where lower(email) = lower(p_email) and role <> 'none'
  $$;

-- Replaces auth_find_session, which knew no idle limit and used the database's clock. It finds
-- a live session and records that it was used, at most once a minute.
drop function auth_find_session(bytea);
create function auth_use_session(p_token_hash bytea, p_now timestamptz, p_idle_seconds integer)
  returns table (session_id uuid, user_id uuid, firm_id uuid, email text, name text, role text)
  language sql volatile security definer
  set search_path = public, pg_temp
  as $$
    with live as (
      select s.id as session_id, s.last_seen_at, u.id as user_id, u.firm_id, u.email, u.name, u.role
      from sessions s join users u on u.id = s.user_id and u.firm_id = s.firm_id
      where s.token_hash = p_token_hash and u.role <> 'none'
        and s.expires_at > p_now
        and s.last_seen_at > p_now - make_interval(secs => p_idle_seconds)
    ), used as (
      update sessions set last_seen_at = p_now
      where id in (select l.session_id from live l where l.last_seen_at <= p_now - interval '1 minute')
    )
    select l.session_id, l.user_id, l.firm_id, l.email, l.name, l.role from live l
  $$;
revoke all on function auth_use_session(bytea, timestamptz, integer) from public;
grant execute on function auth_use_session(bytea, timestamptz, integer) to luxora_app;
