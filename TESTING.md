# Testing

How the product is tested, how to run the tests, and what is not tested. Last updated 25 December 2026.

Related documents: [PRD.md](PRD.md) sections 13 and 14 (what must hold), [TASKS.md](TASKS.md) section 3 (what must still be tried on real accounts), [SECURITY.md](SECURITY.md) (what was reviewed).

## Contents

1. [In short](#1-in-short)
2. [Run the tests](#2-run-the-tests)
3. [The levels](#3-the-levels)
4. [The stand-ins](#4-the-stand-ins)
5. [How a test controls time and jobs](#5-how-a-test-controls-time-and-jobs)
6. [The acceptance criteria](#6-the-acceptance-criteria)
7. [Checked by hand](#7-checked-by-hand)
8. [Not tested](#8-not-tested)
9. [Do the tests notice a fault?](#9-do-the-tests-notice-a-fault)
10. [Reviews](#10-reviews)
11. [Adding a test](#11-adding-a-test)

---

## 1. In short

- The backend has 795 test functions in 30 packages. With their sub-cases they run about 1,800 checks. They run the real code on a real PostgreSQL, with stand-in Gmail, Clio and AI servers and a clock that the test sets.
- The web app has 96 unit tests for its data shapes, forms, sign-in routes, proxy and Server Actions, and 60 browser tests that drive every screen in Chrome against a copy of the demo: 54 in the main run, 2 that need a copy of their own, and 4 for automatic sending.
- **The tests were themselves tested.** On 25 December 2026 a separate AI agent, which had written none of the code and none of the tests, broke the backend on purpose 324 times. The tests noticed 271 breaks at once. 43 breaks showed a hole, and each hole now has a test. 10 changed nothing that is promised. [Section 9](#9-do-the-tests-notice-a-fault) has the table.
- The tests ran 92.0% of the backend's statements when that was last measured, on 25 December before automatic sending was added (86.8% on 24 December). 7 of 811 functions were run by no test then (22 of 810 before). It has not been measured again since.
- **No automated test calls a real Google, Gmail, Clio or AI service.** The product ran once with real accounts, on 23 and 24 December 2026 ([section 7](#7-checked-by-hand)). What depends on how those services really behave and is still untried is in [TASKS.md](TASKS.md), section 3.
- **The AI's quality is not tested:** whether a reminder reads well, and whether a model judges a reply correctly. The tests check the form of an answer and what the system does with it.
- Last full runs, 25 December 2026, on the code with automatic sending and the OpenRouter provider: `scripts/go vet ./...` is clean. The whole backend passed three times in a row (`-count=3`) with the Go installed on the Windows machine, and once in the Linux container with the race detector on (30 packages, no data race). In `web/`, `npm run check` (one known warning), `npm test` and `npm run build` pass. The browser tests passed on fresh copies: 53 of 53 in the main run, 4 of 4 for automatic sending, 2 of 2 for the second part. No test is skipped. Three small changes came after those full runs, each run with its own tests only: a saved report is answered in today's shape (the API, contract and end-to-end packages), the label after an approved sending and two rules for answers (their packages), and the standard addresses in the AI provider form (lint, unit tests, build and the 14 browser tests of the Settings screen).

---

## 2. Run the tests

You need Docker for the test database. `scripts/go` uses the Go that is installed on the machine (1.27), and runs Go in a container on a machine without it. Run from the repository root.

```bash
scripts/dev-db up                          # the PostgreSQL container for tests; safe to repeat
scripts/go vet ./...
scripts/go test ./...                      # the whole backend, about two to three minutes
scripts/go test ./e2e/...                  # only the end-to-end tests
scripts/go test ./internal/followup/...    # one package
scripts/go test -run TestReplyTakesBackTheUnsentReminder ./internal/followup/
scripts/go test -count=1 ./...             # without the cache of earlier results
LUXORA_GO=docker scripts/go test -race ./...   # with the race detector, which needs a C compiler: in Docker
```

```bash
cd web
npm install
npm run check        # Biome: lint, format, import order. One known warning in src/lib/highlighter.tsx.
npm test             # Node's test runner
npm run build        # compiles and type-checks every screen; needs no API
```

The screens in a browser. Playwright drives the Chrome that is installed on the machine, so no browser is downloaded. The tests run against a throwaway copy of the demo with containers and data of its own (project `luxora-uitest`, port 3199), which can touch no other installation on the machine:

```bash
web/e2e/stack reset            # builds the current code and starts a fresh copy
cd web
npm run test:browser           # 53 tests, about five minutes

# What cannot share a copy with the rest: rejecting the call task, and a failed job. About eight minutes.
e2e/stack reset
LUXORA_E2E_SECOND_COPY=1 npx playwright test e2e/second-copy.spec.ts

# Automatic sending, with real sendings from the stand-in mailbox. About three minutes.
# "idle" starts the copy with its worker waiting: the test switches sending on first.
e2e/stack idle
LUXORA_E2E_SENDING=1 npx playwright test e2e/sending.spec.ts

e2e/stack down                 # stop the copy and delete its data
```

Every browser run needs a fresh copy: the tests approve the day's one call task, change settings and add users. A run that crosses midnight in New York fails.

Before work is called done, all of these pass: `scripts/go vet ./...`, `scripts/go test ./...`, `npm run check`, `npm test`, `npm run build`.

Each test that needs a database creates its own inside the shared container, so tests run in parallel and leave nothing behind. Do not stop the container `luxora-dev-db` while tests run.

---

## 3. The levels

| Level | Where | What it shows |
|---|---|---|
| **Rules** | `backend/internal/rules/` | The business rules as pure functions with table tests: due status, business hours with the daylight-saving days, who a task is about, finding a response, counting reminder days, remind or call, the email's format, matching an email to a matter, idempotency keys. No database and no network. |
| **Connectors** | `backend/internal/gmail/`, `clio/`, `ai/`, `auth/` | The real connector code against a stand-in HTTP server: paging, rate limits, expired history, revoked access, reading HTML mail safely, the sender check, the AI's answer checks, the guard on the AI address, sign-in and token storage. |
| **Shared core** | `db/`, `ledger/`, `secrets/`, `queue/`, `drafts/`, `connect/`, `config/`, `core/` | One firm cannot reach another firm's rows; every firm table is protected; an action outside the database is done once, also with many workers; encryption; a labelled draft is created once or not at all. |
| **Features** | `followup/`, `replies/`, `review/`, `sync/`, `api/`, `alerts/`, `evaluation/`, `standins/` | One feature at a time on a real database with `testkit`: a whole firm with stand-in Gmail, Clio and AI, real jobs in a real queue. |
| **Contract** | `backend/contract/`, `web/.../contract.test.mjs` | Each API answer has one JSON file. The API's answers and the web app's schemas are both checked against it. |
| **End to end** | `backend/e2e/` | Whole chains through the program's own wiring (`internal/app`) and the HTTP API, driven only from outside: mail, Clio, the clock, the scheduler's ticks and API requests. |
| **Web app** | `web/src/**/*.test.mjs` | Lint, the build (which type-checks every screen), and 89 unit tests: every contract file against its schema, the forms' rules, the proxy that sends a signed-out visitor to sign in, the sign-in and connect routes with their cookies, and that no Server Action lets a browser choose an API path or a cookie. |
| **Browser** | `web/e2e/` | 52 tests in Chrome against a copy of the demo: each screen loads and does its main action. The report and the queue, approving the call task once, an answer to a reply, connections, every settings form surviving a reload, users and the last administrator, the audit log, the keyboard, and that no control lacks a name. |
| **Demo** | `deploy/README.md` | The whole product in containers against stand-ins. Checked by eye. |

Tests per backend package (test functions; many hold several cases):

| Package | Tests | Package | Tests | Package | Tests |
|---|---|---|---|---|---|
| `followup` | 85 | `gmail` | 37 | `alerts` | 12 |
| `api` | 63 | `review` | 36 | `cmd/luxora` | 11 |
| `rules` | 50 | `ai` | 35 | `core` | 10 |
| `replies` | 48 | `clio` | 32 | `evaluation`, `config` | 8 each |
| `auth` | 43 | `db` | 17 | `connect` | 7 |
| `sync` | 42 | `drafts` | 13 | `seed` | 5 |
| `e2e` | 40 | `store`, `ledger` | 12 each | others | 22 |

Every API endpoint is asked signed out, as staff, as an administrator, with another firm's id and with a wrong body (`api/refusals_test.go`). Every table with firm data is checked from the other firm's side: it can be neither read, changed nor deleted (`db/separation_test.go`).

---

## 4. The stand-ins

A stand-in is a small HTTP server of our own that answers like the real service. The real connector code talks to it, so a test covers everything up to the provider's own behaviour.

| Stand-in | Package | Notes |
|---|---|---|
| Gmail | `backend/internal/gmail/gmailfake` | Conversations, history, search, drafts, labels. Stricter than Gmail where that catches our mistakes: it refuses a label on a draft, a raw message without CRLF line endings, and a search operator it does not know. It can fail the next requests, expire the history and revoke access. |
| Clio | `backend/internal/clio/cliofake` | Tasks, matters with custom fields, related contacts, notes, creating a task. It can page, limit the rate, fail and revoke access. |
| AI | `backend/internal/ai/aifake` | Answers the chat request. With no script it gives a valid, plausible answer. A test can script the next answers, invalid ones included. |
| Google sign-in | `backend/internal/auth/authfake` | The sign-in and consent steps of Google and Clio. |
| All three together | `backend/internal/standins` | The demo's servers, with an invented scenario that is new every day. For a trial with a real mailbox, `trial.go` serves Clio and the AI alone, with one matter. |

`testkit.New(t, now)` in `backend/internal/testkit` gives a test a whole firm: its own database, a mailbox, a Clio account, an AI provider, a clock, and the connections to them.

**What a stand-in cannot show:** how the real service behaves. The stand-ins were written from the providers' documentation by the same people who wrote the connectors. A wrong reading of the documentation is in both.

---

## 5. How a test controls time and jobs

- **The clock.** Code that depends on the time takes a `core.Clock`. A test sets it (`testkit.New(t, at)`) and moves it (`World.Clock.Advance`). The stand-in Gmail and Clio use the same clock.
- **Jobs.** `World.StartWorkers` runs the real job queue. `World.WaitForJobs` waits until nothing is left to do now. `World.RunWaitingJobsNow` lets jobs run that wait for a later moment, such as a retry.
- **The scheduler.** An end-to-end test inserts the scheduler's tick itself (`sync.TickArgs`) instead of waiting a minute.
- **The follow-up monitor** keeps two minutes between its last look at a follow-up and a look that arriving mail asks for. A test that lets mail arrive moves the clock by three minutes first. `arrives` in `followup/followup_test.go` shows how.
- **No sleeping and hoping.** A test waits by polling with a deadline.

---

## 6. The acceptance criteria

Each line of PRD section 13 (version 1.3) with the tests that check it. A name without a package is a test in `backend/e2e`. "Not automated" gives the reason. All of this is against stand-ins.

| Criterion | Checked by |
|---|---|
| Gmail can be connected using approved OAuth scopes, including permission to create drafts and apply labels. | TestANewFirmFromSignInToItsFirstReport; api.TestConnectingThroughTheAPI; auth.TestConnectingAndUsingGmail. All against a stand-in Google. Not automated: Google's own consent page and its approval of the scopes, which need a registered app and a real account. |
| New Gmail events are ingested and deduplicated. | TestAnyOtherEmail; TestTwoWorkersAndTwoTicksAtOnce; sync.TestMailboxCheck; sync.TestMessageReportedTwiceIsRecordedOnce; replies.TestSameMessageTwiceAndJobTwiceGiveOneDraft |
| Full thread context can be retrieved. | gmail.TestThreadAsPlainText; replies.TestLongConversation; api.TestAReviewItemShowsItsConversation |
| Missed Gmail events can be recovered through reconciliation. | TestStoppedInTheMiddle (mail that came while the program was down); TestSwitchedOffOvernight (a night with the program off, and a history position that expired); sync.TestExpiredHistoryLeadsToFullResync; sync.TestFailedCheckLosesNothing; gmail.TestExpiredHistoryThenFullResynchronisation |
| Clio tasks can be retrieved and paginated correctly. | clio.TestTasksDueByReadsEveryPage; clio.TestTask; sync.TestClioCopy |
| Associated matters can be retrieved where authorized. | clio.TestMattersInBatchesWithCustomFields; clio.TestRelatedContacts; followup.TestExcludedMattersAreSkippedAndCounted (a task whose matter Clio does not give) |
| The firm's custom-field locations and identifiers are verified. | Not automated: a person compares the names in Settings with the firm's real Clio account. That the names in Settings are the ones used is checked by TestTheFieldForDeadMattersIsRenamed and api.TestClioSettings. |
| Due-today and overdue classification passes timezone and daylight-saving tests. | rules.TestClassify; rules.TestBusinessHours; core.TestDate; TestAWeekendPasses (both changes of the clocks); TestTheDaysOnWhichTheClocksChange; TestAFirmInAnotherTimezone |
| Email-to-task matching shows evidence and handles ambiguity safely. | TestAnUnclearEmailWaitsForAMatter; rules.TestMatchEmail; rules.TestDecideMatch; replies.TestAmbiguousMatchWaitsForAPersonThenDraftsOnce |
| AI output follows the approved schema and is validated. | TestInvalidAnswersFromTheAIReachAPerson; TestARefusedAnswerIsExplainedAndAChangeInClioBringsTheFollowUpBack; ai.TestCheckFollowUp; ai.TestCheckReply; ai.TestTextRules; ai.TestSchemasArePortable |
| The firm's prompt/instruction version is recorded for each recommendation. | TestADayWithTheMonitor (a reminder, in the audit log); TestAnyOtherEmail (a review item); replies.TestClearMatchGivesOneLabelledDraftInTheConversation |
| Out-of-hours events are queued and not processed for normal actions. | TestAWeekendPasses; TestALookThatIsUnfinishedAtClosing; TestADayOnWhichTheFirmIsClosed; TestLongerHoursReleaseWhatWaits; replies.TestMessageOutsideHoursWaitsForTheOpening; review.TestAnApprovalOutsideBusinessHoursWaits |
| Staff can approve, edit, and reject recommendations. | TestAnyOtherEmail; TestADayWithTheMonitor; review.TestDraftDecisions; api.TestApprovingThroughTheAPI |
| Every external email is created as a labeled Gmail draft. It is sent automatically only for a firm whose administrator switched sending on, and then only when every check passed. | gmail.TestOnlyAnExistingDraftCanBeSent; drafts.TestOnlyThisPackageSends; TestEachSwitchSendsItsOwnKind; TestOneFirmSendsAndTheOtherDoesNot; followup.TestAReminderIsSentWhenSendingIsOn; replies.TestACleanAnswerIsSentWhenSendingIsOn; replies.TestWhatKeepsAnAnswerFromBeingSent; TestTheFormatOfEveryEmail |
| With sending switched off, nothing is sent: the product behaves as in version 1.3. | TestANewFirmDoesNotSend; followup.TestNothingIsSentUnlessTheFirmSwitchedItOn; replies.TestAnAnswerIsNotSentUnlessTheFirmSwitchedItOn; followup.TestADraftWrittenForStaffIsNeverSent; and every test written before version 1.4, which all run with sending off |
| An answer that the checks have a doubt about is never sent without a person's approval. | replies.TestAnAnswerWithADoubtIsSentOnlyWhenAPersonApprovesIt; replies.TestAnApprovalDoesNotSendWhatThePersonDidNotSee; TestAnApprovedAnswerGoesOutInTheMorning; TestMailThatCannotBeTrustedIsNotAnsweredBySending |
| Nothing is sent twice, outside business hours, or after a person changed the draft. | TestTwoWorkersSendOnce; TestStoppedAtTheMomentOfSending; TestNothingIsSentOnAClosedDay; drafts.TestSendOnce; drafts.TestConfirm; drafts.TestADraftWithOtherRecipientsOrAnAttachmentIsNotSent; drafts.TestTheDraftThatIsCheckedIsTheOneThatIsSent; drafts.TestTheSwitchAndTheHoursAreReadAtTheMomentOfSending |
| Automatic mail is never answered automatically, and at most one answer a day is sent automatically in one conversation. | TestNoEndlessExchangeWithAProgram; replies.TestAutomaticMailIsNotAnsweredByTheSystemItself; replies.TestOneAnswerADayIsSentInAConversation; replies.TestOneAddressGetsThreeAnswersADay; gmail.TestWhichMailIsAutomatic |
| Every external draft or sent message is labeled with either Task Draft (Clio) or Email Replies. | TestTheFormatOfEveryEmail; rules.TestLabelFor; drafts.TestCreateOnce |
| Task-driven external mail receives the Task Draft (Clio) label. | TestADayWithTheMonitor; TestTheFormatOfEveryEmail; followup.TestReminderIsALabelledReplyInTheThread |
| Incoming-email replies receive the Email Replies label. | TestAnyOtherEmail; TestAReplyToAFollowUp; replies.TestClearMatchGivesOneLabelledDraftInTheConversation |
| A draft or send is not treated as complete if the required label cannot be applied. | TestAFailedJobIsReplayed; followup.TestLabelNeverAppliedLeavesNoDraft; followup.TestMissingLabelIsAnErrorUntilTheLabelExists; replies.TestMissingLabelLeavesNoDraftAndIsReported; drafts.TestNothingIsLeftBehind |
| Clio updates require explicit authorization and approval. | TestADayWithTheMonitor; TestTwoFirmsOnOneInstallation; TestTheApproverLeavesOvernight; review.TestApprovingCreatesOneTask; review.TestSomeoneWhoMayNoLongerApprove |
| Duplicate actions are prevented. | TestStoppedInTheMiddle; TestTwoWorkersAndTwoTicksAtOnce; ledger.TestAnActionIsDoneOnce; ledger.TestManyWorkersOneAction; TestAnApprovalWhoseLastWriteFails; ledger.TestALateFailureDoesNotUndoASuccess |
| Failures, retries, and manual replays are observable. | TestAFailedJobIsReplayed; TestGmailAccessIsRevoked; TestTheAIIsUnreachableAndComesBack; TestAccessEndsAndIsGivenAgain; replies.TestUnavailableToolIsRetriedThenGivenToAPerson; alerts.TestEachConditionIsReportedOncePerDay |
| Audit records capture every approval and external action. | TestADayWithTheMonitor; TestAnyOtherEmail; TestAReplyToAFollowUp; review.TestApprovingCreatesOneTask; ledger.TestAnActionIsDoneOnce; db.TestAuditLogIsAppendOnly |
| A follow-up task whose person has replied gets no reminder. | TestADayWithTheMonitor; followup.TestPersonWhoRepliedGetsNoReminder; rules.TestDecide |
| A follow-up task gets no reminder when staff engaged that day. | TestADayWithTheMonitor; followup.TestStaffEngagementTodayMeansNoReminder; followup.TestEngagementThatCannotBeCheckedMeansNoReminder |
| At most one reminder is created per thread per day, and drafts are not counted as reminders. | TestAFollowUpThatDidNotChangeIsNotAnalysedAgain; TestStoppedInTheMiddle; followup.TestDraftIsNotAReminderDay; followup.TestTwoPeopleInOneThreadGetOneDraft |
| After three reminder days without a reply, one High-priority call task is created or proposed, and never duplicated. | TestADayWithTheMonitor; TestTwoWorkersAndTwoTicksAtOnce; followup.TestThreeReminderDaysGiveOneCallTaskProposal; TestFromTheFirstReminderToTheCall (six working days lived through) |
| Every AI-drafted email ends with "Regards," and the firm's sign-off line ("Baksh Law Closing" for the first firm), with no personal name after "Regards,". | TestTheFormatOfEveryEmail, and every test that reads o.drafts; rules.TestSalutationAndComposeEmail; rules.TestValidateSentences |
| The daily report is kept up to date through the day and reports tool failures as errors. | TestADayWithTheMonitor; TestAReplyToAFollowUp; TestClioIsDownAndComesBack; TestGmailAccessIsRevoked; TestTheReportKeepsWhatHappenedEarlierInTheDay; TestTheReportShowsThatTheCallTaskWasCreated |
| A follow-up is looked at again when an email arrives in its conversation, and within 15 minutes of a change to its task or matter in Clio. A follow-up that has not changed is not analysed again. | TestAReplyToAFollowUp; TestATaskThatFallsDueLaterIsPickedUpAtTheNextLook; TestACorrectionInClioIsPickedUpAtTheNextLook; TestAnAddressIsCorrectedInClio; TestATaskThatIsRenamedToAnotherPerson; TestAFollowUpThatDidNotChangeIsNotAnalysedAgain |
| A reply that arrives before staff have sent the reminder takes the unsent draft back and is reported as a response. | TestAReplyToAFollowUp; TestAReplyLeavesADraftThatAPersonChanged; followup.TestReplyTakesBackTheUnsentReminder |
| A test shows that one firm cannot read another firm's records. | TestTwoFirmsOnOneInstallation; TestWhatOneFirmChangesLeavesTheOtherAlone; db.TestOneFirmCannotReachAnotherFirmsRows; db.TestEveryFirmTableIsProtected; api.TestOneFirmCannotReachAnotherFirmsRecords |
| An administrator can switch the AI provider, and the change is in the audit log. | TestAnotherAIProviderIsChosenAndEvaluated; TestSettingsChangedWhileAnEmailWaits; api.TestAISettingsRules |
| The follow-up criteria above pass on each AI provider the firm may use. | Not automated: it needs the real models and their keys, and tests never call them. An administrator runs the evaluation set against the saved provider in Settings, or `luxora eval` does. That this works is checked by TestAnotherAIProviderIsChosenAndEvaluated, against a stand-in. |
| Staff can complete a full day in the web app without anyone touching the database. | In part: TestANewFirmFromSignInToItsFirstReport and TestADayWithTheMonitor do every step of the day through the API the web app calls. The screens themselves are driven by the browser tests in `web/e2e`, against the demo: the report, an approval, the answer to a reply, settings and users. |
| Security and privacy review is completed. | Not automated: it is a review by people. Tests that support it: TestMailThatCannotBeTrusted; TestTwoFirmsOnOneInstallation; auth.TestNothingIsKeptInTheClear; ai.TestUntrustedTextStaysInItsBlock. |

---

## 7. Checked by hand

Done on 23 and 24 December 2026 in the running demo (`docker compose --profile demo`), with a browser:

| Check | Result |
|---|---|
| The demo starts from nothing, and every screen loads with real data | Yes, seven screens. No errors in the worker's log. |
| The monitor's first look happens by itself within a minute of start | Yes. The daily report showed one reminder, one reply, one case of staff engaged, one matter left out, one proposed call task and one unclear task. |
| Approving the proposed call task in the browser creates it once | Yes. One task in the stand-in Clio, one ledger entry, one audit record. |
| The daily report follows the approval | Yes, since the fix of 24 December: two seconds after the approval the report said "Created", and the count card "1 created". |
| A changed AI setting is saved and survives a reload | Yes. |
| An email arrives (`/demo/reply`): the reminder is taken back, the answer is reported, a reply is drafted | Yes, 16 seconds after the reply in the last run. It can take about three minutes: up to one for the mailbox check, and two since the follow-up's last look. The audit log showed each step. |
| The web app refuses a request under another host name while the development login is on | Yes, 403. |
| In the demo, Connect and Disconnect say that the service is a stand-in, and change nothing | Yes. Before this, a stand-in could be disconnected and then never connected again. |
| The web app works at `http://127.0.0.1:3100`, the address of an installation without HTTPS | Yes, in Chrome: a secure cookie is kept there, a form returns to the page, and a button gets its answer. Sign-in itself was not tried there. |
| The Connections screen and the audit log no longer speak of a daily run | Yes. The Clio card says "Checked every 15 minutes during business hours", and the day's first check is listed under "Daily report". |

**With real accounts.** On 23 and 24 December 2026 the product ran on one PC with a real Google sign-in, one real Gmail mailbox, a Clio trial account with invented matters, and a small local model:

| Check | Result |
|---|---|
| Sign in with Google, connect Gmail, connect Clio | Yes. Connecting Clio now checks each permission and names a missing one. |
| The mailbox is checked every minute, also after the PC was off for a night | Yes. The containers came back by themselves. |
| Both Gmail labels are created | Yes. |
| A follow-up task in Clio becomes a labelled reminder draft in the right conversation | Yes. The local model needed about two minutes. |
| A follow-up without a conversation, and one with an unclear person | Reported as such, each with an item for a person. |
| The AI cannot be reached | Five tries, then an error in the report, an alert and an item for a person. Replayed from Failed jobs once it was back. |
| The other party's reply passes the sender check and is answered with a labelled draft | Yes. The answer's content was weak: a matter of the model. |
| Nothing is sent | Nothing was. |

The run found faults that no stand-in could show, among them a Clio application whose permissions had been cleared and a model that writes evidence ids with their quotes. They are fixed and have tests. [TASKS.md](TASKS.md), section 3, lists every line that was tried and every line that is still untried: custom fields, creating a task in the real Clio, withdrawn access, Bedrock and OpenAI.

**With a hosted model, and sending switched on.** On 28 December 2026 the installation on this PC ran with the same accounts and `openai/gpt-6.1-terra` through OpenRouter. The replies were written by hand in the second mailbox, all inside one conversation:

| Check | Result |
|---|---|
| New mail after three days off | 37 messages read in one check. 36 were skipped as unrelated. |
| A reply to a follow-up is read and reported | Yes, eight of eight, each summary right. The unsent reminder draft was removed at the first one. |
| A reply of 29,000 characters with its point at the end | Read in 5.5 seconds as a prompt of 7,952 tokens. The point was found. |
| Every AI call | 19 of 19 valid at the first attempt, 2.6 to 10.1 seconds. |
| A question the records cannot answer (has a courier arrived, has a deposit been received) | No answer written. An item for a person. |
| A question the conversation answers, sending off | A labelled draft. |
| The same with sending on | Sent by the system 14 seconds after the mailbox check found the email: to the other attorney only, the label on the sent message, one ledger entry, one audit record. |
| A second answer in that conversation the same day | Held with "The system already sent an answer in this conversation today". Approved on its screen and sent once. |
| A held draft that a person changed in Gmail (a blind copy added) | Not sent. The item closed with "The draft was changed in Gmail after this item was raised". |
| Older drafts in the same conversation | Stayed drafts. |
| Both sending switches after this round | Off. Two emails had been sent. |
| An answer held for a payment word, sending on | Held with both reasons that applied. Approved and sent once. |
| A fourth answer to the same address in 24 hours | Held: "The system has sent 3 answers to this address in the last 24 hours". |
| Custom fields created in Clio: text, multi-line text, checkbox, picklist | All read at the next look, 15 minutes later at most. |
| A matter with DEAD ticked | Its follow-up was skipped: "the matter's DEAD field is Yes". |
| Two new tasks, "with title company" and "with lender attorney" | "Unclear who" while the fields were empty; the person came from the field once it was filled. |
| "Which title company is handling the closing?" and "Who is the lender attorney?" | Each answered from the matter's field, held by the day's limits, approved and sent. |
| "Does your file hold any special instructions?" | No answer written; an item for a person. The staff note in SPECIAL INSTRUCTIONS was not given to the model. |
| Emails sent in the whole day | Five answers: one by the system itself, four after "Approve and send". No reminder was due. |

The day found three faults of our own, all fixed with tests. A genuine reply was refused as "sender could not be verified", because Gmail had put the start of a DKIM signature in quotes (`TestSenderIsAuthenticatedOnlyByGmailsOwnVerdict` in `internal/gmail/read_security_test.go`). Every answer ended with a request for an update, because the firm's instructions, written for reminders, were given to answers too (`TestPromptHoldsOnlyWhatIsNeeded`). And items of the monitor that a later look no longer raised stayed in the queue (`TestCorrectionInClioIsPickedUpByTheNextLook`). Not seen: a reminder being sent, which is due on 29 December, and a change of a task made in Clio. [TASKS.md](TASKS.md), section 3, has each line.

The trial setup with a real mailbox and a stand-in Clio ([deploy/README.md](deploy/README.md)) was started once with invented addresses. `TestTrialWithARealMailbox` runs it with the test's mailbox in the real one's place.

---

## 8. Not tested

- **Real services, by any automated test.** Gmail, Clio, Google sign-in and each AI provider. One run by hand is in section 7; the rest is in [TASKS.md](TASKS.md), section 3.
- **AI quality.** The tests check the form of an answer and what the system does with it, not whether a reminder reads well or a reply is judged correctly. The evaluation set in Settings is the tool for that, and its cases are invented by us.
- **What the demo cannot show in a browser.** It has one connected mailbox, no sign-in and one administrator. So no browser test covers: choosing the mailbox that sends reminders, creating a missing label, checking a draft, choosing a matter for an unclear email, a real sign-in, and what staff see. The API under each of them is tested. Dark mode, the layout preferences and small screens have no test.
- **The web app's components.** Nothing renders a component outside the browser tests. The unit tests cover the functions the components call.
- **Performance.** Nothing measures the PRD's targets (section 8).
- **The deployment scripts.** `deploy/backup`, `restore`, `check-backup` and `make-env` were run by hand, not by a test.
- **Load.** Hundreds of follow-ups, many firms, or Clio's rate limit under real numbers.
- **Long running.** The installation with real accounts has run since 23 December 2026, through one night with the PC switched off. Nobody has watched an installation for weeks.
- **A hard kill.** The tests stop the program in the normal way.
- **The SQL of the migrations, broken on purpose.** The checker of section 9 left it alone. The database functions for sessions and the row-level security policies are tested by what they let through and what they refuse.

---

## 9. Do the tests notice a fault?

A test that passes shows little unless it would fail when the code is wrong. On 25 December 2026 an AI agent that had written none of the code and none of the tests made 324 small, wrong changes to the backend, one at a time, in a private copy, and ran the tests after each.

| | Breaks | Share |
|---|---|---|
| Noticed at once by the tests that existed | 271 | 84% |
| Not noticed: a hole, now closed with a new test | 43 | 13% |
| Not noticed, and nothing that is promised changed | 10 | 3% |

| Package | Tried | Noticed | Holes closed | Nothing promised | Package | Tried | Noticed | Holes closed | Nothing promised |
|---|---|---|---|---|---|---|---|---|---|
| `rules` | 43 | 38 | 5 | 0 | `store` | 11 | 10 | 1 | 0 |
| `followup` | 37 | 25 | 11 | 1 | `alerts` | 9 | 9 | 0 | 0 |
| `api` | 30 | 27 | 0 | 3 | `ledger` | 8 | 7 | 1 | 0 |
| `replies` | 26 | 19 | 5 | 2 | `drafts` | 8 | 4 | 3 | 1 |
| `auth` | 22 | 20 | 1 | 1 | `evaluation` | 7 | 6 | 1 | 0 |
| `review` | 18 | 13 | 5 | 0 | `db` | 6 | 5 | 1 | 0 |
| `gmail` | 18 | 16 | 2 | 0 | `config` | 6 | 6 | 0 | 0 |
| `ai` | 18 | 18 | 0 | 0 | `connect` | 6 | 5 | 1 | 0 |
| `sync` | 16 | 12 | 3 | 1 | `cmd/luxora` | 6 | 3 | 3 | 0 |
| `clio` | 12 | 12 | 0 | 0 | `core`, `seed`, `queue`, `secrets`, `audit` | 17 | 16 | 0 | 1 |

The most serious holes: a sender at `pike-law.example` passed the sender check on a proof for `law.example` (a missing dot); the program could open Gmail without the list of people who left the firm; and a second draft could be made in a long conversation after a lost answer. None was a fault in the product: the code was right and no test would have noticed it going wrong. The new tests are in the `checker_test.go` file of each package.

The ten breaks that changed nothing promised are second locks (a removed user's sessions are deleted, and the database refuses them anyway) or limits that no document names (the size of a request body). One is a line that no test covers: River's own daily reindexing is switched off in `queue.go`.

Each agent that wrote tests in this work also proved them the same way, in a copy: 166 breaks for the package tests, 20 for the end-to-end tests, 49 for the web app's unit tests, and 17 for the browser tests. A spot check by the integrator added six more, all noticed.

**Automatic sending (PRD 1.4) was broken on purpose too,** by the agent that wrote its tests, after the faults of the first version were fixed. It made 128 wrong changes to the sending code, one at a time, in a private copy. Its tests and the integrator's noticed 120 at once. 5 showed a hole, and each now has a test that was run against its break. 3 changed nothing that is promised: each removed a check that `drafts.Send` makes again itself. None is open.

| Code broken | Tried | Noticed | Holes closed | Nothing promised |
|---|---|---|---|---|
| `drafts`: the sending itself, and settling one whose outcome is unknown | 27 | 23 | 4 | 0 |
| The keys of a sending (`rules`, and their use in `replies`) | 5 | 5 | 0 | 0 |
| `followup`: reminders | 25 | 24 | 0 | 1 |
| `replies`: answers and what holds them back | 37 | 36 | 1 | 0 |
| `review`: approvals that send | 21 | 19 | 0 | 2 |
| `api`, `db`, `gmail`, `sync`, the migration | 13 | 13 | 0 | 0 |
| **Total** | **128** | **120** | **5** | **3** |

The holes: a draft addressed to another person, or sitting in another conversation, would have been sent; the mark of a sending did not include the message it answers; an answer that another mailbox had already sent was not recognised; and dates counted as long numbers. The web app's tests for sending were proven with three breaks of their own.

Not broken on purpose: the SQL of the migrations, the stand-ins, `internal/app` and `internal/testkit`, and most of the code that reads the colours and styles of an HTML email.

---

## 10. Reviews

The first three were done by reading the code, by a reviewer who had not written it. The last three were done by writing tests. None is an outside assessment.

| Date | Review | Outcome |
|---|---|---|
| 23 December 2026 | Security review of the whole build | Seven findings. Six fixed on 24 December with tests, one accepted as a known exception. See [SECURITY.md](SECURITY.md). |
| 23 December 2026 | The build against PRD 1.2, line by line | Thirteen gaps and thirteen differences. Five gaps closed on 24 December. The rest are in [TASKS.md](TASKS.md) section 5. |
| 24 December 2026 | The follow-up monitor, after it replaced the daily run | Ten findings, all fixed the same day, each with a test in `followup/followup_test.go` under "What an independent review of the monitor found". What remains is in [TASKS.md](TASKS.md) section 6. |
| 24 December 2026 | The end-to-end tests, written by someone who had not written the features | One fault in the product: after an approved call task was created in Clio, the daily report still said "proposed". Fixed the same day. `TestTheReportShowsThatTheCallTaskWasCreated` checks it. |
| 24 December 2026 | New tests for every backend package, by four AI agents that had not written the code | Six faults in the product, all fixed the same day, each with its test: a worker that came back late could undo another worker's success, so an outside action could be done twice; the monitor was not told of a call task that was created on a second attempt; a contact corrected in Clio was not read again for a follow-up without a conversation; sign-in told the person to start again when Google's keys could not be fetched, where it should say that Google cannot be reached; three columns named a row without a reference that carries the firm (migration 0700); `add-firm` accepted the machine's own timezone. |
| 25 December 2026 | Tests through the whole product, of the web app's logic and of every screen in a browser, and the checker of section 9 | Four faults, all fixed the same day, each with its test: work that waited for opening time kept sleeping after an administrator made the hours longer; the Settings screen failed for a firm in a timezone that the form does not offer; the layout button in the top bar had no name for a screen reader; the account menu in the top bar could not be reached with the keyboard. |
| 25 December 2026 | Automatic sending, first version. Three AI agents that had not written it: one read the code for safety, one wrote tests and broke the code on purpose, one built the screens and tried them in the demo | The reader's verdict was that no firm should switch sending on yet. It found twelve faults that had to be fixed first and three lesser ones. The tests found eight faults, seven of them the same and one new. No way to send an email twice was found. All were fixed the same day, each with a test ([DECISIONS.md](DECISIONS.md), section 14, is the version after them). The most serious: the system's own answer hid the reply it answered, so the reply was missing from the report and the person was reminded again (also seen in the demo); an email that Gmail had sent, but whose answer to us was lost, was in no record and carried no label; a draft was sent although a person had changed its recipients or added a blind copy or a file; switching sending off did not stop work in progress; a draft written for staff was sent once the switch was turned on; an approval could send an email the person had not been asked about, or after a newer message had arrived; a reminder that could not be sent on its day got a second draft, and then neither was sent. One finding is left as an open decision: the system's email carries no header that marks it as automatic ([TASKS.md](TASKS.md), section 5). |

During the build, each merged piece of work was also read for security faults. The faults found then are listed in [SECURITY.md](SECURITY.md).

---

## 11. Adding a test

- **A rule with branches** gets a table test next to it in `internal/rules`.
- **A feature** is tested with `testkit.New`: fill the stand-in mailbox and Clio, start the workers, wait, and look at what is in the mailbox, in Clio and in the database. Read a neighbouring test first and reuse its helpers.
- **A chain across features** goes in `backend/e2e`, driven only from outside. `setup_test.go` has the shared parts.
- **An API answer** has a contract file in `backend/contract/`. Add the file, check the handler's answer against it with `contract.SameShape`, and extend the web app's schema test.
- **No mocking library, and no test that calls a real service.** Test data is invented: `example.com` and `.example` addresses and made-up names.
- **A screen** gets a browser test in `web/e2e` for loading and for its main action. Find a control by its role and name, as a person would. `support.ts` has the helpers, and `web/AGENTS.md` the rules.
- **A function the web app's components call** gets a unit test beside it (`*.test.mjs`).
- **Check that a new test would fail.** Break the code under it in a copy outside the repository (`cp -r backend scripts <folder>`), and run the test there. Never break code in the working folder.
- **A test that finds a fault stays in the suite.** Fix the product, not the test. No test is left skipped.
