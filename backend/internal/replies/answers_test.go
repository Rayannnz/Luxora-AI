package replies_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/clio"
	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/replies"
	"luxora/backend/internal/review"
	"luxora/backend/internal/testkit"
)

// PRD FR-10, FR-13 and Workflow B: an email waits for the firm's own opening time, to the minute.
func TestWhenAnEmailIsAnswered(t *testing.T) {
	const everyDay = "{mon,tue,wed,thu,fri,sat,sun}"
	for _, tc := range []struct {
		name, zone, days string
		at               string // UTC
		wait             time.Duration
	}{
		{"one minute before opening", "America/New_York", "", "2026-12-23T13:59:00Z", time.Minute},
		{"at opening", "America/New_York", "", "2026-12-23T14:00:00Z", 0},
		{"one minute before closing", "America/New_York", "", "2026-12-23T23:59:00Z", 0},
		{"at closing", "America/New_York", "", "2026-12-24T00:00:00Z", 14 * time.Hour},
		{"Friday night before clocks go forward", "America/New_York", "", "2026-03-07T01:00:00Z", 60 * time.Hour},
		{"the Sunday clocks go forward, 9:00", "America/New_York", everyDay, "2026-03-08T13:00:00Z", 0},
		{"the Sunday clocks go back, 8:59", "America/New_York", everyDay, "2026-11-01T13:59:00Z", time.Minute},
		{"Los Angeles, 8:30 there", "America/Los_Angeles", "", "2026-12-23T16:30:00Z", 30 * time.Minute},
		{"Los Angeles, 6:30 PM there", "America/Los_Angeles", "", "2026-12-24T02:30:00Z", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at, err := time.Parse(time.RFC3339, tc.at)
			if err != nil {
				t.Fatal(err)
			}
			s := newScene(t, at)
			s.exec("update firms set timezone = $1", tc.zone)
			if tc.days != "" {
				s.exec("update firms set working_days = $1::text[]", tc.days)
			}
			s.matter("2026-0412", client(marcus, "Marcus Harlow"))
			_, id := s.receive(s.Mailbox.AddThread(), email(marcus, "When do we close?"))
			if tc.wait == 0 {
				s.expect(id, "processed", 1)
				return
			}
			s.expect(id, "queued", 0)
			var waits float64
			s.one(&waits, "select extract(epoch from scheduled_at - created_at)::float8 from river.river_job where kind = 'email_reply' and state = 'scheduled'")
			if got := time.Duration(waits * float64(time.Second)); (got - tc.wait).Abs() > 30*time.Second {
				t.Errorf("the email waits %s, want %s", got, tc.wait)
			}
			if len(s.AI.Requests()) != 0 || s.Clio.Requests() != 0 {
				t.Error("the AI or Clio was asked while the firm was closed")
			}
		})
	}
}

// PRD FR-12: "Dear Counsel," for an attorney's office, otherwise the name. The name is the one Clio
// holds, not what the sender calls themselves.
func TestGreetingOfAnAnswer(t *testing.T) {
	plain := func(name, role string) core.Contact {
		return core.Contact{ProviderID: "9", Name: name, Role: role, Email: other.Email}
	}
	for _, tc := range []struct {
		name     string
		contact  core.Contact
		field    string // LAW FIRM EMAIL ADDRESS
		from     string // the name in the email
		greeting string // "" when nobody can be addressed
	}{
		{"a client, by Clio's name", core.Contact{ProviderID: "9", Name: "Robin  Vale", IsClient: true, Email: " Robin@Vale.example "}, "", "Robbie the Great", "Dear Robin Vale,"},
		{"a third party", plain("Northgate Title", "Title Company"), "", "", "Dear Northgate Title,"},
		{"a firm's attorney role", plain("Robin Vale", "Buyer Attorney"), "", "", "Dear Counsel,"},
		{"any other counsel", plain("Robin Vale", "Lender's Counsel"), "", "", "Dear Counsel,"},
		{"a role that only sounds alike", plain("Robin Vale", "Counsellor"), "", "", "Dear Robin Vale,"},
		{"an address in the matter's law firm field", core.Contact{ProviderID: "9", Name: "Marcus Harlow", IsClient: true, Email: marcus.Email},
			"Office <robin@vale.example>; files@vale.example", "", "Dear Counsel,"},
		{"a contact without a name uses the email's", plain("", "Broker"), "", "Robin V.", "Dear Robin V.,"},
		{"no name anywhere", plain("", "Broker"), "", "", ""},
		{"an address in place of a name", plain("", "Broker"), "", "robin@vale.example", ""},
		{"a link in place of a name", plain("", "Broker"), "", "https://pay.example/now", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newScene(t, morning)
			m := core.Matter{DisplayNumber: "2026-0412", Status: "Open", CustomFields: []core.CustomField{{Name: "LAW FIRM EMAIL ADDRESS", Value: tc.field}}}
			m.ProviderID = s.Clio.AddMatter(m)
			s.save(m, []core.Contact{tc.contact})
			_, id := s.receive(s.Mailbox.AddThread(), email(core.Address{Name: tc.from, Email: other.Email}, "When do we close?"))
			if tc.greeting == "" {
				s.expect(id, "needs_review", 0, "manual")
				if _, reason, _ := s.item(); !strings.Contains(reason, "no name to address them by") || len(s.AI.Requests()) != 0 {
					t.Errorf("reason %q, %d AI requests", reason, len(s.AI.Requests()))
				}
				return
			}
			s.expect(id, "processed", 1) // the address is one Clio holds, so nobody has to check
			if body := s.Mailbox.Drafts()[0].Body; !strings.HasPrefix(body, tc.greeting+"\n\n") || !strings.HasSuffix(strings.TrimSpace(body), ending) {
				t.Errorf("body:\n%s", body)
			}
		})
	}
}

// DECISIONS 3.3: the conversation in which the firm follows up on a matter counts as linked to it,
// under three conditions. Dana is on both matters, so without the link a person must choose.
func TestFollowUpConversationCountsAsLinked(t *testing.T) {
	for _, tc := range []struct {
		name   string
		from   core.Address
		tied   bool // the firm's words name the matter
		both   bool // a follow-up on the other matter uses the conversation too
		sender bool // the follow-up is in the mailbox that the email arrived in
		status string
		drafts int
		items  []string
	}{
		{"all three hold", dana, true, false, true, "processed", 1, nil},
		{"the firm's words name nothing", dana, false, false, true, "needs_review", 0, []string{"unclear_match"}},
		{"two matters use the conversation", dana, true, true, true, "needs_review", 0, []string{"unclear_match"}},
		{"the follow-up is in another mailbox", dana, true, false, false, "needs_review", 0, []string{"unclear_match"}},
		{"the sender is not known to Clio", stranger, true, false, true, "skipped", 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newScene(t, morning)
			first, _, _ := s.matter("2026-0412", attorney(dana, "Dana Pike"))
			second, secondID, _ := s.matter("2026-0420", attorney(dana, "Dana Pike"))
			thread := s.Mailbox.AddThread(gmailfake.Message{From: office, To: []core.Address{dana}, Subject: "Closing", Text: "Please send it.", Labels: []string{"SENT"}})
			// Gmail's conversation ids are a mailbox's own: the same id elsewhere is another conversation.
			mailbox := s.MailboxID
			if !tc.sender {
				if err := s.DB.Owner.QueryRow(s.ctx, "insert into integrations (firm_id, provider, name) values ($1, 'gmail', 'Other') returning id::text", s.FirmID).Scan(&mailbox); err != nil {
					t.Fatal(err)
				}
			}
			follow := func(position int, matter string) {
				s.exec(`insert into follow_up_groups (firm_id, daily_run_id, position, provider_matter_id, person_key, person, provider_task_ids, provider_thread_id, thread_tied, status, integration_id)
					select $1, id, $2, $3, 'contact:1', '{}', '{}', $4, $5, 'done', $6 from daily_runs`, s.FirmID, position, matter, thread, tc.tied, mailbox)
			}
			s.exec("insert into daily_runs (firm_id, run_date) values ($1, '2026-12-23')", s.FirmID)
			follow(0, second)
			if tc.both {
				follow(1, first)
			}
			_, id := s.receive(thread, email(tc.from, "Here it is."))
			s.expect(id, tc.status, tc.drafts, tc.items...)
			linked := s.count("email_task_matches where matter_id = $1 and match_method = 'thread_mapping' and review_status = 'accepted'", secondID)
			if (linked == 1) != (tc.drafts == 1) {
				t.Errorf("%d matches by the conversation", linked)
			}
		})
	}
}

// PRD section 16, question 14: an answer the AI is less than 0.7 sure of goes to a person.
func TestConfidenceAtTheLimit(t *testing.T) {
	for confidence, items := range map[float64][]string{0.7: nil, 0.69: {"draft_check"}} {
		t.Run(map[bool]string{true: "at", false: "below"}[items == nil], func(t *testing.T) {
			s := newScene(t, morning)
			s.matter("2026-0412", client(marcus, "Marcus Harlow"))
			thread := s.Mailbox.AddThread()
			messageID := s.Mailbox.AddMessage(thread, email(marcus, "When do we close?"))
			s.script(nil, answer(messageID, fields{"confidence": confidence}))
			id := s.arrive(thread, messageID, marcus)
			s.WaitForJobs(t)
			s.expect(id, "processed", 1, items...)
		})
	}
}

// PRD section 16, question 23, and 6A step 1: bank-closing matters get no reminders, but email about
// them is answered. A dead matter's draft is checked first.
func TestAnswerOnASpecialMatter(t *testing.T) {
	for _, tc := range []struct {
		field, says string
		items       []string
	}{
		{"BANK CLOSING", "", nil},
		{"DEAD", "marked dead in Clio", []string{"draft_check"}},
	} {
		t.Run(tc.field, func(t *testing.T) {
			s := newScene(t, morning)
			clioID, _, _ := s.matter("2026-0412", client(marcus, "Marcus Harlow"))
			// Clio has it, our copy does not yet: what Clio says now counts.
			s.Clio.AddMatter(core.Matter{ProviderID: clioID, DisplayNumber: "2026-0412", CustomFields: []core.CustomField{{Name: tc.field, Value: "Yes"}}})
			_, id := s.receive(s.Mailbox.AddThread(), email(marcus, "When do we close?"))
			s.expect(id, "processed", 1, tc.items...)
			if tc.items != nil {
				if _, reason, _ := s.item(); !strings.Contains(reason, tc.says) {
					t.Errorf("reason %q", reason)
				}
			}
		})
	}
}

// PRD Workflow B, step 5: what became of the email, its task and its matter while it waited.
func TestWhatWaitedIsLookedUpAgain(t *testing.T) {
	const contract = "The signed contract is attached."
	for _, tc := range []struct {
		name   string
		change func(s *scene, matter, task string)
		status string
		drafts int
		items  []string
		task   bool // the AI is told about the task
	}{
		{"nothing changed", func(*scene, string, string) {}, "processed", 1, nil, true},
		{"the task moved to another matter", func(s *scene, _, task string) {
			due := core.MustDate("2026-12-22")
			s.Clio.AddTask(core.Task{ProviderID: task, MatterProviderID: s.Clio.AddMatter(core.Matter{DisplayNumber: "2026-0999"}),
				Name: "Follow up with client re: signed contract", DueDate: &due})
		}, "processed", 1, nil, false},
		{"the matter is gone from Clio", nil, "needs_review", 0, []string{"manual"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gone := func(w *testkit.World) {
				open := w.Connectors.Clio
				w.Connectors.Clio = func(ctx context.Context, firmID string) (clio.Client, error) {
					client, err := open(ctx, firmID)
					if tc.change == nil {
						client = noMatters{client}
					}
					return client, err
				}
			}
			s := newScene(t, evening, gone)
			matter, matterID, task := s.matter("2026-0412", client(marcus, "Marcus Harlow"))
			_, id := s.receive(s.Mailbox.AddThread(), email(marcus, contract))
			if tc.change != nil {
				tc.change(s, matter, task)
			}
			s.Clock.Advance(14 * time.Hour)
			s.RunWaitingJobsNow(t)
			s.WaitForJobs(t)
			s.expect(id, tc.status, tc.drafts, tc.items...)
			if tc.drafts == 0 {
				if _, reason, _ := s.item(); !strings.Contains(reason, "can no longer be read in Clio") || len(s.AI.Requests()) != 0 {
					t.Errorf("reason %q, %d AI requests", reason, len(s.AI.Requests()))
				}
				return
			}
			if got := strings.Contains(s.AI.Requests()[0].User, "matched task"); got != tc.task {
				t.Errorf("the AI was told about the task: %t", got)
			}
			var tasks int
			s.one(&tasks, "select count(clio_task_id) from email_task_matches where matter_id = $1", matterID)
			if (tasks == 1) != tc.task {
				t.Errorf("%d tasks in the recorded match", tasks)
			}
		})
	}
}

// noMatters is a Clio that no longer returns the matter.
type noMatters struct{ clio.Client }

func (noMatters) Matters(context.Context, []string) ([]core.Matter, error) { return nil, nil }

// Mail that a person or Gmail removed is left alone, and the audit log says so.
func TestEmailThatIsNoLongerThere(t *testing.T) {
	for _, tc := range []struct {
		name string
		add  func(s *scene) (thread, messageID string)
	}{
		{"the whole conversation is gone", func(*scene) (string, string) { return "gone", "gone" }},
		{"the message is gone", func(s *scene) (string, string) { return s.Mailbox.AddThread(email(marcus, "Hello.")), "gone" }},
		{"in spam", func(s *scene) (string, string) {
			m, thread := email(marcus, "When do we close?"), s.Mailbox.AddThread()
			m.Labels = []string{"SPAM"}
			return thread, s.Mailbox.AddMessage(thread, m)
		}},
		{"in the trash", func(s *scene) (string, string) {
			m, thread := email(marcus, "When do we close?"), s.Mailbox.AddThread()
			m.Labels = []string{"TRASH", "INBOX"}
			return thread, s.Mailbox.AddMessage(thread, m)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newScene(t, morning)
			s.matter("2026-0412", client(marcus, "Marcus Harlow"))
			thread, messageID := tc.add(s)
			id := s.arrive(thread, messageID, marcus)
			s.WaitForJobs(t)
			s.expect(id, "skipped", 0)
			if len(s.AI.Requests()) != 0 || s.count("audit_events where event_type = 'email.skipped' and resource_id = $1 and summary like '%no longer in the mailbox%'", id) != 1 {
				t.Error("the AI was asked, or the reason was not recorded")
			}
		})
	}
}

// Being asked to slow down, or finding the AI busy, is not a failure: it uses up no attempt.
func TestWaitingForAToolUsesNoAttempt(t *testing.T) {
	for name, tc := range map[string]struct{ busy, free func(*scene) }{
		"Gmail's limit": {func(s *scene) { s.Mailbox.FailNext(8, gmailfake.Failure{Status: 429, RetryAfter: time.Minute}) }, nil},
		"Clio's limit":  {func(s *scene) { s.Clio.FailNext(8, 429, time.Minute) }, nil},
		"the AI's only slot": {
			func(s *scene) {
				s.exec("insert into ai_leases (firm_id, slot, holder, expires_at) values ($1, 1, 'busy', now() + interval '1 hour')", s.FirmID)
			},
			func(s *scene) { s.exec("delete from ai_leases") }},
	} {
		t.Run(name, func(t *testing.T) {
			s := newScene(t, morning)
			s.matter("2026-0412", client(marcus, "Marcus Harlow"))
			tc.busy(s)
			_, id := s.receive(s.Mailbox.AddThread(), email(marcus, "When do we close?"))
			for range 7 { // more often than the job has attempts
				s.expect(id, "queued", 0)
				s.RunWaitingJobsNow(t)
				s.WaitForJobs(t)
			}
			if tc.free != nil {
				tc.free(s)
			}
			s.retry()
			s.expect(id, "processed", 1)
			if n := s.count("review_items"); n != 0 || len(s.AI.Requests()) != 1 {
				t.Errorf("%d items for staff, %d AI requests", n, len(s.AI.Requests()))
			}
		})
	}
}

// The work was cut off after the draft was made, and a person has used the draft since. It is not
// made again, and nobody is asked to check what is no longer there.
func TestCutOffWorkWhoseDraftIsGone(t *testing.T) {
	s := newScene(t, morning)
	s.matter("2026-0412", client(marcus, "Marcus Harlow"))
	_, id := s.receive(s.Mailbox.AddThread(), email(marcus, "When do we close?"))
	mailbox, err := s.Connectors.Gmail(s.ctx, s.FirmID, s.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	if err := mailbox.DeleteDraft(s.ctx, s.Mailbox.Drafts()[0].ID); err != nil {
		t.Fatal(err)
	}
	s.exec("update email_messages set processing_status = 'queued'")
	s.again(id)
	s.expect(id, "processed", 0)
	if n := len(s.AI.Requests()); n != 1 {
		t.Errorf("the AI wrote %d texts for one answer", n)
	}
}

func TestAnswerThatGmailCannotMake(t *testing.T) {
	t.Run("no usable Message-ID", func(t *testing.T) {
		s := newScene(t, morning)
		s.matter("2026-0412", client(marcus, "Marcus Harlow"))
		m := email(marcus, "When do we close?")
		m.MessageID = "broken"
		_, id := s.receive(s.Mailbox.AddThread(), m)
		s.expect(id, "needs_review", 0, "manual")
		if _, reason, p := s.item(); !strings.Contains(reason, "Gmail cannot make a reply") || !strings.HasPrefix(p.MatterLabel, "2026-0412") {
			t.Errorf("reason %q, matter %q", reason, p.MatterLabel)
		}
	})
	t.Run("the draft lands elsewhere and stays", func(t *testing.T) {
		s := newScene(t, morning, func(w *testkit.World) {
			open := w.Connectors.Gmail
			w.Connectors.Gmail = func(ctx context.Context, firmID, id string) (gmail.Client, error) {
				client, err := open(ctx, firmID, id)
				return misplacing{client}, err
			}
		})
		s.matter("2026-0412", client(marcus, "Marcus Harlow"))
		_, id := s.receive(s.Mailbox.AddThread(), email(marcus, "When do we close?"))
		s.expect(id, "needs_review", 1, "manual")
		if _, reason, _ := s.item(); !strings.Contains(reason, "Find it in Drafts and delete it") {
			t.Errorf("reason %q", reason)
		}
	})
}

// misplacing is a mailbox that puts each draft into a conversation of its own and keeps it there.
type misplacing struct{ gmail.Client }

func (m misplacing) CreateReplyDraft(ctx context.Context, replyTo core.Message, to, cc []core.Address, body string) (gmail.Draft, error) {
	replyTo.Subject = "Another subject"
	return m.Client.CreateReplyDraft(ctx, replyTo, to, cc, body)
}

func (misplacing) DeleteDraft(context.Context, string) error { return errors.New("gmail: no") }

// A person's choice of matter is trusted for the matter only. It does not make a message safe to
// answer, and a matter that has gone since is a problem for a person, not a guess.
func TestAChosenMatterIsNotEnoughByItself(t *testing.T) {
	choose := func(s *scene, id, matterID string) {
		s.t.Helper()
		s.exec("update email_messages set processing_status = 'needs_review' where id = $1", id)
		s.InFirm(s.t, func(tx pgx.Tx) error {
			return replies.OnMatchChosen(s.ctx, tx, review.Match{FirmID: s.FirmID, ReviewID: "R-1", EmailMessageID: id, Candidate: core.ReviewCandidate{MatterID: matterID}})
		})
		s.WaitForJobs(s.t)
	}
	t.Run("the sender is not verified", func(t *testing.T) {
		s := newScene(t, morning)
		_, matterID, _ := s.matter("2026-0412", client(marcus, "Marcus Harlow"))
		m := email(marcus, "When do we close?")
		m.Headers = nil
		_, id := s.receive(s.Mailbox.AddThread(), m)
		choose(s, id, matterID)
		s.expect(id, "needs_review", 0, "manual", "manual")
		if len(s.AI.Requests()) != 0 {
			t.Error("the AI was shown the message")
		}
	})
	t.Run("nothing is chosen", func(t *testing.T) {
		s := newScene(t, morning)
		err := replies.OnMatchChosen(s.ctx, nil, review.Match{FirmID: s.FirmID, EmailMessageID: "x"})
		if err == nil {
			t.Error("a choice without a matter was accepted")
		}
	})
}

// PRD FR-04: only fields that the email is about are sent, and staff's notes never are, even when
// the settings point another field at them.
func TestWhichFieldsTheAIGets(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		settings   string
		want, not  []string
	}{
		{"about nothing", "When do we close?", "", nil, []string{"Summit Title", "Lee Lender"}},
		{"about the lender", "Has the BANK's attorney answered?", "", []string{"Lee Lender"}, []string{"Summit Title"}},
		{"a word that only holds one", "I am entitled to know.", "", nil, []string{"Summit Title"}},
		{"notes set as the title company", "Is the title company ready?",
			`update firms set custom_field_names = custom_field_names || '{"title_company": "special instructions"}'`, nil, []string{"Avery", "Summit Title"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newScene(t, morning)
			if tc.settings != "" {
				s.exec(tc.settings)
			}
			s.matter("2026-0412", client(marcus, "Marcus Harlow"))
			_, id := s.receive(s.Mailbox.AddThread(), email(marcus, tc.text))
			s.expect(id, "processed", 1)
			sent := s.AI.Requests()[0].Body
			for _, w := range tc.want {
				if !strings.Contains(sent, w) {
					t.Errorf("the AI was not sent %q", w)
				}
			}
			for _, n := range tc.not {
				if strings.Contains(sent, n) {
					t.Errorf("the AI was sent %q", n)
				}
			}
		})
	}
}

// One matter is known by its number alone: words prove nothing about who wrote them (DECISIONS 3.1).
// The person who must choose sees what the system saw.
func TestMatterNumberAloneWaitsForAPerson(t *testing.T) {
	s := newScene(t, morning)
	s.matter("2026-0412", client(marcus, "Marcus Harlow"))
	_, matterID, _ := s.matter("2026-0420", client(other, "Robin Vale"))
	_, id := s.receive(s.Mailbox.AddThread(), email(stranger, "Regarding 2026-0420: the signed contract is attached."))
	s.expect(id, "needs_review", 0, "unclear_match")
	_, reason, p := s.item()
	if !strings.Contains(reason, "A person must choose") || len(p.Candidates) != 2 || p.Candidates[0].MatterID != matterID ||
		!strings.Contains(p.Candidates[0].Evidence, "matter number 2026-0420") || p.Candidates[0].Confidence > 0.75 ||
		p.Candidates[0].Task != "Follow up with client re: signed contract" {
		t.Errorf("reason %q, candidates %+v", reason, p.Candidates)
	}
	if s.count("email_task_matches") != 0 {
		t.Error("an uncertain match was recorded")
	}
}

// locked is a log that several workers write to.
type locked struct {
	mu sync.Mutex
	bytes.Buffer
}

func (l *locked) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.Buffer.Write(p)
}

// AGENTS.md rule 10: email text, Clio text and the AI's words are never logged. They do not end up
// in a job's error or in the audit log either, which administrators read.
func TestNoPrivateTextInLogsJobsOrAudit(t *testing.T) {
	t.Parallel()
	w := testkit.New(t, morning)
	w.Mailbox.AddLabel(string(core.LabelEmailReplies))
	log := &locked{}
	workers := river.NewWorkers()
	replies.Register(workers, replies.Deps{Pool: w.DB.App, Connectors: w.Connectors, Clock: w.Clock,
		Log: slog.New(slog.NewTextHandler(io.Writer(log), &slog.HandlerOptions{Level: slog.LevelDebug}))})
	s := &scene{World: w, t: t, ctx: w.StartWorkers(t, workers)}
	s.matter("2026-0412", client(marcus, "Marcus Harlow"))
	s.script(nil, aifake.Answer{Status: 500}, aifake.Answer{Content: "MODEL-WORDS"})
	_, id := s.receive(s.Mailbox.AddThread(), email(marcus, "The signed contract is attached."))
	s.retry()
	s.expect(id, "processed", 1)

	var stored string
	s.one(&stored, `select concat((select string_agg(concat(args::text, errors::text), ' ') from river.river_job),
		(select string_agg(concat(summary, metadata_redacted::text), ' ') from audit_events))`)
	log.mu.Lock()
	written := log.String()
	log.mu.Unlock()
	if !strings.Contains(written, "incoming email handled") || !strings.Contains(stored, id) || !strings.Contains(stored, "500") {
		t.Fatal("nothing was logged or stored")
	}
	private := []string{"signed contract", "Harlow", "harlow.example", "2026-0412", "4,200", "Avery", "MODEL-WORDS", "have received"}
	if i := slices.IndexFunc(private, func(p string) bool { return strings.Contains(written, p) }); i >= 0 {
		t.Errorf("the log holds %q", private[i])
	}
	if i := slices.IndexFunc(private, func(p string) bool { return strings.Contains(stored, p) }); i >= 0 {
		t.Errorf("a job or the audit log holds %q", private[i])
	}
}

// The AI's own check and the email's format (PRD FR-12) count sentences in two ways. A text that only
// the first accepts is not drafted: a person answers.
func TestATextThatTheFormatRefusesIsAnsweredByHand(t *testing.T) {
	s := newScene(t, morning)
	s.exec("update integrations set send_answers = true")
	s.matter("2026-0412", client(marcus, "Marcus Harlow"))
	thread := s.Mailbox.AddThread()
	messageID := s.Mailbox.AddMessage(thread, email(marcus, "When do we close?"))
	fake := s.script(nil, answer(messageID, fields{"text": "We expect to close at 5 p.m. Nobody has to come for it. Thank you for asking."}))
	id := s.arrive(thread, messageID, marcus)
	s.WaitForJobs(t)
	s.expect(id, "needs_review", 0, "manual")
	if _, reason, p := s.item(); !strings.HasPrefix(reason, "The AI's text did not fit the firm's email format") || p.Draft != "" {
		t.Errorf("the item says %q and holds the text %q", reason, p.Draft)
	}
	// Asking the same model once more is no use: this is an answer that its own check accepted.
	if n := len(fake.Requests()); n != 1 || len(s.Mailbox.Sent()) != 0 {
		t.Errorf("%d requests, %d sent", n, len(s.Mailbox.Sent()))
	}
}
