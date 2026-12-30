-- Which mailbox a matter's follow-up reminders come from (PRD section 16, question 23).
--
-- Until now one mailbox of a firm drafted every reminder, and bank-closing matters got none
-- because the firm had not said which mailbox handles them. A mailbox can now name the Clio
-- matter fields it handles: a matter with Yes in one of them is followed up from that mailbox.
-- Every other matter stays with the firm's default mailbox.

-- The mailbox that reminders were sent from is the default mailbox: it takes every matter that
-- no other mailbox claims. The name said "the only one that sends", which is no longer true.
alter table integrations rename column sends_reminders to is_default;

-- ponytail: a mailbox claims matters by a yes/no custom field only. Add a table of rules when a
-- firm needs another test, such as the practice area or the responsible attorney.
alter table integrations add column handles_fields text[] not null default '{}';

-- The mailbox of a follow-up: where its conversation is looked for and its reminder is written.
-- Null when the firm has no default mailbox; the follow-up then says so in the report.
alter table follow_up_groups
    add column integration_id uuid,
    add constraint follow_up_groups_mailbox
        foreign key (firm_id, integration_id) references integrations (firm_id, id) on delete cascade;

update follow_up_groups g
set integration_id = i.id
from integrations i
where i.firm_id = g.firm_id and i.provider = 'gmail' and i.is_default;

-- Gmail's ids of conversations and messages are unique within one mailbox only. While one mailbox
-- wrote every reminder, what the monitor remembers about a conversation could go by its id alone.
-- With a second mailbox it goes by mailbox and id, or a reminder in one mailbox could count for a
-- conversation in the other. What was recorded so far belongs to the default mailbox.
alter table reminder_events
    add column integration_id uuid,
    add constraint reminder_events_mailbox
        foreign key (firm_id, integration_id) references integrations (firm_id, id) on delete cascade;
alter table off_topic_replies
    add column integration_id uuid,
    add constraint off_topic_replies_mailbox
        foreign key (firm_id, integration_id) references integrations (firm_id, id) on delete cascade;

update reminder_events e
set integration_id = i.id
from integrations i
where i.firm_id = e.firm_id and i.provider = 'gmail' and i.is_default;

update off_topic_replies o
set integration_id = i.id
from integrations i
where i.firm_id = o.firm_id and i.provider = 'gmail' and i.is_default;

-- At most one reminder draft per conversation of a mailbox per day (PRD section 6A, step 8).
drop index reminder_events_one_draft_per_day;
create unique index reminder_events_one_draft_per_day
    on reminder_events (firm_id, integration_id, provider_thread_id, event_date)
    where event_type = 'reminder_drafted';

alter table off_topic_replies drop constraint off_topic_replies_pkey;
create unique index off_topic_replies_once
    on off_topic_replies (firm_id, integration_id, provider_thread_id, provider_message_id) nulls not distinct;
