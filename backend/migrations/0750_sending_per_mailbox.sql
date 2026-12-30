-- Automatic sending is switched on for each mailbox by itself (PRD FR-09, DECISIONS.md 14.1).
--
-- Until now a firm had one pair of switches: send the reminders the system wrote, and send the
-- answers that passed every check. A firm has several mailboxes, each with its own staff and its
-- own kind of work, so each mailbox gets the pair.
--
-- Every mailbox starts with what its firm had chosen. A firm that never switched sending on
-- still sends nothing, and a mailbox that is added later starts with both off.
alter table integrations
    add column send_reminders boolean not null default false,
    add column send_answers boolean not null default false;

update integrations i
set send_reminders = f.send_reminders, send_answers = f.send_answers
from firms f
where f.id = i.firm_id and i.provider = 'gmail';

alter table firms
    drop column send_reminders,
    drop column send_answers;
