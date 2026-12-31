package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"luxora/backend/internal/config"
	"luxora/backend/internal/testkit"
)

const absent = "00000000-0000-4000-8000-000000000000"

// forms is a request that is accepted, or refused only for the state of the record, for every
// action with a body. An action that is added to routes.go with a body belongs here.
var forms = map[string]string{
	"POST /v1/sign-in/start":               `{"to":"/dashboard"}`,
	"POST /v1/sign-in/finish":              `{"code":"c","state":"s","flow":"f"}`,
	"POST /v1/review-items/{id}/decision":  `{"action":"approve"}`,
	"POST /v1/conversations/{id}/decision": `{"action":"reviewed"}`,
	"POST /v1/conversations/{id}/context":  `{"conversations":["00000000-0000-4000-8000-000000000000"]}`,
	"POST /v1/conversations/{id}/new-thread": `{"conversations":["00000000-0000-4000-8000-000000000000"],"to":["dana@pike-law.example"],"cc":[],
		"subject":"One conversation","text":"Dear Counsel,","mailboxId":"00000000-0000-4000-8000-000000000000"}`,
	"POST /v1/bank-files":              `{"receivedOn":"2026-12-07","propertyAddress":"14 Example Street","client":"Dana Delgado","lender":"First Example Bank"}`,
	"PUT /v1/bank-files/{id}":          `{"status":"Hold","propertyAddress":"14 Example Street","version":1}`,
	"POST /v1/contacts":                `{"kind":"lead","name":"Website form","email":"forms@intake.example"}`,
	"PUT /v1/contacts/{id}":            `{"name":"Lee Pike","email":"lee@pike-law.example"}`,
	"PUT /v1/tasks/{id}/reminder":      `{"on":"2026-12-28"}`,
	"POST /v1/connections/finish":      `{"code":"c","state":"s","flow":"f"}`,
	"POST /v1/connections":             `{"name":"Bank"}`,
	"PUT /v1/connections/{id}/name":    `{"name":"Bank"}`,
	"PUT /v1/connections/{id}/matters": `{"fields":["BANK CLOSING"]}`,
	"PUT /v1/connections/{id}/sending": `{"reminders":false,"answers":false}`,
	"POST /v1/gmail-labels":            `{"mailbox":"closings@firm.example","label":"Email Replies"}`,
	"PUT /v1/settings/ai":              `{"provider":"local","endpoint":"http://ollama:11434/v1","model":"qwen","apiKey":"","timeoutSeconds":120,"contextTokens":16384,"concurrentJobs":1}`,
	"POST /v1/settings/ai/models":      `{"provider":"local","endpoint":"http://ollama:11434/v1","apiKey":""}`,
	"POST /v1/settings/ai/check":       `{"provider":"local","endpoint":"http://ollama:11434/v1","model":"qwen","apiKey":"","timeoutSeconds":120,"contextTokens":16384,"concurrentJobs":1}`,
	"PUT /v1/settings/clio":            `{"dead":"DEAD","attorneyRoles":["Seller Attorney"],"gmailPollSeconds":60}`,
	"PUT /v1/settings/business-hours":  `{"timezone":"America/Chicago","opensAt":"08:00","closesAt":"18:00","days":["mon"]}`,
	"PUT /v1/settings/email-format":    `{"signOffLine":"Example Law","footer":"","followUpTaskRule":"follow up","reminderDays":3}`,
	"POST /v1/instructions":            `{"text":"Be brief."}`,
	"POST /v1/users":                   `{"name":"Jo","email":"jo@firm.example","role":"staff"}`,
	"PUT /v1/users/{id}/role":          `{"role":"administrator"}`,
	"PUT /v1/users/{id}/password":      `{"password":"a-long-password"}`,
	"PUT /v1/me/password":              `{"current":"a-long-password","password":"another-long-one"}`,
	"POST /v1/sign-in/password":        `{"email":"jo@firm.example","password":"a-long-password","to":"/dashboard"}`,
	"PUT /v1/users/{id}/mailboxes":     `{"all":true,"mailboxes":[]}`,
}

// An id of another firm gets the same answer, to the letter, as an id that nobody has. Anything
// else would tell a firm which records exist elsewhere.
func TestAnotherFirmsIdLooksLikeNoId(t *testing.T) {
	o := newOffice(t)
	o.fill(t)
	stranger := o.signIn(t, otherAdmin)
	o.exec(t, "update instruction_versions set version = 77 where firm_id = $1", o.FirmID)
	bank := o.one(t, "insert into integrations (firm_id, provider, name) values ($1, 'gmail', 'Bank') returning id::text", o.FirmID)
	before := o.fingerprint(t)

	ask := func(method, path, body string) (int, string) {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+stranger)
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		o.handler.ServeHTTP(recorder, request)
		return recorder.Code, recorder.Body.String()
	}
	for _, rt := range (&Server{}).routes() {
		method, path, _ := strings.Cut(rt.pattern, " ")
		if !strings.Contains(path, "{") {
			continue
		}
		var theirs, nobodys string
		switch {
		case strings.HasPrefix(path, "/v1/review-items/"):
			theirs, nobodys = o.change, "R-999999"
		case strings.HasPrefix(path, "/v1/conversations/"):
			theirs, nobodys = o.matterID, absent
		case strings.HasPrefix(path, "/v1/bank-files/"):
			theirs, nobodys = o.one(t, "select id::text from bank_files where firm_id = $1", o.FirmID), absent
		case strings.HasPrefix(path, "/v1/email-alerts/"):
			theirs, nobodys = o.emailThread, absent
		case strings.HasPrefix(path, "/v1/contacts/"):
			theirs, nobodys = o.one(t, "select id::text from watched_contacts where firm_id = $1", o.FirmID), absent
		case strings.HasPrefix(path, "/v1/connections/"):
			theirs, nobodys = bank, absent
		case strings.HasPrefix(path, "/v1/users/"):
			theirs, nobodys = o.StaffID, absent
		case strings.HasPrefix(path, "/v1/instructions/"):
			theirs, nobodys = "v77", "v78"
		case strings.HasPrefix(path, "/v1/failed-jobs/"):
			theirs, nobodys = o.failJob(t, o.FirmID), "J-999999"
			before = o.fingerprint(t)
		case strings.HasPrefix(path, "/v1/tasks/"):
			theirs, nobodys = o.task, "999999999"
		case strings.HasPrefix(path, "/v1/matters/"):
			continue // Clio's id, asked of the asker's own Clio: TestTheClioScreensAreOneFirms
		default:
			t.Fatalf("%s: this test does not know what its id names", rt.pattern)
		}
		fill := func(id string) string { return strings.NewReplacer("{id}", id, "{version}", id).Replace(path) }
		t.Run(rt.pattern, func(t *testing.T) {
			status, answer := ask(method, fill(theirs), forms[rt.pattern])
			nobodyStatus, nobodyAnswer := ask(method, fill(nobodys), forms[rt.pattern])
			if status != 404 || !strings.Contains(answer, `"not_found"`) {
				t.Errorf("an id of another firm: %d %s", status, answer)
			}
			if nobodyStatus != status || nobodyAnswer != answer {
				t.Errorf("an id of nobody: %d %s, another firm's: %d %s", nobodyStatus, nobodyAnswer, status, answer)
			}
			for _, id := range []string{"x", "7", "R-", "J-1x", "v1.0", absent + "0", "%27"} { // no ids at all
				if badStatus, badAnswer := ask(method, fill(id), forms[rt.pattern]); badStatus != status || badAnswer != answer {
					t.Errorf("%q: %d %s", id, badStatus, badAnswer)
				}
			}
		})
	}

	// The two forms that name a record in their body.
	t.Run("the mailbox of a label", func(t *testing.T) {
		_, theirs := ask("POST", "/v1/gmail-labels", forms["POST /v1/gmail-labels"])
		status, nobodys := ask("POST", "/v1/gmail-labels", `{"mailbox":"nobody@nowhere.example","label":"Email Replies"}`)
		if status != 404 || theirs != nobodys {
			t.Errorf("%d %s, another firm's: %s", status, nobodys, theirs)
		}
	})
	t.Run("the address of a new user", func(t *testing.T) {
		_, theirs := ask("POST", "/v1/users", `{"name":"J","email":"`+testkit.StaffEmail+`","role":"staff"}`)
		status, own := ask("POST", "/v1/users", `{"name":"J","email":"`+otherAdmin+`","role":"staff"}`)
		if status != 422 || theirs != own {
			t.Errorf("an address of the own firm: %d %s, another firm's: %s", status, own, theirs)
		}
	})
	if after := o.fingerprint(t); after != before {
		t.Error("something changed")
	}
}

// A body that is not the JSON the endpoint takes is a 400 that says nothing about it, and changes
// nothing.
func TestEveryActionRefusesABodyItCannotRead(t *testing.T) {
	o := newOffice(t)
	o.fill(t)
	admin := o.signIn(t, testkit.AdminEmail)
	before := o.fingerprint(t)
	for pattern := range forms {
		method, path, _ := strings.Cut(pattern, " ")
		id := o.StaffID
		if strings.HasPrefix(path, "/v1/review-items") {
			id = o.change
		} else if strings.HasPrefix(path, "/v1/conversations") {
			id = o.matterID
		} else if strings.HasPrefix(path, "/v1/connections") {
			id = o.MailboxID
		}
		path = strings.Replace(path, "{id}", id, 1)
		t.Run(pattern, func(t *testing.T) {
			for _, body := range []string{"{", `[]`, `"private words"`, `{"private words":1}`} {
				if answer := o.send(t, 400, `"bad_request"`, admin, method, path, body); strings.Contains(answer, "private words") {
					t.Errorf("the answer quotes the body: %s", answer)
				}
			}
		})
	}
	if after := o.fingerprint(t); after != before {
		t.Error("something changed")
	}
	if strings.Contains(o.log.String(), "private words") {
		t.Error("the log quotes a body")
	}
}

// Each form names every field that is wrong, so that a person corrects them in one go.
func TestAnEmptyFormNamesEveryMissingField(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	before := s.fingerprint(t)
	for _, c := range []struct{ method, path, fields string }{
		{"POST", "/v1/users", "email name role"},
		{"PUT", "/v1/users/" + s.StaffID + "/role", "role"},
		{"PUT", "/v1/users/" + s.StaffID + "/mailboxes", "all mailboxes"},
		{"PUT", "/v1/settings/ai", "concurrentJobs contextTokens model provider timeoutSeconds"},
		{"POST", "/v1/settings/ai/check", "concurrentJobs contextTokens model provider timeoutSeconds"},
		{"POST", "/v1/settings/ai/models", "provider"},
		{"PUT", "/v1/settings/business-hours", "closesAt days opensAt timezone"},
		{"PUT", "/v1/settings/email-format", "followUpTaskRule reminderDays signOffLine"},
		{"PUT", "/v1/settings/clio", "attorneyRoles gmailPollSeconds"},
		{"POST", "/v1/instructions", "text"},
		{"POST", "/v1/connections", "name"},
		{"PUT", "/v1/connections/" + s.MailboxID + "/name", "name"},
		{"PUT", "/v1/connections/" + s.MailboxID + "/matters", "fields"},
		{"PUT", "/v1/connections/" + s.MailboxID + "/sending", "answers reminders"},
		{"POST", "/v1/gmail-labels", "label"},
		{"PUT", "/v1/tasks/" + s.task + "/reminder", "on"},
		{"POST", "/v1/review-items/" + s.change + "/decision", "action"},
		{"POST", "/v1/conversations/" + s.matterID + "/decision", "action"},
		{"POST", "/v1/conversations/" + s.matterID + "/context", "conversations"},
		{"POST", "/v1/conversations/" + s.matterID + "/new-thread", "conversations mailboxId subject text to"},
	} {
		t.Run(c.method+" "+c.path, func(t *testing.T) {
			status, answer := s.call(t, testkit.AdminEmail, c.method, c.path, "{}")
			var body errorBody
			if err := json.Unmarshal([]byte(answer), &body); err != nil {
				t.Fatal(err)
			}
			fields := strings.Join(slices.Sorted(maps.Keys(body.Error.Fields)), " ")
			if status != 422 || body.Error.Code != "invalid" || body.Error.Message == "" || fields != c.fields {
				t.Errorf("%d %s, want 422 on %s", status, answer, c.fields)
			}
			for field, message := range body.Error.Fields {
				if message == "" {
					t.Errorf("%s has no message", field)
				}
			}
		})
	}
	if after := s.fingerprint(t); after != before {
		t.Error("something changed")
	}
}

// What went wrong inside goes to the log, not to the person, and the log holds ids only.
func TestAnUnexpectedErrorIsNotShown(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	s.exec(t, `update review_items set payload = '["private words"]' where kind = 'manual'`)
	path := "/v1/review-items/" + s.manual
	for _, c := range []struct{ method, path, body string }{
		{"GET", path + "?private=query", ""},
		{"POST", path + "/decision", `{"action":"reviewed"}`},
	} {
		answer := s.want(t, 500, `"code":"internal","message":"Something went wrong. Try again in a moment."`, testkit.StaffEmail, c.method, c.path, c.body)
		if strings.Contains(answer, "payload") || strings.Contains(answer, "private") {
			t.Errorf("the answer: %s", answer)
		}
	}
	log := s.log.String()
	if !strings.Contains(log, "unreadable payload") || !strings.Contains(log, path) || !strings.Contains(log, "status=500") {
		t.Errorf("the log does not say what failed: %s", log)
	}
	if strings.Contains(log, "private") {
		t.Errorf("the log holds a query or a record: %s", log)
	}
	if status := s.one(t, "select status from review_items where kind = 'manual'"); status != "pending" {
		t.Errorf("the item is %s", status)
	}
}

func TestReadinessNeedsTheDatabase(t *testing.T) {
	s := newSite(t)
	server := &Server{Pool: s.DB.App, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Clock: s.Clock}
	get := func(path string) (int, string) {
		recorder := httptest.NewRecorder()
		server.Handler().ServeHTTP(recorder, httptest.NewRequest("GET", path, nil))
		return recorder.Code, recorder.Body.String()
	}
	if status, _ := get("/readyz"); status != 200 {
		t.Errorf("with a database: %d", status)
	}
	s.DB.App.Close()
	if status, body := get("/readyz"); status != 503 || !strings.Contains(body, `"database_unavailable"`) {
		t.Errorf("without one: %d %s", status, body)
	}
	if status, _ := get("/healthz"); status != 200 { // the program itself still runs
		t.Errorf("health without a database: %d", status)
	}
}

func TestAPanicIsAnswered(t *testing.T) {
	var log lockedBuffer
	server := &Server{Log: slog.New(slog.NewTextHandler(&log, nil))}
	handler := server.recoverAndLog(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("inside") }))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest("GET", "/v1/me", nil))
	if recorder.Code != 500 || !strings.Contains(recorder.Body.String(), `"internal"`) || strings.Contains(recorder.Body.String(), "inside") {
		t.Errorf("%d %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(log.String(), "status=500") {
		t.Errorf("log: %s", log.String())
	}
}

// The demo's web app calls the API by the name of its container.
func TestNamesAllowedForTheDevelopmentLogin(t *testing.T) {
	handler := testServer(config.Config{DevLogin: testkit.AdminEmail, DevLoginHosts: []string{"api"}}).Handler()
	for host, want := range map[string]int{"api:8080": 401, "API": 401, "api.evil.example": 403, "xapi": 403} { // 401: past the guard, no database
		request := httptest.NewRequest("GET", "/v1/me", nil)
		request.Host = host
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != want {
			t.Errorf("%s: %d, want %d", host, recorder.Code, want)
		}
	}
}
