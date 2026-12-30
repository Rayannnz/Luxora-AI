-- An address the firm itself sent from is the firm's own, also when it is a send-as alias that
-- no user of the firm has (rules.Summarise, since 29 December 2026). A summary written before
-- that marked such an alias as somebody outside, and the dialog for one new conversation then
-- offered the firm's own alias as a person to write to.
--
-- A summary is only written again when a message arrives in its conversation, so the rows that
-- exist are put right here. No mail is read for it: an address that the summary itself names as
-- one the firm sent from (senders) is the firm's.
update matter_threads t
set people = (
    select jsonb_agg(
        case when exists (select from jsonb_array_elements(t.senders) s
                          where s->>'address' <> '' and lower(s->>'address') = lower(p->>'email'))
             then p || '{"firm": true}'::jsonb
             else p end
        order by n)
    from jsonb_array_elements(t.people) with ordinality as e(p, n))
where exists (
    select from jsonb_array_elements(t.people) p, jsonb_array_elements(t.senders) s
    where s->>'address' <> '' and lower(s->>'address') = lower(p->>'email')
      and (p->>'firm')::boolean is not true);
