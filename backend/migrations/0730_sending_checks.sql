-- What automatic sending (PRD 1.4, FR-09) writes down so that it can be checked afterwards.
-- 0710 added the two switches; this adds what the sending itself needs.

-- What a sending leaves on its ledger entry.
--
-- send_mark names the text and the message it answers. It is written just before Gmail is
-- asked to send, so that an entry without it is one where nothing can have been sent, and an
-- entry with it can be settled later by finding exactly that message in the conversation.
--
-- sent_to is the address an answer went to, in lower case, for the limit per correspondent.
alter table action_executions
    add column send_mark text,
    add column sent_to text;

-- An approval that sends an email records that the person was told so when they approved, and
-- the newest message of the conversation that they had on the screen. The email is sent only
-- when both still hold: sending is on, and no message has come since.
alter table approvals
    add column sends boolean not null default false,
    add column seen_message_id text;

-- A reminder draft that the system wrote in order to send it itself: sending was on and nothing
-- spoke against it. Only such a draft is ever sent. A draft written for staff to send, before
-- the switch was turned on or because of a doubt, stays theirs.
alter table follow_up_groups
    add column draft_to_send boolean not null default false;

-- What an administrator reads under "Access granted" for a mailbox is saved when the mailbox is
-- connected. The saved sentence said that the system never sends, which is no longer true for
-- a firm that switches sending on.
update integrations
set scopes = array_remove(scopes, 'Google includes sending and moving to trash in this permission. The system does neither.')
    || array['Send a draft that the system wrote, only while automatic sending is switched on in Settings',
             'Google includes moving to trash in this permission. The system never does that.']
where provider = 'gmail'
  and 'Google includes sending and moving to trash in this permission. The system does neither.' = any (scopes);
