-- The priority contacts and the VIP clients come from Clio (DECISIONS.md 16.6, the owner's
-- decision of 31 December 2026). A contact of these two lists is a contact of Clio's address
-- book, with a row for each email address Clio has for it. A lead source is still typed.
--
-- provider_contact_id is Clio's id of the contact. automatic is true for a client that the
-- regular reading of Clio put on the priority list: such a row follows Clio and nobody removes
-- it here.
alter table watched_contacts
  add column provider_contact_id text not null default '',
  add column automatic boolean not null default false;

-- The contacts that were typed in by hand go: the owner chose to delete them all. A reset of
-- the firm's data never did, so this is the one time they are lost.
delete from watched_contacts where kind in ('priority', 'vip');

alter table watched_contacts
  add constraint watched_contacts_from_clio check ((kind = 'lead') = (provider_contact_id = '')),
  add constraint watched_contacts_automatic check (not automatic or kind = 'priority');

-- An email is looked up by its sender's address alone, and a list can hold every client of a firm.
create index watched_contacts_by_address on watched_contacts (firm_id, lower(email));
create index watched_contacts_by_clio on watched_contacts (firm_id, kind, provider_contact_id) where provider_contact_id <> '';
