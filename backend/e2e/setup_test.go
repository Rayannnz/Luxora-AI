package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"luxora/backend/internal/ai"
	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/api"
	"luxora/backend/internal/app"
	"luxora/backend/internal/auth"
	"luxora/backend/internal/clio"
	"luxora/backend/internal/clio/cliofake"
	"luxora/backend/internal/config"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/queue"
	firmsync "luxora/backend/internal/sync"
	"luxora/backend/internal/testkit"
)

// People outside the firm. None is on more than one matter unless a test says so, because an
// attorney with two matters makes a conversation ambiguous.
var (
	dana   = core.Contact{Name: "Dana Pike", Role: "Seller Attorney", Email: "dana@pike-law.example"}
	priya  = core.Contact{Name: "Priya Nair", Role: "Buyer Attorney", Email: "priya@nair-law.example"}
	tomas  = core.Contact{Name: "Tomas Varga", Role: "Buyer Attorney", Email: "tomas@varga-law.example"}
	helen  = core.Contact{Name: "Helen Brandt", Role: "Seller Attorney", Email: "helen@brandt-law.example"}
	omar   = core.Contact{Name: "Omar Reyes", Role: "Seller Attorney", Email: "omar@reyes-law.example"}
	marcus = core.Contact{Name: "Marcus Harlow", IsClient: true, Email: "marcus@harlow.example"}
	ines   = core.Contact{Name: "Ines Okafor", IsClient: true, Email: "ines@okafor.example"}
)

const (
	wednesday = "2026-12-23" // an ordinary working day; the 21st and 22nd are working days too
	taskLabel = string(core.LabelTaskDraft)
	mailLabel = string(core.LabelEmailReplies)
)

var newYork = func() *time.Location {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}
	return loc
}()

// system is one installation: a database, a worker with the program's own wiring, and the API.
// It has one office until a test adds a second.
type system struct {
	t     *testing.T
	world *testkit.World
	conns connect.Connectors
	queue *queue.Client   // only adds jobs, as the API's does
	jobs  context.Context // carries that client
	stop  func()          // ends the worker as a restart of the program does

	// With sign-in switched on. Otherwise each request uses the development login.
	auth   *auth.Service
	tokens map[string]string // by email

	mu        sync.Mutex
	mailboxes map[string]gmail.Client // by firm and integration
	clios     map[string]clio.Client  // by firm
}

// office is one law firm with everything around it.
type office struct {
	*system
	id, admin, staff  string // admin and staff are email addresses
	signOff, footer   string
	address           core.Address
	mailbox           *gmailfake.Server
	mailboxID, clioID string
	clio              *cliofake.Server
	ai                *aifake.Server

	gmailDoor, clioDoor, aiDoor *door
	gmailURL, clioURL, aiURL    string

	parties map[string][]string // by conversation: every address in it
}

// newSystem builds an installation with one office. Nothing runs until begin.
func newSystem(t *testing.T) (*system, *office) {
	t.Helper()
	t.Parallel()
	w := testkit.New(t, moment(t, "2026-12-01 08:00"))
	s := &system{t: t, world: w, mailboxes: map[string]gmail.Client{}, clios: map[string]clio.Client{}, stop: func() {}}
	s.conns = connect.FormerStaff(w.DB.App, connect.Connectors{ // as cmd/luxora does
		Gmail: func(_ context.Context, firmID, integrationID string) (gmail.Client, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if c, ok := s.mailboxes[firmID+"/"+integrationID]; ok {
				return c, nil
			}
			return nil, connect.ErrNotConnected
		},
		Clio: func(_ context.Context, firmID string) (clio.Client, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if c, ok := s.clios[firmID]; ok {
				return c, nil
			}
			return nil, connect.ErrNotConnected
		},
		AI: connect.AIFromSettings(w.DB.App, w.Box, ai.Options{AllowPrivateAddresses: true}),
	})
	var err error
	if s.queue, err = queue.New(w.DB.App, queue.Options{Logger: quiet}); err != nil {
		t.Fatal(err)
	}
	s.jobs = queue.WithClient(context.Background(), s.queue)
	t.Cleanup(func() { s.stop() })

	o := &office{system: s, id: w.FirmID, admin: testkit.AdminEmail, staff: testkit.StaffEmail,
		signOff: "Example Law Closing", footer: "This email is confidential and intended only for the named recipient.",
		address: core.Address{Name: "Example Law", Email: testkit.MailboxAddress},
		mailbox: w.Mailbox, mailboxID: w.MailboxID, clioID: w.ClioID, clio: w.Clio, ai: w.AI}
	o.connect()
	return s, o
}

// secondOffice adds another firm to the installation, with its own mailbox, Clio and AI.
func (s *system) secondOffice() *office {
	s.t.Helper()
	const mailbox = "desk@bravo.example"
	o := &office{system: s, admin: "kim.park@bravo.example", staff: "lee.stone@bravo.example",
		signOff: "Bravo Law Desk", footer: "Bravo footer.", address: core.Address{Name: "Bravo Law", Email: mailbox},
		mailbox: gmailfake.New(mailbox, s.world.Clock), clio: cliofake.New(s.world.Clock), ai: aifake.New()}
	var err error
	o.id, err = auth.AddFirm(context.Background(), s.world.DB.Owner, auth.NewFirm{Name: "Bravo Law", AdminName: "Kim Park",
		AdminEmail: o.admin, SignOffLine: o.signOff})
	if err != nil {
		s.t.Fatal(err)
	}
	s.world.DB.User(s.t, o.id, o.staff, "staff")
	s.exec("update firms set footer = $2, ai_provider = 'local', ai_model = 'stand-in', ai_timeout_seconds = 30 where id = $1", o.id, o.footer)
	s.exec("update integrations set status = 'connected', account_reference = $2 where firm_id = $1 and provider = 'gmail'", o.id, mailbox)
	s.exec("update integrations set status = 'connected' where firm_id = $1 and provider = 'clio'", o.id)
	s.exec("insert into instruction_versions (firm_id, version, body, created_by_name, active) values ($1, 1, 'Be brief.', 'Kim Park', true)", o.id)
	o.mailboxID = s.text("select id::text from integrations where firm_id = $1 and provider = 'gmail'", o.id)
	o.clioID = s.text("select id::text from integrations where firm_id = $1 and provider = 'clio'", o.id)
	o.connect()
	return o
}

// connect puts a door in front of each of the office's stand-ins and points the firm at them.
func (o *office) connect() {
	o.t.Helper()
	o.parties = map[string][]string{}
	o.gmailDoor, o.gmailURL = newDoor(o.t, o.mailbox)
	o.clioDoor, o.clioURL = newDoor(o.t, o.clio)
	o.aiDoor, o.aiURL = newDoor(o.t, o.ai)
	conns, err := connect.StandIns(context.Background(), connect.Connectors{}, o.gmailURL, o.clioURL, o.world.Clock)
	if err != nil {
		o.t.Fatal(err)
	}
	mailbox, _ := conns.Gmail(context.Background(), o.id, o.mailboxID)
	client, _ := conns.Clio(context.Background(), o.id)
	o.mu.Lock()
	o.mailboxes[o.id+"/"+o.mailboxID], o.clios[o.id] = mailbox, client
	o.mu.Unlock()
	o.mailbox.AddLabel(taskLabel)
	o.mailbox.AddLabel(mailLabel)
	o.exec("update firms set ai_endpoint = $2 where id = $1", o.id, o.aiURL+"/v1")
}

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// ---- The world outside: doors to the stand-ins ----

// door stands in front of a stand-in. A test can shut it, or lose an answer on its way back.
type door struct {
	mu    sync.Mutex
	next  http.Handler
	guard func(w http.ResponseWriter, r *http.Request, next http.Handler)
}

func newDoor(t *testing.T, next http.Handler) (*door, string) {
	d := &door{next: next}
	server := httptest.NewServer(d)
	t.Cleanup(server.Close)
	return d, server.URL
}

func (d *door) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	next, guard := d.next, d.guard
	d.mu.Unlock()
	if guard == nil {
		next.ServeHTTP(w, r)
		return
	}
	// Read first: the server only notices that the client went away once the body is read.
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	guard(w, r, next)
}

func (d *door) set(guard func(http.ResponseWriter, *http.Request, http.Handler)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.guard = guard
}

// hold keeps requests waiting until release is called. arrived is closed at the first one.
func (d *door) hold() (arrived <-chan struct{}, release func()) {
	came, open := make(chan struct{}), make(chan struct{})
	var once, opened sync.Once
	d.set(func(w http.ResponseWriter, r *http.Request, next http.Handler) {
		once.Do(func() { close(came) })
		select {
		case <-open:
			next.ServeHTTP(w, r)
		case <-r.Context().Done():
		}
	})
	return came, func() { opened.Do(func() { close(open) }); d.set(nil) }
}

// loseAnswer has the stand-in carry out the first request of this kind, and never delivers the
// answer. arrived is closed when the request has been carried out.
func (d *door) loseAnswer(method, pathEnd string) (arrived <-chan struct{}) {
	came := make(chan struct{})
	var once sync.Once
	d.set(func(w http.ResponseWriter, r *http.Request, next http.Handler) {
		first := false
		if r.Method == method && strings.HasSuffix(strings.TrimSuffix(r.URL.Path, ".json"), pathEnd) {
			once.Do(func() { first = true })
		}
		if !first {
			next.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(httptest.NewRecorder(), r)
		close(came)
		<-r.Context().Done()
	})
	return came
}

func (s *system) waitFor(what string, arrived <-chan struct{}) {
	s.t.Helper()
	select {
	case <-arrived:
	case <-time.After(30 * time.Second):
		s.logJobErrors()
		s.t.Fatalf("%s did not happen within 30 seconds", what)
	}
}

// eventually asks again and again until ok says yes.
func (s *system) eventually(what string, ok func() bool) {
	s.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !ok(); time.Sleep(15 * time.Millisecond) {
		if time.Now().After(deadline) {
			s.logJobErrors()
			s.t.Fatalf("%s did not happen within 30 seconds", what)
		}
	}
}

// ---- Time and the worker ----

func moment(t testing.TB, text string) time.Time {
	t.Helper()
	at, err := time.ParseInLocation("2006-01-02 15:04", text, newYork)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

// start runs a worker process, as `luxora worker` does. Ticks are not periodic here: a test
// inserts each one, so that it decides when a minute has passed.
func (s *system) start() (stop func()) {
	s.t.Helper()
	workers := river.NewWorkers()
	if _, err := app.Workers(workers, app.Deps{Pool: s.world.DB.App, Connectors: s.conns, Clock: s.world.Clock, Log: quiet, Box: s.world.Box}); err != nil {
		s.t.Fatal(err)
	}
	client, err := queue.New(s.world.DB.App, queue.Options{Workers: workers, Logger: quiet, PollInterval: 20 * time.Millisecond})
	if err != nil {
		s.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := client.Start(ctx); err != nil {
		s.t.Fatal(err)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel() // the signal that ends the program
			limit, done := context.WithTimeout(context.Background(), 30*time.Second)
			defer done()
			if err := client.Stop(limit); err != nil {
				s.t.Errorf("the worker did not stop: %v", err)
			}
		})
	}
}

// at moves the clock to a time in New York.
func (s *system) at(text string) {
	s.t.Helper()
	by := moment(s.t, text).Sub(s.world.Clock.Now())
	if by < 0 {
		s.t.Fatalf("it is already %s, past %s", s.world.Clock.Now().In(newYork), text)
	}
	s.world.Clock.Advance(by)
}

func (s *system) today() core.Date { return core.On(s.world.Clock.Now(), newYork) }

// begin starts the worker at this time and lets two minutes pass: the first tick saves the
// position of the mailbox and has the monitor look, the second copies Clio.
func (s *system) begin(text string) {
	s.t.Helper()
	s.at(text)
	s.stop = s.start()
	s.pass(0)
	s.pass(time.Minute)
}

// insertTick is one minute's turn of the scheduler.
func (s *system) insertTick() {
	s.t.Helper()
	tx, err := s.world.DB.App.Begin(s.jobs)
	if err != nil {
		s.t.Fatal(err)
	}
	defer tx.Rollback(context.Background()) //nolint:errcheck
	if _, err := queue.Insert(s.jobs, tx, firmsync.TickArgs{}, nil); err != nil {
		s.t.Fatal(err)
	}
	if err := tx.Commit(s.jobs); err != nil {
		s.t.Fatal(err)
	}
}

// pass lets time pass, has the scheduler tick, and waits until all the work that follows is done.
func (s *system) pass(d time.Duration) {
	s.t.Helper()
	s.world.Clock.Advance(d)
	s.insertTick()
	s.settle()
}

// settle waits for all work, letting every retry and every short wait pass.
func (s *system) settle() {
	s.t.Helper()
	for range 40 {
		s.world.WaitForJobs(s.t)
		if s.number("select count(*) from river.river_job where state in ('scheduled', 'retryable')") == 0 {
			return
		}
		s.world.RunWaitingJobsNow(s.t)
	}
	s.logJobErrors()
	s.t.Fatal("the work did not come to an end")
}

// rest is settle for a time at which work must wait, such as the night. Waiting jobs are woken
// a few times: they must look at the clock and go back to sleep.
func (s *system) rest() {
	s.t.Helper()
	for range 6 {
		s.world.WaitForJobs(s.t)
		s.world.RunWaitingJobsNow(s.t)
	}
	s.world.WaitForJobs(s.t)
}

func (s *system) logJobErrors() {
	s.t.Helper()
	rows, err := s.world.DB.Owner.Query(context.Background(),
		"select distinct kind || ' ' || state::text || ': ' || coalesce((select string_agg(e ->> 'error', '; ') from unnest(errors) e), '') from river.river_job where state <> 'completed'")
	if err == nil {
		lines, _ := pgx.CollectRows(rows, pgx.RowTo[string])
		s.t.Log(strings.Join(lines, "\n"))
	}
}

// ---- The database, only to set up and where nothing outside shows a result ----

func (s *system) exec(query string, args ...any) {
	s.t.Helper()
	if _, err := s.world.DB.Owner.Exec(context.Background(), query, args...); err != nil {
		s.t.Fatal(err)
	}
}

func (s *system) number(query string, args ...any) (n int) {
	s.t.Helper()
	if err := s.world.DB.Owner.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}

func (s *system) text(query string, args ...any) (text string) {
	s.t.Helper()
	if err := s.world.DB.Owner.QueryRow(context.Background(), query, args...).Scan(&text); err != nil {
		s.t.Fatal(err)
	}
	return text
}

// ---- What happens in Clio and in Gmail ----

// matter adds a matter in Clio with one person on it. fields are names and values in turn.
func (o *office) matter(number string, who core.Contact, fields ...string) string {
	m := core.Matter{DisplayNumber: number, Description: "Purchase", CustomFields: []core.CustomField{
		{Name: "LAW FIRM TELEPHONE", Value: "(555) 010-0142"}}}
	for i := 0; i < len(fields); i += 2 {
		m.CustomFields = append(m.CustomFields, core.CustomField{Name: fields[i], Value: fields[i+1]})
	}
	id := o.clio.AddMatter(m)
	o.clio.AddRelatedContact(id, who)
	return id
}

// task adds a task in Clio, or changes one when it has an id.
func (o *office) task(id, matterID, name string, due core.Date) string {
	return o.clio.AddTask(core.Task{ProviderID: id, MatterProviderID: matterID, Name: name, DueDate: &due,
		Description: "Internal: owes $4,200", AssigneeID: "5", AssigneeName: "Jordan Lee"})
}

type followUp struct {
	who                  core.Contact
	matter, task, thread string
	name                 string // the task's
}

// followUp adds a matter with a follow-up task due today, and the conversation in which the firm
// asked for the item on each of these days, counted back from the date.
func (o *office) followUp(date, number string, who core.Contact, item string, daysAgo ...int) followUp {
	return o.followUpIn(o.mailbox, date, number, who, item, daysAgo...)
}

func (o *office) followUpIn(mailbox *gmailfake.Server, date, number string, who core.Contact, item string, daysAgo ...int) followUp {
	o.t.Helper()
	role := strings.ToLower(who.Role)
	if who.IsClient {
		role = "client"
	}
	day := core.MustDate(date)
	f := followUp{who: who, matter: o.matter(number, who), name: "Follow up with " + role + " re: " + item, thread: mailbox.AddThread()}
	f.task = o.task("", f.matter, f.name, day)
	for _, n := range daysAgo {
		o.note(f.thread, o.address, address(who))
		mailbox.AddMessage(f.thread, gmailfake.Message{From: o.address, To: []core.Address{address(who)}, Subject: number + " closing",
			Text: "Please send the " + item + ".", Labels: []string{"SENT"}, SentAt: day.AddDays(-n).At(10, 0, newYork)})
	}
	return f
}

func address(c core.Contact) core.Address { return core.Address{Name: c.Name, Email: c.Email} }

func (o *office) note(thread string, who ...core.Address) {
	for _, a := range who {
		o.parties[thread] = append(o.parties[thread], strings.ToLower(a.Email))
	}
}

// receives puts a verified message from outside into the mailbox now and returns its id.
func (o *office) receives(thread string, from core.Contact, text string) string {
	return o.receivesMessage(thread, gmailfake.Message{From: address(from), Text: text, Headers: testkit.Verified(address(from))})
}

// receivesMessage puts a message as given into the mailbox now.
func (o *office) receivesMessage(thread string, m gmailfake.Message) string {
	if m.To == nil {
		m.To = []core.Address{o.address}
	}
	if m.Subject == "" {
		m.Subject = "Closing"
	}
	o.note(thread, append(slices.Clone(m.To), m.From)...)
	return o.mailbox.AddMessage(thread, m)
}

// says gives the AI these answers next. The requests it received before are forgotten.
func (o *office) says(answers ...aifake.Answer) {
	o.ai = aifake.New(answers...)
	o.aiDoor.mu.Lock()
	defer o.aiDoor.mu.Unlock()
	o.aiDoor.next = o.ai
}

// unsure is an AI's answer to the message that a person has to check.
func unsure(messageID string) aifake.Answer {
	body, _ := json.Marshal(map[string]any{"evidence": []string{messageID}, "reason": "As read.", "enough_context": true,
		"text": "Thank you, we have received your email.", "missing_or_conflicting": []string{"closing date"}, "confidence": 0.4,
		"requires_human_review": false})
	return aifake.Answer{Content: string(body)}
}

// aiSaw reports whether any request to the AI held the text.
func (o *office) aiSaw(text string) bool {
	return slices.ContainsFunc(o.ai.Requests(), func(r aifake.Request) bool { return strings.Contains(r.Body, text) })
}

// drafts returns the drafts in the mailbox. Whatever the test is about, every draft must have
// the firm's format (PRD FR-12).
func (o *office) drafts() []gmailfake.Draft {
	o.t.Helper()
	return o.draftsIn(o.mailbox)
}

func (o *office) draftsIn(mailbox *gmailfake.Server) []gmailfake.Draft {
	o.t.Helper()
	list := mailbox.Drafts()
	for _, d := range list {
		ending := "\n\nRegards,\n" + o.signOff + "\n\n" + o.footer
		body := strings.TrimSpace(strings.ReplaceAll(d.Body, "\r\n", "\n"))
		if !strings.HasPrefix(body, "Dear ") || !strings.HasSuffix(body, ending) || strings.Count(body, "Regards,") != 1 {
			o.t.Errorf("a draft does not have the firm's format:\n%s", body)
		}
		if len(d.To) == 0 || len(o.parties[d.ThreadID]) == 0 {
			o.t.Errorf("a draft has no recipient, or is in a conversation of its own: %+v", d)
		}
		for _, to := range slices.Concat(d.To, d.Cc) {
			if !slices.Contains(o.parties[d.ThreadID], strings.ToLower(to.Email)) {
				o.t.Errorf("a draft goes to %s, who is not in the conversation", to.Email)
			}
		}
	}
	return list
}

// draftIn returns the only draft of a conversation, which must carry this label.
func (o *office) draftIn(thread, label string) gmailfake.Draft {
	o.t.Helper()
	var found []gmailfake.Draft
	for _, d := range o.drafts() {
		if d.ThreadID == thread {
			found = append(found, d)
		}
	}
	if len(found) != 1 {
		o.t.Fatalf("%d drafts in the conversation, want 1", len(found))
	}
	if got := o.labelsOf(o.mailbox, found[0]); !slices.Equal(got, []string{label}) {
		o.t.Errorf("the draft has the labels %q, want only %q", got, label)
	}
	return found[0]
}

// labelsOf returns which of our two labels a draft has. Gmail takes no label on a draft itself:
// it is on the message that the draft answers.
func (o *office) labelsOf(mailbox *gmailfake.Server, d gmailfake.Draft) (ours []string) {
	answered := strings.TrimSuffix(strings.TrimPrefix(d.InReplyTo, "<"), "@mail.example.com>")
	for _, l := range mailbox.MessageLabels(answered) {
		if l == taskLabel || l == mailLabel {
			ours = append(ours, l)
		}
	}
	return ours
}

// personEdits changes a draft in Gmail, as someone at the firm does there.
func (o *office) personEdits(d gmailfake.Draft, sentence string) {
	o.t.Helper()
	ctx := context.Background()
	mailbox, err := o.conns.Gmail(ctx, o.id, o.mailboxID)
	if err != nil {
		o.t.Fatal(err)
	}
	thread, err := mailbox.Thread(ctx, d.ThreadID)
	if err != nil {
		o.t.Fatal(err)
	}
	for _, m := range thread.Messages {
		if m.MessageIDHeader == d.InReplyTo {
			_, err = mailbox.UpdateDraft(ctx, d.ID, m, d.To, d.Cc, o.letter("Dear Counsel,", sentence))
			if err != nil {
				o.t.Fatal(err)
			}
			return
		}
	}
	o.t.Fatal("the draft answers no message")
}

// sends is a person at the firm sending a draft in Gmail: the draft goes, and a sent message comes.
func (o *office) sends(thread string, to core.Contact, text, draftID string) {
	o.t.Helper()
	mailbox, err := o.conns.Gmail(context.Background(), o.id, o.mailboxID)
	if err == nil {
		err = mailbox.DeleteDraft(context.Background(), draftID)
	}
	if err != nil {
		o.t.Fatal(err)
	}
	o.mailbox.AddMessage(thread, gmailfake.Message{From: o.address, To: []core.Address{address(to)}, Subject: "Closing",
		Text: text, Labels: []string{"SENT"}})
}

func (o *office) letter(greeting, sentence string) string {
	return greeting + "\n\n" + sentence + "\n\nRegards,\n" + o.signOff + "\n\n" + o.footer
}

// ---- The API, as the web app's server calls it ----

// form is a request with files, as the web app's server sends it.
type form struct{ contentType, body string }

func (s *system) call(email, method, path string, body any) (int, []byte) {
	s.t.Helper()
	server := &api.Server{Pool: s.world.DB.App, Log: quiet, Clock: s.world.Clock, Connectors: s.conns, Auth: s.auth, Box: s.world.Box,
		AIOptions: ai.Options{AllowPrivateAddresses: true}, Queue: s.queue}
	if s.auth == nil {
		server.Config = config.Config{DevLogin: email}
	}
	var content io.Reader = http.NoBody
	files, withFiles := body.(form)
	if withFiles {
		content = strings.NewReader(files.body)
	} else if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			s.t.Fatal(err)
		}
		content = bytes.NewReader(encoded)
	}
	r := httptest.NewRequest(method, path, content)
	r.Host = "localhost:8080"
	if withFiles {
		r.Header.Set("Content-Type", files.contentType)
		r.Header.Set("X-Lexora-Files", "1")
	} else if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if token := s.tokens[email]; token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, r)
	return w.Code, w.Body.Bytes()
}

// want sends a request and checks the status, and the error's code when one is given.
func (s *system) want(status int, code, email, method, path string, body any) []byte {
	s.t.Helper()
	got, answer := s.call(email, method, path, body)
	var e struct{ Error struct{ Code string } }
	if status >= 400 {
		_ = json.Unmarshal(answer, &e)
	}
	if got != status || code != "" && e.Error.Code != code {
		s.t.Errorf("%s %s as %q: %d %s; want %d %s", method, path, email, got, answer, status, code)
	}
	return answer
}

func (s *system) read(email, path string, into any) {
	s.t.Helper()
	status, answer := s.call(email, "GET", path, nil)
	if status != 200 {
		s.t.Fatalf("GET %s as %q: %d %s", path, email, status, answer)
	}
	if err := json.Unmarshal(answer, into); err != nil {
		s.t.Fatal(err)
	}
}

// report is today's report, as a staff member reads it.
func (o *office) report() core.DailyReport { o.t.Helper(); return o.reportOf(o.today().String()) }

func (o *office) reportOf(date string) (r core.DailyReport) {
	o.t.Helper()
	o.read(o.staff, "/v1/daily-report?date="+date, &r)
	return r
}

type reviewItem struct {
	ID, Kind, Title, Reason     string
	Matter, Person, Label, Task *string
	Draft, InstructionVersion   *string
	Thread                      []struct {
		ID, From, Body string
		FromFirm       bool
	}
	Candidates []struct {
		ID, Matter, Evidence string
		Confidence           float64
	}
	ProposedChange *struct{ Summary string }
}

// items lists what waits for a person, newest first.
func (o *office) items() (list []reviewItem) {
	o.t.Helper()
	o.read(o.staff, "/v1/review-items", &list)
	return list
}

func (o *office) item(id string) (i reviewItem) {
	o.t.Helper()
	o.read(o.staff, "/v1/review-items/"+id, &i)
	return i
}

// onlyItem returns the one waiting item of a kind.
func (o *office) onlyItem(kind string) reviewItem {
	o.t.Helper()
	var found []reviewItem
	for _, i := range o.items() {
		if i.Kind == kind {
			found = append(found, i)
		}
	}
	if len(found) != 1 {
		o.t.Fatalf("%d items of the kind %s wait, want 1: %+v", len(found), kind, o.items())
	}
	return o.item(found[0].ID)
}

func (o *office) decide(id string, decision map[string]string) {
	o.t.Helper()
	o.want(204, "", o.staff, "POST", "/v1/review-items/"+id+"/decision", decision)
}

type auditEvent struct{ Actor, Event, Resource, Details string }

// story is the audit log, oldest first.
func (o *office) story() (events []auditEvent) {
	o.t.Helper()
	o.read(o.admin, "/v1/audit-events", &events)
	slices.Reverse(events)
	return events
}

type failedJob struct{ ID, Kind, Target, LastError string }

func (o *office) failedJobs() (jobs []failedJob) {
	o.t.Helper()
	o.read(o.admin, "/v1/failed-jobs", &jobs)
	return jobs
}

type connection struct {
	ID, Provider, Name, Status string
	Note                       *string
	IsDefault                  bool
}

func (o *office) connections() []connection {
	o.t.Helper()
	var answer struct{ Connections []connection }
	o.read(o.admin, "/v1/connections", &answer)
	return answer.Connections
}

// letterFrom is a verified message received at an earlier time.
func letterFrom(o *office, from core.Contact, text, at string) gmailfake.Message {
	return gmailfake.Message{From: address(from), To: []core.Address{o.address}, Subject: "Re: closing", Text: text,
		Headers: testkit.Verified(address(from)), SentAt: moment(o.t, at)}
}
