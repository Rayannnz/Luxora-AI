package followup_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/testkit"
)

// fault makes chosen statements of the program fail in the database, one test's database only. It
// sits in the program's own connections (a pgx tracer), so it reaches one statement of a job and
// leaves those before and after it alone.
type fault struct {
	mu     sync.Mutex
	words  []string // all of them are in the statement or its arguments
	refuse bool
	skip   int // how many statements that match are let through first
	times  int // how many then fail
	met    int
}

// arm sets the next failure. With refuse the statement never reaches PostgreSQL, as when the
// connection is lost. Without it PostgreSQL itself stops at the statement, while it runs.
func (f *fault) arm(refuse bool, skip, times int, words ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.words, f.refuse, f.skip, f.times, f.met = words, refuse, skip, times, 0
}

// heal ends the failures and returns how many there were.
func (f *fault) heal() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.times = 0
	return f.met
}

func (f *fault) hits(data pgx.TraceQueryStartData) (hit, refuse bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.times == 0 {
		return false, false
	}
	text := strings.Join(strings.Fields(data.SQL), " ") + fmt.Sprint(data.Args...)
	for _, w := range f.words {
		if !strings.Contains(text, w) {
			return false, false
		}
	}
	if f.skip > 0 {
		f.skip--
		return false, false
	}
	f.times--
	f.met++
	return true, f.refuse
}

func (f *fault) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	hit, refuse := f.hits(data)
	switch {
	case !hit:
		return ctx
	case refuse:
		_ = conn.DeallocateAll(ctx) // so that it fails at the same point whether or not it ran before
		cut, cancel := context.WithCancel(ctx)
		cancel()
		return cut
	}
	// Row-level security reads this setting for every row: the statement now ends in an error.
	_, _ = conn.Exec(ctx, "select set_config('app.firm_id', 'broken', true)")
	return ctx
}

func (f *fault) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// newFaulty is a scene whose database can be made to fail.
func newFaulty(t *testing.T, change ...func(*testkit.World)) (*scene, *fault) {
	f := &fault{}
	return newScene(t, now, append(change, func(w *testkit.World) {
		config, err := pgxpool.ParseConfig(w.DB.AppURL)
		if err != nil {
			t.Fatal(err)
		}
		config.ConnConfig.Tracer = f
		pool, err := pgxpool.NewWithConfig(context.Background(), config)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(w.DB.App.Close)
		w.DB.App = pool
	})...), f
}

// jobErrors counts the attempts of jobs that ended in an error.
func (s *scene) jobErrors() int {
	s.t.Helper()
	return s.count("select coalesce(sum(cardinality(errors)), 0) from river.river_job")
}

// exhaust lets every job use up its attempts.
func (s *scene) exhaust() {
	s.t.Helper()
	for range 8 {
		s.WaitForJobs(s.t)
		s.RunWaitingJobsNow(s.t)
	}
	s.WaitForJobs(s.t)
}

// rawReport is the report as saved, also when it says that the program itself failed.
func (s *scene) rawReport() (r core.DailyReport) {
	s.t.Helper()
	var body []byte
	if err := s.DB.Owner.QueryRow(context.Background(), "select report from daily_runs").Scan(&body); err != nil {
		s.t.Fatal(err)
	}
	if err := json.Unmarshal(body, &r); err != nil {
		s.t.Fatal(err)
	}
	return r
}

const (
	unclearTask = "Follow up re: signed contract"
	clearTask   = "Follow up with seller attorney re: signed contract"
)

func (s *scene) renames(taskID, matterID, name string, due core.Date) {
	s.Clio.AddTask(core.Task{ProviderID: taskID, MatterProviderID: matterID, Name: name, DueDate: &due, AssigneeID: "5", AssigneeName: "Jordan Lee"})
}

// oneReminder checks that the day ended with one reminder draft, on record once everywhere.
func (s *scene) oneReminder(r core.DailyReport) {
	s.t.Helper()
	if n := len(s.Mailbox.Drafts()); n != 1 || len(r.Reminders) != 1 || len(r.Errors)+len(r.Exceptions)+len(r.StaffEngaged) != 0 {
		s.t.Errorf("%d drafts, report %+v", n, r)
	}
	for what, query := range map[string]string{
		"finished drafts in the ledger":  "select count(*) from action_executions where action_type = 'gmail.create_draft' and execution_status = 'succeeded'",
		"audit records of the draft":     "select count(*) from audit_events where event_type = 'gmail.create_draft'",
		"follow-ups that are done":       "select count(*) from follow_up_groups where status = 'done'",
		"records of the day's first end": "select count(*) from audit_events where event_type = 'followup.first_check'",
	} {
		if n := s.count(query); n != 1 {
			s.t.Errorf("%d %s, want 1", n, what)
		}
	}
	// Also when the look that wrote the draft could not save its result: the next look knows the
	// draft by its mark (unfinishedDraft) and writes its line in the history (PRD FR-12).
	if n := s.count("select count(*) from reminder_events where event_type = 'reminder_drafted'"); n != 1 {
		s.t.Errorf("%d reminder events, want 1", n)
	}
}

// story is a piece of the monitor's work and what it must leave behind. before runs undisturbed.
type story struct {
	before func(s *scene)
	after  func(s *scene) core.DailyReport
	check  func(s *scene, r core.DailyReport)
}

func stories() map[string]story {
	thread, matterID := "", "" // each call of stories has its own
	runs := func(s *scene) core.DailyReport { return s.run(today) }
	looksAgain := func(s *scene) core.DailyReport { return s.later(today) }
	replies := func(s *scene) core.DailyReport {
		return s.arrives(thread, s.received(thread, "2026-12-23", "Attached is the contract.", dana, true))
	}
	return map[string]story{
		"reminder": {
			func(s *scene) { s.asked("2026-12-18", "2026-12-21") }, runs,
			func(s *scene, r core.DailyReport) { s.oneReminder(r) },
		},
		"automatic answer": {
			func(s *scene) {
				thread, _ = s.asked("2026-12-18", "2026-12-21")
				away := s.received(thread, "2026-12-22", "I am out of the office.", dana, true)
				a := answer("automatic", away, "", "We are following up on the contract. Could you let us know its status?")
				s.script(a, a)
			}, runs,
			func(s *scene, r core.DailyReport) {
				s.oneReminder(r)
				if n := s.count("select count(*) from off_topic_replies"); n != 1 {
					s.t.Errorf("%d messages are known to be beside the point", n)
				}
			},
		},
		"call task": {
			func(s *scene) { s.asked("2026-12-16", "2026-12-18", "2026-12-21", "2026-12-22") }, runs,
			func(s *scene, r core.DailyReport) {
				s.noDrafts()
				if len(r.CallTasks) != 1 || r.CallTasks[0].State != "proposed" || !strings.HasPrefix(r.CallTasks[0].ReviewID, "R-") || len(r.Errors)+len(r.Exceptions) != 0 {
					s.t.Errorf("report: %+v", r)
				}
				if n := s.count("select count(*) from review_items"); n != 1 || len(s.Clio.CreatedTasks()) != 0 {
					s.t.Errorf("%d items, %d tasks created in Clio", n, len(s.Clio.CreatedTasks()))
				}
			},
		},
		"reply to a reminder": {
			func(s *scene) { thread, _ = s.asked("2026-12-21"); s.run(today) }, replies,
			func(s *scene, r core.DailyReport) {
				s.noDrafts()
				if len(r.Responses) != 1 || len(r.Reminders)+len(r.Errors)+len(r.Exceptions) != 0 {
					s.t.Errorf("report: %+v", r)
				}
				if n := s.count("select count(*) from audit_events where event_type = 'gmail.delete_draft'"); n != 1 {
					s.t.Errorf("%d records of the removed draft", n)
				}
			},
		},
		"reply to a call task": {
			func(s *scene) {
				thread, _ = s.asked("2026-12-16", "2026-12-18", "2026-12-21", "2026-12-22")
				s.run(today)
			}, replies,
			func(s *scene, r core.DailyReport) {
				if len(r.Responses) != 1 || len(r.CallTasks)+len(r.Errors)+len(r.Exceptions) != 0 {
					s.t.Errorf("report: %+v", r)
				}
				if n, on := s.count("select count(*) from review_items where kind = 'clio_change' and status = 'superseded'"),
					s.count("select count(*) from audit_events where event_type = 'review.superseded'"); n != 1 || on != 1 {
					s.t.Errorf("%d proposals withdrawn, %d on record", n, on)
				}
			},
		},
		"unclear person": {
			func(s *scene) { s.task(s.matter("2026-0412"), unclearTask) }, runs,
			func(s *scene, r core.DailyReport) {
				s.noDrafts()
				if len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "person_unclear" || !strings.HasPrefix(r.Exceptions[0].ReviewID, "R-") || len(r.Errors) != 0 {
					s.t.Errorf("report: %+v", r)
				}
				if n := s.count("select count(*) from review_items where status = 'pending'"); n != 1 {
					s.t.Errorf("%d items wait", n)
				}
			},
		},
		"corrected person": {
			func(s *scene) {
				_, matterID = s.asked("2026-12-21")
				s.renames(s.listedTaskID(), matterID, unclearTask, today)
				s.run(today)
				s.renames(s.taskID(), matterID, clearTask, today)
			}, looksAgain,
			func(s *scene, r core.DailyReport) {
				s.oneReminder(r)
				if n, on := s.count("select count(*) from review_items where status = 'superseded'"),
					s.count("select count(*) from audit_events where event_type = 'review.superseded'"); n != 1 || on != 1 {
					s.t.Errorf("%d items withdrawn, %d on record", n, on)
				}
			},
		},
		"changed task": {
			func(s *scene) { _, matterID = s.asked("2026-12-21"); s.run(today); s.edits(matterID, "waiting") }, looksAgain,
			func(s *scene, r core.DailyReport) {
				s.oneReminder(r)
				if n := s.count("select count(*) from clio_tasks where description = 'waiting'"); n != 1 {
					s.t.Error("our copy of the task is not the one in Clio")
				}
			},
		},
		"moved task after a failure": {
			func(s *scene) {
				_, matterID = s.asked("2026-12-21")
				s.Mailbox.SetRevoked(true)
				s.run(today)
				s.Mailbox.SetRevoked(false)
				s.renames(s.taskID(), matterID, clearTask, today.AddDays(1))
			}, looksAgain,
			func(s *scene, r core.DailyReport) {
				s.noDrafts()
				if len(r.StaffEngaged) != 1 || r.Counts.FollowUpsSkipped != 1 || r.Counts.FollowUpsNotProcessed != 0 || len(r.Errors)+len(r.Exceptions) != 0 {
					s.t.Errorf("report: %+v", r)
				}
			},
		},
		"sent reminder": {
			func(s *scene) {
				s.exec("update integrations set send_reminders = true")
				s.asked("2026-12-18", "2026-12-21")
			}, runs,
			func(s *scene, r core.DailyReport) {
				s.sentBySystem(1, 0)
				s.onRecord(r)
			},
		},
		"custom day": {
			func(s *scene) {
				_, _, task := s.askedFor(today, "2026-12-16", "2026-12-18", "2026-12-21", "2026-12-22")
				s.reminds(task, today)
			}, runs,
			func(s *scene, r core.DailyReport) {
				s.oneReminder(r)
				if n := s.count("select count(*) from task_reminders where written_on = '2026-12-23'"); n != 1 || s.open() != 0 {
					s.t.Errorf("%d custom reminders are recorded as written, %d are open", n, s.open())
				}
			},
		},
		"custom reminder over a call task": {
			func(s *scene) {
				_, _, task := s.askedFor(today, "2026-12-16", "2026-12-18", "2026-12-21", "2026-12-22")
				s.run(today)
				s.reminds(task, monday)
			}, runs,
			func(s *scene, r core.DailyReport) {
				s.waits(r, waitsForMonday)
				if n, on := s.count("select count(*) from review_items where kind = 'clio_change' and status = 'superseded'"),
					s.count("select count(*) from audit_events where event_type = 'review.superseded'"); n != 1 || on != 1 || s.open() != 1 {
					s.t.Errorf("%d proposals withdrawn, %d on record, %d custom reminders open", n, on, s.open())
				}
			},
		},
		"moved task after a reminder": {
			func(s *scene) {
				thread, matterID = s.asked("2026-12-21")
				s.run(today)
				s.renames(s.taskID(), matterID, clearTask, today.AddDays(1))
			}, replies,
			func(s *scene, r core.DailyReport) { s.oneReminder(r) },
		},
	}
}

// listedTaskID is Clio's id of the one task of the scene before the first look has saved it.
func (s *scene) listedTaskID() string {
	s.t.Helper()
	client, err := s.Connectors.Clio(s.ctx, s.FirmID)
	if err != nil {
		s.t.Fatal(err)
	}
	tasks, err := client.TasksDueBy(s.ctx, today)
	if err != nil || len(tasks) != 1 {
		s.t.Fatalf("%d tasks, %v", len(tasks), err)
	}
	return tasks[0].ProviderID
}

// The database fails once, at one statement in the middle of the monitor's work. The attempt ends
// with an error, nothing half-done is kept, and the next attempt ends as if nothing had happened:
// no second draft, no second item for a person, and a complete report.
func TestOneDatabaseFailureLosesAndDoublesNothing(t *testing.T) {
	const refused, broken = true, false
	const lock, contacts = "from daily_runs where id = $1 for update", "from matter_contacts c join matters m on m.id = c.matter_id where m.provider_matter_id = $1"
	for _, tc := range []struct {
		story  string
		refuse bool
		skip   int
		words  string
	}{
		// The comparison with Clio.
		{"reminder", broken, 0, "from firms where id = current_firm()"},
		{"reminder", broken, 0, lock},
		{"reminder", refused, 0, "select provider_matter_id from follow_up_groups"},
		{"reminder", broken, 0, "select provider_matter_id from follow_up_groups"},
		{"reminder", refused, 0, "from integrations where provider = 'gmail' order by name"},
		{"reminder", refused, 0, contacts},
		{"reminder", broken, 0, "insert into matters"},
		{"reminder", broken, 1, "insert into matters"},
		{"reminder", broken, 1, lock},
		{"reminder", broken, 0, "insert into clio_tasks"},
		{"reminder", broken, 0, "select matter_id::text from clio_tasks"},
		{"reminder", broken, 0, "select id::text, status, fingerprint from follow_up_groups"},
		{"reminder", broken, 0, "insert into follow_up_groups"},
		{"reminder", refused, 0, "select id::text, status from follow_up_groups"},
		{"reminder", broken, 0, "select id::text, status from follow_up_groups"},
		{"reminder", broken, 0, "update daily_runs set collected"},
		{"changed task", broken, 0, "update follow_up_groups set person"},
		{"moved task after a failure", broken, 0, "update follow_up_groups set status = 'waiting'"},
		{"unclear person", broken, 0, "select number from review_items where dedupe_key = $1 and status not in"},
		{"unclear person", broken, 0, "insert into review_items"},
		{"unclear person", refused, 0, "update review_items set status = 'superseded'"},
		{"unclear person", broken, 0, "update review_items set status = 'superseded'"},
		// The look at one follow-up: what it reads first.
		{"reminder", broken, 1, "from firms where id = current_firm()"},
		{"reminder", broken, 0, "select g.daily_run_id::text, r.run_date"},
		{"reminder", broken, 0, "select lower(account_reference) from integrations"},
		{"reminder", broken, 1, "from integrations where provider = 'gmail' order by name"},
		{"reminder", broken, 0, "select send_reminders, send_answers from integrations"},
		{"reminder", broken, 0, "from instruction_versions where active"},
		{"reminder", broken, 1, contacts},
		{"reminder", refused, 0, "from matters m left join matter_contacts"},
		// The conversation.
		{"reminder", broken, 0, "delete from ai_leases where expires_at"},
		{"reminder", broken, 0, "insert into matter_threads"},
		{"reminder", broken, 0, "select name, email from users"},
		{"reminder", broken, 0, "update matter_threads"},
		{"reminder", broken, 0, "update follow_up_groups set provider_thread_id"},
		{"reminder", broken, 0, "select g.draft_id, r.run_date from follow_up_groups"},
		{"reminder", refused, 0, "select provider_response_reference from action_executions"},
		{"reminder", refused, 0, "from off_topic_replies"},
		{"reminder", broken, 0, "from off_topic_replies"},
		{"reminder", refused, 0, "select distinct e.provider_message_id"},
		{"reminder", broken, 0, "select distinct e.provider_message_id"},
		// The AI, the draft and the proposal.
		{"reminder", broken, 1, "delete from ai_leases where expires_at"},
		{"reminder", broken, 0, "insert into ai_calls"},
		{"automatic answer", broken, 0, "insert into off_topic_replies"},
		{"reminder", broken, 0, "update follow_up_groups set draft_id"},
		{"call task", broken, 0, "select exists (select from action_executions where idempotency_key"},
		{"reply to a reminder", broken, 0, "select exists (select from follow_up_groups"},
		{"reply to a reminder", broken, 0, "select draft_id, draft_hash from follow_up_groups"},
		// The draft is removed in Gmail and the result is then not saved: the next attempt finds
		// no draft, and the report must not bring the morning's reminder back.
		{"reply to a reminder", broken, 0, "update follow_up_groups set status = $2, outcome"},
		// Writing the result down.
		{"reminder", broken, 2, lock},
		{"reminder", broken, 0, "select status, wanted from follow_up_groups"},
		{"reminder", broken, 0, "select coalesce(m.provider_matter_id, '')"},
		{"reminder", broken, 2, "insert into matters"},
		{"reminder", broken, 1, "insert into clio_tasks"},
		{"reminder", refused, 0, "select id::text, coalesce(matter_id::text, '')"},
		{"reminder", broken, 0, "select id::text, coalesce(matter_id::text, '')"},
		{"reminder", broken, 0, "insert into reminder_events"},
		{"reminder", broken, 0, "update review_items set status = 'superseded'"},
		{"reminder", broken, 0, "update follow_up_groups set status = $2, outcome"},
		{"reminder", refused, 0, "select status, outcome, coalesce(integration_id"},
		{"reminder", broken, 0, "select status, outcome, coalesce(integration_id"},
		{"reminder", broken, 0, "update daily_runs set status = $2, finished_at"},
		{"call task", broken, 0, "insert into review_items"},
		{"reply to a call task", refused, 0, "update review_items set status = 'superseded', decided_at = $2"},
		{"reply to a call task", broken, 0, "update review_items set status = 'superseded', decided_at = $2"},
		{"reply to a call task", broken, 0, "Withdrew a proposed call task"},
		{"corrected person", broken, 0, "Withdrew an item that a later look"},
		// Sending: Gmail has the draft, or has sent it, when the database fails.
		{"sent reminder", broken, 0, "select g.draft_id, g.draft_hash, g.draft_to_send"},
		{"sent reminder", broken, 0, "update follow_up_groups set status = $2, outcome"},
		// The custom reminder, on its day and before it.
		{"custom day", refused, 0, "from task_reminders"},
		{"custom day", refused, 1, "from task_reminders"},
		{"custom day", broken, 1, "from task_reminders"},
		{"custom day", refused, 2, "from task_reminders"},
		{"custom day", broken, 2, "from task_reminders"},
		{"custom day", broken, 0, "update task_reminders set written_on"},
		{"custom reminder over a call task", refused, 0, "update review_items r set status = 'superseded'"},
		{"custom reminder over a call task", broken, 0, "update review_items r set status = 'superseded'"},
		{"custom reminder over a call task", broken, 0, "staff set a custom reminder for a later day"},
		{"custom reminder over a call task", broken, 0, "update follow_up_groups set outcome = jsonb_set"},
		{"moved task after a reminder", broken, 0, lock},
		{"moved task after a reminder", broken, 0, "update follow_up_groups set status = 'done'"},
	} {
		how := "broken"
		if tc.refuse {
			how = "refused"
		}
		t.Run(fmt.Sprintf("%s/%s %d %s", tc.story, how, tc.skip+1, tc.words), func(t *testing.T) {
			s, f := newFaulty(t)
			st := stories()[tc.story]
			st.before(s)
			f.arm(tc.refuse, tc.skip, 1, tc.words)
			r := st.after(s)
			if n := f.heal(); n != 1 {
				t.Fatalf("the statement failed %d times, want once", n)
			}
			if n := s.jobErrors(); n != 1 {
				t.Errorf("%d attempts ended in an error, want 1", n)
			}
			st.check(s, r)
		})
	}
}

// The database goes on failing until the job gives up. Where the report can still be written it
// says that the check failed, never that all is quiet; and the first check after the repair does
// the work.
func TestADatabaseThatStaysBrokenIsNeverAQuietDay(t *testing.T) {
	for _, tc := range []struct {
		words    string
		kind     string
		reported bool // the report could be written
	}{
		{"insert into clio_tasks", "followup_collect", true},
		{"from off_topic_replies", "followup_group", true},
		{"select status, wanted from follow_up_groups", "followup_group", false},
		{"from instruction_versions where active", "followup_group", false},
	} {
		t.Run(tc.words, func(t *testing.T) {
			s, f := newFaulty(t)
			s.asked("2026-12-18", "2026-12-21")
			f.arm(false, 0, 1000, tc.words)
			s.start(today)
			s.exhaust()
			if n := s.Jobs(t, tc.kind, "discarded"); n != 1 {
				t.Errorf("%d jobs are on the list of failed jobs", n)
			}
			r := s.rawReport()
			if len(r.Reminders) != 0 {
				t.Errorf("the report names a reminder of a look that failed: %+v", r.Reminders)
			}
			if tc.reported {
				if len(r.Errors) != 1 || !strings.Contains(r.Errors[0].Message, "failed inside the program") || s.status(today) != "completed" {
					t.Errorf("report: %+v", r)
				}
				if tc.kind == "followup_group" && (r.Counts.FollowUpsNotProcessed != 1 || r.Counts.FollowUpsKept != 0) {
					t.Errorf("counts: %+v", r.Counts)
				}
			} else if s.status(today) != "running" || s.count("select count(*) from follow_up_groups where status = 'waiting'") != 1 {
				t.Errorf("the day is %s although a follow-up was not looked at", s.status(today))
			}
			f.heal()
			s.oneReminder(s.later(today))
		})
	}
}

// A tool or a setting is wrong, and the database fails while that is being written down. The next
// attempt writes it down.
func TestAProblemIsReportedAlthoughTheFirstReportWasLost(t *testing.T) {
	for name, tc := range map[string]struct {
		breaks func(*scene)
		skip   int
		words  string
		says   string
	}{
		"Clio needs to be connected again": {func(s *scene) { s.Clio.SetRevoked(true) }, 1, "from daily_runs where id = $1 for update", "Clio is not connected"},
		"the timezone does not exist": {func(s *scene) { s.exec("update firms set timezone = 'Nowhere/City'") }, 1,
			"from daily_runs where id = $1 for update", "business hours or timezone are not valid"},
		"Gmail needs to be connected again": {func(s *scene) { s.Mailbox.SetRevoked(true) }, 0,
			"select status, wanted from follow_up_groups", "Gmail is not connected"},
	} {
		t.Run(name, func(t *testing.T) {
			s, f := newFaulty(t)
			s.asked("2026-12-21")
			tc.breaks(s)
			f.arm(false, tc.skip, 1, tc.words)
			r := s.run(today)
			if f.heal() != 1 || s.jobErrors() != 1 {
				t.Errorf("%d attempts ended in an error, want 1", s.jobErrors())
			}
			s.noDrafts()
			if len(r.Errors) != 1 || !strings.Contains(r.Errors[0].Message, tc.says) || len(r.Reminders) != 0 {
				t.Errorf("report: %+v", r)
			}
			// The failed job tells both: what was wrong, and that it could not be saved.
			if n := s.count("select count(*) from river.river_job, unnest(errors) e where e ->> 'error' like '%broken%' and e ->> 'error' not like 'followup: %broken%'"); n != 1 {
				s.logJobErrors()
				t.Error("the failed attempt does not name the first problem")
			}
		})
	}
}

// What the scheduler, the mailbox check and an approval ask of the monitor is all or nothing: when
// a statement fails, the caller hears of it and no trace is left.
func TestARequestForALookIsAllOrNothing(t *testing.T) {
	s, f := newFaulty(t)
	thread, _ := s.asked("2026-12-21")
	s.run(today)
	s.exec(`insert into email_messages (firm_id, integration_id, provider_message_id, provider_thread_id, received_at)
		values ($1, $2, 'm-1', $3, now())`, s.FirmID, s.MailboxID, thread)
	var message string
	if err := s.DB.Owner.QueryRow(s.ctx, "select id::text from email_messages").Scan(&message); err != nil {
		t.Fatal(err)
	}
	// One follow-up waits without a job, and the next comparison is due.
	s.Clock.Advance(20 * time.Minute)
	s.exec("update follow_up_groups set status = 'waiting'")
	state := func() (all string) {
		t.Helper()
		if err := s.DB.Owner.QueryRow(s.ctx, `select concat((select string_agg(g::text, ' ') from follow_up_groups g),
			(select string_agg(r::text, ' ') from daily_runs r), (select count(*) from river.river_job))`).Scan(&all); err != nil {
			t.Fatal(err)
		}
		return all
	}
	taskID := s.taskID()
	check := func(tx pgx.Tx) error { return s.deps.Check(s.ctx, tx, s.FirmID, today) }
	arrived := func(tx pgx.Tx) error { return s.deps.OnNewMessage(s.ctx, tx, s.FirmID, message) }
	created := func(tx pgx.Tx) error { return s.deps.OnTaskCreated(s.ctx, tx, s.FirmID, taskID) }

	before := state()
	for _, tc := range []struct {
		name   string
		call   func(pgx.Tx) error
		refuse bool
		words  []string
	}{
		{"check", check, false, []string{"insert into daily_runs"}},
		{"check", check, true, []string{"select id::text from follow_up_groups where status = 'waiting'"}},
		{"check", check, false, []string{"select id::text from follow_up_groups where status = 'waiting'"}},
		{"check", check, true, []string{"river_job", "followup_group"}},
		{"check", check, true, []string{"river_job", "followup_collect"}},
		{"check", check, false, []string{"update daily_runs set status = 'running'"}},
		{"message", arrived, false, []string{"from firms where id"}},
		{"message", arrived, true, []string{"join follow_up_groups g on"}},
		{"message", arrived, false, []string{"join follow_up_groups g on"}},
		{"message", arrived, false, []string{"update follow_up_groups set status = 'waiting'"}},
		{"message", arrived, false, []string{"update daily_runs set status = 'running'"}},
		{"approval", created, false, []string{"from firms where id"}},
		{"approval", created, true, []string{"any(g.provider_task_ids)"}},
		{"approval", created, false, []string{"any(g.provider_task_ids)"}},
		{"approval", created, true, []string{"river_job", "followup_group"}},
	} {
		f.arm(tc.refuse, 0, 1, tc.words...)
		err := db.WithFirm(s.ctx, s.DB.App, s.FirmID, tc.call)
		if n := f.heal(); n != 1 {
			t.Errorf("%s: %q was met %d times", tc.name, tc.words, n)
		}
		if err == nil || !strings.HasPrefix(err.Error(), "followup: ") {
			t.Errorf("%s: with %q failing the caller got %v", tc.name, tc.words, err)
		}
		if state() != before {
			t.Fatalf("%s: with %q failing something was kept", tc.name, tc.words)
		}
	}

	if err := db.WithFirm(s.ctx, s.DB.App, s.FirmID, func(tx pgx.Tx) error { return s.deps.Check(s.ctx, tx, s.FirmID, core.Date{}) }); err == nil || state() != before {
		t.Errorf("a check of no day: %v", err)
	}
	// A timezone that does not exist: there is no "today" to look at, and the check reports it.
	s.exec("update firms set timezone = 'Nowhere/City'")
	for name, call := range map[string]func(pgx.Tx) error{"message": arrived, "approval": created} {
		if err := db.WithFirm(s.ctx, s.DB.App, s.FirmID, call); err != nil || state() != before {
			t.Errorf("%s: without a valid timezone: %v", name, err)
		}
	}
	s.exec("update firms set timezone = 'America/New_York'")

	// The same calls with a database that works.
	for _, call := range []func(pgx.Tx) error{check, arrived, created} {
		if err := db.WithFirm(s.ctx, s.DB.App, s.FirmID, call); err != nil {
			t.Error(err)
		}
	}
	s.settle(today)
	s.oneReminder(s.report(today))
}

// A row of ours that cannot be read back is never guessed at: the look fails, the last report
// stands and nothing more is written in Gmail. Once the row is repaired the monitor goes on.
func TestARowThatCannotBeReadStopsTheLook(t *testing.T) {
	for _, tc := range []struct{ table, column, kind string }{
		{"follow_up_groups", "outcome", "followup_group"},
		{"follow_up_groups", "person", "followup_group"},
		{"daily_runs", "collected", "followup_group"},
		{"follow_up_groups", "outcome", "followup_collect"},
	} {
		t.Run(tc.kind+" "+tc.column, func(t *testing.T) {
			s := newScene(t, now)
			s.asked("2026-12-21")
			s.oneReminder(s.run(today))
			before := s.rawReport()
			s.exec(fmt.Sprintf("create table kept as select id, %s as value from %s", tc.column, tc.table))
			s.exec(fmt.Sprintf("update %s set %s = '[]'", tc.table, tc.column))
			if tc.kind == "followup_group" {
				taskID := s.taskID()
				s.InFirm(t, func(tx pgx.Tx) error { return s.deps.OnTaskCreated(s.ctx, tx, s.FirmID, taskID) })
			} else {
				s.Clock.Advance(15 * time.Minute)
				s.start(today)
			}
			s.exhaust()
			if n := s.Jobs(t, tc.kind, "discarded"); n != 1 {
				t.Errorf("%d jobs are on the list of failed jobs", n)
			}
			after := s.rawReport()
			if !after.CheckedAt.Equal(before.CheckedAt) || len(after.Reminders) != 1 || len(s.Mailbox.Drafts()) != 1 {
				t.Errorf("%d drafts, report %+v", len(s.Mailbox.Drafts()), after)
			}
			s.exec(fmt.Sprintf("update %s x set %s = k.value from kept k where k.id = x.id", tc.table, tc.column))
			s.oneReminder(s.later(today))
		})
	}
}

// Gmail has sent the reminder, and the database fails when the ledger writes that down. Until the
// claim on the sending runs out nobody touches it, and then the sent email is found and recorded.
// It goes out once.
func TestASendingThatTheLedgerCouldNotRecord(t *testing.T) {
	for name, refuse := range map[string]bool{"the connection is lost": true, "the statement fails": false} {
		t.Run(name, func(t *testing.T) {
			s, f := newFaulty(t)
			s.exec("update integrations set send_reminders = true")
			s.asked("2026-12-18", "2026-12-21")
			f.arm(refuse, 1, 1, "set execution_status = 'succeeded'") // the first is the draft's
			s.start(today)
			for range 4 {
				s.WaitForJobs(t)
				s.RunWaitingJobsNow(t)
			}
			s.WaitForJobs(t)
			if n := f.heal(); n != 1 {
				t.Fatalf("the statement failed %d times, want once", n)
			}
			s.sentBySystem(1, 0)
			if n := s.sendings(); n != 0 || s.status(today) != "running" {
				t.Fatalf("%d sendings on record and the day is %s, although nobody could write it down", n, s.status(today))
			}
			s.exec("update action_executions set started_at = started_at - interval '11 minutes' where execution_status = 'running'")
			s.settle(today)
			s.sentBySystem(1, 0)
			s.onRecord(s.report(today))
		})
	}
}
