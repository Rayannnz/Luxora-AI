-- Sign-in with an email address and a password, beside Google (DECISIONS.md 11.7).
--
-- password_hash is bcrypt's hash. The password itself is stored nowhere. A person without a hash
-- signs in with Google only. An administrator sets the first password; nobody signs up.
--
-- failed_sign_ins counts wrong passwords in a row. At the fifth, locked_until is set and the count
-- starts again; until that time the password is not even looked at.
alter table users add column password_hash text;
alter table users add column failed_sign_ins smallint not null default 0;
alter table users add column locked_until timestamptz;
