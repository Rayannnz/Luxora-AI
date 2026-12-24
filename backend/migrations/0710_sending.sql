-- Automatic sending (PRD 1.4, FR-09). Until now every email stopped as a labelled draft that
-- staff sent from Gmail. A firm's administrator can now let the system send what it wrote:
-- follow-up reminders, and answers to incoming email that passed every check.
--
-- Both are off for every firm, old and new, until an administrator switches them on in
-- Settings. Sending needs the firm's own decision; it is never a default.
alter table firms
    add column send_reminders boolean not null default false,
    add column send_answers boolean not null default false;
