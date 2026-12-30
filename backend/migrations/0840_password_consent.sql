-- A password that an administrator set proves nobody's address (DECISIONS.md 11.3 and 11.7).
-- Whoever has it could answer "Is this your firm?" in the person's place.
--
-- sessions.with_password: the session began with a password, and not with Google.
-- users.joined_with_password: the firm was accepted in such a session. The person is asked again
-- at their first sign-in with Google, and from then on only a session that began with Google
-- can answer.
alter table sessions add column with_password boolean not null default false;
alter table users add column joined_with_password boolean not null default false;
