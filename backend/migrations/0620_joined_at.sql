-- A person must accept a firm before their sign-in can do anything in it. An administrator of any
-- firm can add any address, so without this a firm could enrol another firm's employee, whose next
-- sign-in, and then mailbox, would land in the wrong firm.
--
-- Null means "not accepted yet". It stays null for everyone who is here already, also for people
-- with a session: one of them may have been enrolled that way, and nothing in the database tells
-- them apart. Each person is asked once, at their next request.
alter table users add column joined_at timestamptz;

-- As in 0600, with "joined" added.
drop function auth_use_session(bytea, timestamptz, integer);
create function auth_use_session(p_token_hash bytea, p_now timestamptz, p_idle_seconds integer)
  returns table (session_id uuid, user_id uuid, firm_id uuid, email text, name text, role text, joined boolean)
  language sql volatile security definer
  set search_path = public, pg_temp
  as $$
    with live as (
      select s.id as session_id, s.last_seen_at, u.id as user_id, u.firm_id, u.email, u.name, u.role,
        u.joined_at is not null as joined
      from sessions s join users u on u.id = s.user_id and u.firm_id = s.firm_id
      where s.token_hash = p_token_hash and u.role <> 'none'
        and s.expires_at > p_now
        and s.last_seen_at > p_now - make_interval(secs => p_idle_seconds)
    ), used as (
      update sessions set last_seen_at = p_now
      where id in (select l.session_id from live l where l.last_seen_at <= p_now - interval '1 minute')
    )
    select l.session_id, l.user_id, l.firm_id, l.email, l.name, l.role, l.joined from live l
  $$;
revoke all on function auth_use_session(bytea, timestamptz, integer) from public;
grant execute on function auth_use_session(bytea, timestamptz, integer) to luxora_app;
