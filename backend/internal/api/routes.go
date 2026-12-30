package api

import "net/http"

// route is one endpoint of the API.
type route struct {
	pattern string
	// stub is the contract file a GET answers with in stub mode. Actions have no stub and
	// answer "204 No Content".
	stub string
	// adminOnly endpoints are refused for staff.
	adminOnly bool
	// public endpoints are for someone who is not signed in yet.
	public bool
	// beforeJoining endpoints also answer someone who has not accepted their firm yet.
	beforeJoining bool
	// handler answers from the database. Build it with Server.get or Server.act.
	handler http.HandlerFunc
}

// routes lists every endpoint the web app uses.
//
// This list is the agreement between the API and the web app:
//
//   - A GET answers 200 with JSON in the shape of its file in backend/contract.
//   - Every other request is an action. Its body, when it has one, is JSON, and is sent as
//     Content-Type: application/json. It answers 204 with no body, and the web app then asks
//     again for what it shows. Those that begin or finish a sign-in, begin a connection or
//     list a provider's models answer 200 with JSON in the shape of their contract file instead.
//   - Only the web app's server calls the API, never a browser. It says who is asking with
//     "Authorization: Bearer <session token>".
//   - An error answers with errorBody: {"error": {"code", "message", "fields"}}. The message
//     is written for the person using the web app. Statuses: 400 the request cannot be read,
//     401 not_signed_in, 403 administrators_only (or confirm_firm: the person
//     has not accepted their firm yet; or cross_site, wrong_host: see guard.go), 404 not_found, 409 the record is no longer
//     in a state that allows this, 415 the body is not JSON, 422 invalid (fields names each wrong form field, by its
//     JSON name), 503 a connected service cannot be reached.
//   - Times are RFC 3339 in UTC. Dates are YYYY-MM-DD. Text that came from an email or from
//     Clio is plain text and is shown as plain text.
func (s *Server) routes() []route {
	return []route{
		// Sign-in with Google. "flow" is opaque: the web app keeps it in a cookie of the browser
		// that started, and returns it with Google's answer.
		//
		// Body: {"to": "/dashboard/review"}, a path on the web app to end on; anything else is a
		// 422 with code "invalid_destination". 409 not_configured where sign-in is off.
		{pattern: "POST /v1/sign-in/start", stub: "authorization.json", public: true, handler: s.answer(s.startSignIn)},
		// Body: {"code", "state", "flow"}. 400 expired: start again. 403 not_allowed: this Google
		// account may not sign in. 503 provider_unavailable.
		{pattern: "POST /v1/sign-in/finish", stub: "session.json", public: true, handler: s.answer(s.finishSignIn)},
		// Sign-in with an email address and a password, beside Google. An administrator gives a
		// person their first password (PUT /v1/users/{id}/password); nobody signs up.
		//
		// Body: {"email", "password", "to"}. 403 wrong_password, with the same words for an unknown
		// address, a person without a password, a wrong password and a locked address: after 5
		// wrong passwords in a row an address is locked for 15 minutes. 422 invalid_destination.
		// 409 not_configured where sign-in is off.
		{pattern: "POST /v1/sign-in/password", stub: "session.json", public: true, handler: s.answer(s.signInWithPassword)},
		{pattern: "POST /v1/sign-out", beforeJoining: true, handler: s.act(s.signOut)},

		// mustConfirmFirm is true until the person has accepted the firm. Until then every other
		// request but signing out is a 403 with code "confirm_firm". addedBy is the administrator who
		// added them, and empty for a firm's first administrator, or once the firm is accepted.
		// allMailboxes is false for a staff member whom an administrator limited to chosen mailboxes.
		// hasPassword is whether the person can sign in with a password, and so change it.
		{pattern: "GET /v1/me", stub: "me.json", beforeJoining: true, handler: s.get(s.whoAmI)},
		// The person replaces their own password. Body: {"current", "password"}. 422 on current
		// when it is not their password (a wrong try, counted like one at sign-in), and on
		// password when it is not 10 to 72 characters. Their other sessions end.
		{pattern: "PUT /v1/me/password", handler: s.act(s.changePassword)},
		// The signed-in person accepts the firm they were added to. Declining is signing out.
		// An answer from a session that began with a password holds until the person first signs
		// in with Google: they are then asked again, and a password session that answers for them
		// gets 409 confirm_with_google.
		{pattern: "POST /v1/me/accept-firm", beforeJoining: true, handler: s.act(s.acceptFirm)},

		// Staff screens.

		// The Gmail mailboxes that the person may see the work of, the default mailbox first:
		// what the mailbox switcher shows. An administrator can limit a staff member to chosen
		// mailboxes (PUT /v1/users/{id}/mailboxes). The daily report and the review items hold
		// the share of those mailboxes only. They take ?mailbox=<id of one of them> and then
		// answer with that mailbox's share; an id that is not such a mailbox is a 404, and so is
		// a review item of a mailbox the person may not see.
		{pattern: "GET /v1/mailboxes", stub: "mailboxes.json", handler: s.get(s.mailboxes)},
		// ?date=YYYY-MM-DD picks a day; without it, the latest run. Before any run has
		// finished: 404 with code "no_report". Every line names its mailbox in mailboxId, and
		// "mailboxes" holds each mailbox's counts. With ?mailbox= the counts are that mailbox's,
		// except tasksRetrieved, which is always the whole firm's.
		{pattern: "GET /v1/daily-report", stub: "daily-report.json", handler: s.get(s.dailyReport)},
		// The items waiting for a person, newest first. Each has the same shape as one item.
		// mailboxId is null for an item that names no mailbox; ?mailbox= counts such an item to
		// the default mailbox.
		{pattern: "GET /v1/review-items", stub: "review-items.json", handler: s.get(s.reviewItems)},
		// {id} is the id shown to people, such as R-1042.
		{pattern: "GET /v1/review-items/{id}", stub: "review-item.json", handler: s.get(s.reviewItem)},
		// Body: {"action": "...", "draft": "edited text", "candidateId": "cand-1"}
		// The action must fit the item's kind, or the answer is 422:
		//   clio_change    approve | reject
		//   draft_check    approve (draft, when given, replaces the draft's text) | reject
		//   unclear_match  match (candidateId required) | no_match
		//   manual         reviewed
		// An item that is no longer pending answers 409 with code "already_decided".
		{pattern: "POST /v1/review-items/{id}/decision", handler: s.act(s.decide)},

		// The matters with two or more email conversations (PRD FR-17): who is in them and when,
		// no email text. The ones that most look like one conversation that was split come first
		// (confidence "high", "medium", "low"). Closed and dead matters are left out. It takes
		// ?mailbox=<id> as the daily report does: threads then counts the conversations of that
		// mailbox, and hidden the others. A person who is limited to mailboxes never gets more
		// than a count of what lies in the others.
		{pattern: "GET /v1/conversations", stub: "conversations.json", handler: s.get(s.conversations)},
		// One such matter, by our id of it, with its conversations and their emails, read from
		// Gmail for this answer. Each email of the firm says who sent it (sentBy). unavailable
		// says why a conversation's emails are missing. 404 for a matter that has no two
		// conversations, or none in a mailbox the person may see.
		{pattern: "GET /v1/conversations/{id}", stub: "conversation.json", handler: s.get(s.conversation)},
		// Body: {"action", "conversations"}. action is "reviewed", "keep_separate", "reopen", or
		// "not_related" with the ids of the conversations that are not this matter's: those
		// leave the matter for good. A matter that was reviewed or kept separate is open again
		// when another conversation joins it. 422 on action or conversations.
		{pattern: "POST /v1/conversations/{id}/decision", handler: s.act(s.decideConversation)},
		// Body: {"conversations": ["<id>", ...]}. Has the firm's AI write what these conversations
		// of the matter say, for the firm's own staff. The answer comes later, as "context" of
		// GET /v1/conversations/{id}: state "writing", then "ready" or "failed". 422 on
		// conversations.
		{pattern: "POST /v1/conversations/{id}/context", handler: s.act(s.askForContext)},
		// Body: {"conversations", "to", "cc", "subject", "text", "mailboxId"}. One new conversation
		// with people of the matter's conversations: the system creates its email as a draft in
		// that mailbox, during business hours, and sends nothing. A person sends the draft from
		// Gmail; deleting it there ends the request. to and cc take only addresses that are in
		// the named conversations. The firm's closing and footer are added to text. The matter's
		// status becomes "consolidation_requested", and "consolidation_completed" once the
		// draft was sent. 409 already_requested while a draft waits. 422 names each wrong field.
		{pattern: "POST /v1/conversations/{id}/new-thread", handler: s.act(s.startNewThread)},

		// Administrator screens.

		{pattern: "GET /v1/connections", stub: "connections.json", adminOnly: true, handler: s.get(s.connections)},
		// Withdraws the access at Google or Clio when it can, and erases the saved tokens. 409
		// stand_in where the demo or a trial put a stand-in in the place of that service.
		{pattern: "POST /v1/connections/{id}/disconnect", adminOnly: true, handler: s.act(s.disconnect)},
		// Begins connecting or reconnecting an account, like sign-in/start. 409 not_configured, or
		// stand_in where the demo or a trial put a stand-in in the place of that service.
		{pattern: "POST /v1/connections/{id}/authorize", stub: "authorization.json", adminOnly: true, handler: s.answer(s.startConnect)},
		// Body: {"code", "state", "flow"}. It must come from the session that started it, or the
		// answer is 400 expired. 409: access_not_granted, wrong_account (a reconnect with another
		// mailbox), already_connected (that mailbox is on another card), clio_permissions (the
		// Clio application lacks a permission). 503 provider_unavailable.
		{pattern: "POST /v1/connections/finish", adminOnly: true, handler: s.act(s.finishConnect)},
		// Adds a Gmail mailbox that is not connected yet. A firm's first one is its default mailbox.
		// Body: {"name"}. 422 on name when another mailbox has it.
		{pattern: "POST /v1/connections", adminOnly: true, handler: s.act(s.addMailbox)},
		// Renames a mailbox. Clio cannot be renamed: 404. Body: {"name"}
		{pattern: "PUT /v1/connections/{id}/name", adminOnly: true, handler: s.act(s.renameMailbox)},
		// Makes this the default mailbox: the one that reminders are written in for every matter
		// that no other mailbox handles. 409 not_connected.
		{pattern: "POST /v1/connections/{id}/make-default", adminOnly: true, handler: s.act(s.makeDefault)},
		// Which matters this mailbox handles: those with Yes in one of these Clio matter fields.
		// Their follow-up reminders are written in this mailbox, a bank closing's too. Body:
		// {"fields": ["BANK CLOSING"]}; an empty list handles none. 422 on fields when another
		// mailbox has one of them. Clio: 404.
		{pattern: "PUT /v1/connections/{id}/matters", adminOnly: true, handler: s.act(s.saveMatters)},
		// Automatic sending from this mailbox (PRD FR-09): whether the system sends the reminders
		// it wrote in it and the answers to email that arrived in it, where it otherwise leaves a
		// draft for staff to send. Both are off until an administrator switches them on. Body:
		// {"reminders": true} or {"answers": false} or both; a switch that is left out keeps its
		// value. Clio: 404.
		{pattern: "PUT /v1/connections/{id}/sending", adminOnly: true, handler: s.act(s.saveSending)},
		// Deletes a mailbox that is not connected, with everything that is kept about it: its
		// review items, noted emails, conversations, follow-ups and reminder history, its lines in
		// the stored daily reports, and the record of what was done in it. Nothing is changed in
		// Gmail. canRemove in GET /v1/connections says whether it may go. 409: connected, or
		// is_default while another mailbox is connected.
		{pattern: "DELETE /v1/connections/{id}", adminOnly: true, handler: s.act(s.removeMailbox)},
		// Creates a missing Gmail label. Body: {"mailbox": "closings@example.com", "label": "Email Replies"}
		{pattern: "POST /v1/gmail-labels", adminOnly: true, handler: s.act(s.createLabel)},

		{pattern: "GET /v1/settings", stub: "settings.json", adminOnly: true, handler: s.get(s.settings)},
		// Body: {"provider", "endpoint", "model", "apiKey", "timeoutSeconds", "contextTokens",
		// "concurrentJobs"}. The key is never returned: GET /v1/settings gives apiKey "" and
		// hasSavedKey.
		//
		// An empty apiKey keeps the saved key only while provider and endpoint stay as saved.
		// When either changes, the saved key is discarded, so a stored key can never be sent
		// to a new address. A cloud provider then needs its key typed again (422 on apiKey),
		// and a local one runs without a key.
		{pattern: "PUT /v1/settings/ai", adminOnly: true, handler: s.act(s.saveAI)},
		// The models of the provider in the form, for the administrator to choose from; group is
		// the model's maker where a provider has several. Body: {"provider", "endpoint", "apiKey"}.
		// An empty apiKey uses the saved key under the rule above. Nothing is saved, and no firm
		// data is sent. 422 on apiKey when the provider wants a key first. 409 no_model_list: this
		// provider has no list. 503 provider_unavailable.
		{pattern: "POST /v1/settings/ai/models", stub: "ai-models.json", adminOnly: true, handler: s.answer(s.aiModels)},
		// Asks the model in the form one small question, before anything is saved. Body: as PUT
		// /v1/settings/ai. 204: the address, the key and the model work, and the model answers
		// in the fixed form the product needs. 422 names the field at fault. 503
		// provider_unavailable. No firm data is sent.
		{pattern: "POST /v1/settings/ai/check", adminOnly: true, handler: s.act(s.checkAI)},
		// Starts the evaluation set against the saved provider, as a background job. GET
		// /v1/settings gives aiEvaluations: the latest run and the latest finished one, newest
		// first. "current" is false once the provider, address or model is changed. 409:
		// already_running, not_configured.
		{pattern: "POST /v1/settings/ai/evaluation", adminOnly: true, handler: s.act(s.startEvaluation)},
		// Body: the "clio" object of GET /v1/settings. An empty field name means the firm does
		// not use that field. gmailPollSeconds is 60 to 3600.
		{pattern: "PUT /v1/settings/clio", adminOnly: true, handler: s.act(s.saveClio)},
		// Body: {"timezone", "opensAt", "closesAt", "days"}
		{pattern: "PUT /v1/settings/business-hours", adminOnly: true, handler: s.act(s.saveBusinessHours)},
		// Body: {"signOffLine", "footer", "followUpTaskRule", "reminderDays"}. reminderDays is how
		// many reminder days pass before a call task replaces the next reminder, from 1 to 10.
		{pattern: "PUT /v1/settings/email-format", adminOnly: true, handler: s.act(s.saveEmailFormat)},
		// Deletes the firm's work: the daily reports, review items, follow-ups, noted emails,
		// conversations, our copy of Clio, the record of what was done, and the audit log, which
		// then holds one line about the reset. Users, settings and connections stay. Automatic
		// sending is switched off for every mailbox. Nothing is changed in Gmail or Clio, and it
		// cannot be undone. No body.
		{pattern: "POST /v1/settings/reset-data", adminOnly: true, handler: s.act(s.resetData)},
		// Saves the text as the next version. It is not active until it is activated.
		// Body: {"text": "..."}
		{pattern: "POST /v1/instructions", adminOnly: true, handler: s.act(s.addInstructions)},
		// {version} is the version as shown, such as v4.
		{pattern: "POST /v1/instructions/{version}/activate", adminOnly: true, handler: s.act(s.activateInstructions)},

		{pattern: "GET /v1/users", stub: "users.json", adminOnly: true, handler: s.get(s.users)},
		// Body: {"name", "email", "role"}. An address belongs to one firm: 422 on email when a
		// user anywhere has it. The person can sign in with Google at once, and is then
		// asked to accept the firm; no email is sent.
		{pattern: "POST /v1/users", adminOnly: true, handler: s.act(s.addUser)},
		// Ends the person's sessions too. 409 with code "yourself" or "last_administrator".
		{pattern: "DELETE /v1/users/{id}", adminOnly: true, handler: s.act(s.removeUser)},
		// Signs the person out. Body: {"role": "administrator" | "staff"}. Removing the last administrator answers
		// 409 with code "last_administrator".
		{pattern: "PUT /v1/users/{id}/role", adminOnly: true, handler: s.act(s.changeRole)},
		// Gives the person a password, their first or a new one, and lifts a lock. It signs them
		// out, unless the administrator set their own. Body: {"password"}, 10 to 72 characters.
		// The password is in no answer, log or audit record.
		{pattern: "PUT /v1/users/{id}/password", adminOnly: true, handler: s.act(s.setPassword)},
		// Which mailboxes a staff member sees the work of: the daily report, the review queue
		// and each review item then hold those mailboxes' share only, and the rest is a 404 for
		// them. Body: {"all": true, "mailboxes": []} for every mailbox, or {"all": false,
		// "mailboxes": ["<id>", ...]}. Administrators always see every mailbox: 422 on all.
		// 422 on mailboxes for an id that is not a Gmail mailbox of the firm.
		{pattern: "PUT /v1/users/{id}/mailboxes", adminOnly: true, handler: s.act(s.setMailboxes)},

		// The latest 500 events, newest first.
		{pattern: "GET /v1/audit-events", stub: "audit-events.json", adminOnly: true, handler: s.get(s.auditEvents)},
		{pattern: "GET /v1/failed-jobs", stub: "failed-jobs.json", adminOnly: true, handler: s.get(s.failedJobs)},
		// {id} is the id shown to people, such as J-20866.
		{pattern: "POST /v1/failed-jobs/{id}/replay", adminOnly: true, handler: s.act(s.replayJob)},
	}
}
