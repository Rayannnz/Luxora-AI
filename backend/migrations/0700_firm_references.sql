-- Three columns named a row of another firm table by its id alone, with no reference. Row-level
-- security still hid the other row, but the database accepted another firm's id there. Like
-- every other reference between firm tables, they now carry the firm, so that a row can never
-- point at another firm's row, even by a programming mistake (DECISIONS.md 8.2).
--
-- Found on 24 December 2026 by a test that tries it for every column
-- (internal/db/separation_test.go). audit_events.actor_id stays without one on purpose: an
-- audit record outlives what it names.
alter table ai_calls add foreign key (firm_id, review_item_id) references review_items (firm_id, id);
alter table review_items add foreign key (firm_id, decided_by) references users (firm_id, id);
alter table instruction_versions add foreign key (firm_id, created_by) references users (firm_id, id);
