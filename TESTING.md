# Testing

How the product is tested, how to run the tests, and what is not tested. Last updated 31 December 2026.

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
12. [What no test runs](#12-what-no-test-runs)

---

## 1. In short

- The backend has 1,132 test functions in 33 packages (31 December 2026, after the round of tests and the walk before the product was shown to the client; 1,067 in 32 packages earlier that night with PRD 2.2; 1,058 that evening with PRD 2.1; 1,036 that morning; 1,022 the day before with the first build of PRD 2.0, 995 that morning, 989 on 29 December, 795 on 25 December). Many hold several cases. They run the real code on a real PostgreSQL, with stand-in Gmail, Clio and AI servers and a clock that the test sets.
- The web app has 191 unit tests for its data shapes, forms, sign-in routes, proxy and Server Actions, for the searching and filtering of the bank closing files and their Excel workbook, for what the Dashboard says about its lists, for the day of a custom reminder and the limits of attached files, and for what a person is told when the API refuses, is away or answers in a wrong shape. 134 browser tests drive every screen in Chrome against a copy of the demo: 128 in the main run, 2 that need a copy of their own, and 4 for automatic sending. Since 31 December they also measure every menu screen at a phone's width and in the dark theme, show what each screen says while the API is away, and ask every screen as a staff member.
- **The tests were themselves tested.** On 25 December 2026 a separate AI agent, which had written none of the code and none of the tests, broke the backend on purpose 324 times. The tests noticed 271 breaks at once. 43 breaks showed a hole, and each hole now has a test. 10 changed nothing that is promised. [Section 9](#9-do-the-tests-notice-a-fault) has the table.
- **The tests run 97.9% of the backend's statements** (31 December 2026, after the round before the product was shown, and measured again with the same figures after the fix that the walk with the real accounts brought: 11,703 of 11,950. Of the 247 that are left, 133 are in the stand-in servers and the test helpers, and 114 in the product, which is run to 98.9%. [Section 12](#12-what-no-test-runs) names each of the 114 with the reason. Before that round, with the code of PRD 2.2: 97.3%, 11,620 of 11,943; 11,400 of 11,712 that evening with PRD 2.1, also 97.3%; in the coverage profiles of all packages together, measured with `-coverpkg=./...`, a statement counting as run when any package's tests ran it; 97.5% that morning, 11,050 of 11,335). Of the code of PRD 2.2, the reading of Clio's address book is at 100%, the API of the contact lists at 95.9% and the statements that make the lists follow Clio at 92.2%. Of the code of PRD 2.1, the rule for the custom day is at 100%, the API's reminder routes at 95.9%, the job that drafts a new conversation at 98.7%, and the code that builds an email with files at 92.1%. The code behind the Dashboard is at 99.2%, 263 of 265 (`internal/inbox`, `rules/inbox.go`, `api/inbox.go`); the first build of PRD 2.0 had the whole at 97.1% and `internal/inbox` at 80%, because nothing tested what happens when Gmail or the database fails in the middle of a check. Before PRD 2.0 it was 97.5% (the morning of 30 December, 10,360 of 10,631), 97.6% on 29 December, 91.0% that morning, 92.0% on 25 December and 86.8% on 24 December. Nobody wrote a test that only runs a line and checks nothing.
- **In the web app only plain code is measured.** Since 31 December 2026 the unit tests run 99.4% of the lines, 98.6% of the branches and 99.6% of the functions of the files they import (94.7%, 89.6% and 92.3% before that round; part of the rise is a corrected measurement, because two test files had imported copies of `proxy.ts` and `api.ts` under other names and the report showed one copy only). Node's test runner counts the lines of the files the unit tests import: the Dashboard's rules (`overview/_components/queue.ts`), the four lists, the schemas and the contact and preview actions are at 100% of their lines, and "Disconnect and delete data" too. A component is a `.tsx` file, which the unit tests cannot load, so what a component renders is checked by the browser tests and has no number.
- **No automated test calls a real Google, Gmail, Clio or AI service.** The product ran once with real accounts, on 23 and 24 December 2026 ([section 7](#7-checked-by-hand)). What depends on how those services really behave and is still untried is in [TASKS.md](TASKS.md), section 3.
- **The AI's quality is not tested:** whether a reminder reads well, and whether a model judges a reply correctly. The tests check the form of an answer and what the system does with it.
- **Last full run, 31 December 2026, in the morning, after the round of tests before the product was shown to the client** (four AI agents, each on folders of its own; [section 9](#9-do-the-tests-notice-a-fault)): `scripts/go build ./...` and `scripts/go vet ./...` are clean and all 33 packages pass. With the race detector in Docker, 32 packages passed and `followup` showed one data race, in a test written that night and not in the product: five cases that run at the same time shared one variable. With that corrected, `followup` passed with the race detector too. In `web/`, `npm run check` (one known warning), `npx tsc --noEmit`, the 191 unit tests and `npm run build` pass. The browser tests passed on three fresh copies built from that code: 128 of 128 in the main run, 2 of 2 in the second part, and 4 of 4 for automatic sending. No test is skipped. The product itself was walked through the same night with the real test accounts and the AI ([section 7](#7-checked-by-hand)). **After the walk** one more fault in the product was fixed (a conversation filed under the wrong matter, [section 7](#7-checked-by-hand)), and one in the demo's data (what its Dashboard holds depended on the hour, [section 9](#9-do-the-tests-notice-a-fault)). On that final code: `scripts/go vet ./...` is clean; all 33 packages pass, run four times that night, once with the coverage measured; `conversations`, `store` and `standins` pass with the race detector; and the browser tests passed again on three fresh copies, 128 of 128, 2 of 2 and 4 of 4, in a run that began an hour after midnight in New York. The run before it, on the code without the correction of the demo, had 123 of 128. The web app's own code was not changed after its checks.
- The full run before that, the same night, after the priority contacts and the VIP clients came from Clio (PRD 2.2): `scripts/go vet ./...` is clean and all 32 packages pass, twice. In `web/`, `npm run check` (one known warning), the 164 unit tests and `npm run build` pass. The browser tests ran twice on fresh copies: the first run had 97 passed and one failed, a mistake in the new test of the contact lists, whose check that the window has no field for a name also found the search field; with that one line corrected, the second run had 98 passed. The 6 that need a copy of their own were not run.
- The full run before that, the same evening, after the link into Gmail went through Google's account chooser and the bank closing files got their Excel workbook, the firm's name on the sheet and the choice of columns: `scripts/go vet ./...` is clean and all 32 packages pass (run after the link's change; the export is web code only). In `web/`, `npm run check` (one known warning), the 161 unit tests and `npm run build` pass, and the browser tests passed twice on fresh copies, once after each change: 97 passed, then 98 with the new test of the export, and the 6 that need a copy of their own were not run.
- The full run before that, the same evening, after PRD 2.1 (files on the new conversation, the custom reminder, the Dashboard's three figures, Bank Closing Status at 115%): `scripts/go vet ./...` is clean and all 32 packages pass. A first run that evening, made while the same PC took a backup and built the program, had one failure in a package nobody had changed (`alerts`, a test that depends on timing); that package passed three times alone and in the full run after it. In `web/`, `npm run check` (one known warning), the 159 unit tests and `npm run build` pass, and the browser tests passed on a fresh copy built from that code: 97 passed, and the 6 that need a copy of their own were not run.
- The full run before that, the same day, after the new Dashboard, "Disconnect and delete data" and the tests of this section's two lines above: `scripts/go vet ./...` is clean and all 32 packages pass. In `web/`, `npm run check` (one known warning), the 151 unit tests and `npm run build` pass, and the browser tests passed on a fresh copy built from that code: 93 passed, and the 6 that need a copy of their own were not run that night.
- The full run before that, 30 December 2026, after sign-in with a password, the new look (PRD 1.9) and the two faults that their first try and its review found: `scripts/go vet ./...` is clean and all 31 packages pass. In `web/`, `npm run check` (one known warning), the 112 unit tests and `npm run build` pass, and the browser tests passed on a fresh copy: 64 of 64 in the main run. The six that need copies of their own were not run again. In the built copy the sign-in picture, the Google icon and the tab icon were each asked for and served.
- The full run before that, 29 December 2026, after the end-to-end test on the test accounts ([section 7](#7-checked-by-hand)): `scripts/go vet ./...` is clean and all 31 packages pass. In `web/`, where nothing changed that day after its last build, `npm run check` (one known warning) and the unit tests pass, and the browser tests passed on a fresh copy: 62 of 62 in the main run. The six that need copies of their own were not run again. All of it was run once more after the number of reminder days became a setting that evening, with the same result: 31 packages, 97.6%, 108 unit tests, 62 browser tests.
- The full runs before that, 25 December 2026, on the code with automatic sending and the OpenRouter provider: `scripts/go vet ./...` is clean. The whole backend passed three times in a row (`-count=3`) with the Go installed on the Windows machine, and once in the Linux container with the race detector on (30 packages, no data race). In `web/`, `npm run check` (one known warning), `npm test` and `npm run build` pass. The browser tests passed on fresh copies: 53 of 53 in the main run, 4 of 4 for automatic sending, 2 of 2 for the second part. No test is skipped. Three small changes came after those full runs, each run with its own tests only: a saved report is answered in today's shape (the API, contract and end-to-end packages), the label after an approved sending and two rules for answers (their packages), and the standard addresses in the AI provider form (lint, unit tests, build and the 14 browser tests of the Settings screen).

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
npm run test:browser           # 128 tests, about twelve minutes

# What cannot share a copy with the rest: rejecting the call task, and a failed job. About eight minutes.
e2e/stack reset
LUXORA_E2E_SECOND_COPY=1 npx playwright test e2e/second-copy.spec.ts

# Automatic sending, with real sendings from the stand-in mailbox. About three minutes.
# "idle" starts the copy with its worker waiting: the test switches sending on first.
e2e/stack idle
LUXORA_E2E_SENDING=1 npx playwright test e2e/sending.spec.ts

e2e/stack down                 # stop the copy and delete its data
```

Every browser run needs a fresh copy: the tests approve the day's one call task, change settings and add users. A run that crosses midnight in New York fails; since 31 December 2026 the hour of a run does not matter otherwise (before, five tests of the Dashboard passed only after 11:00 in New York). Two files of the main run do more to the copy than the others: `08f-api-away.spec.ts` stops the copy's API container for about three minutes and starts it again, and `09b-staff.spec.ts` runs last, after the reset, because it makes the demo's one administrator a staff member, which cannot be undone in the copy.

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
| `followup` | 166 | `gmail`, `clio` | 49 each | `alerts` | 14 |
| `api` | 159 | `ai` | 48 | `ledger`, `cmd/luxora` | 13 each |
| `replies` | 99 | `drafts` | 43 | `migrations`, `inbox`, `core` | 11 each |
| `review` | 71 | `conversations` | 30 | `connect`, `config` | 8 each |
| `rules` | 64 | `db` | 20 | `seed` | 7 |
| `sync`, `auth` | 60 each | `store` | 19 | `standins` | 6 |
| `e2e` | 58 | `evaluation` | 16 | others (7 packages) | 19 |

Counted on 31 December 2026: 1,132 in 33 packages.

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
| Full thread context can be retrieved. | gmail.TestThreadAsPlainText; replies.TestLongConversation; api.TestAReviewItemShowsItsConversation (also after Gmail refused twice for too many requests) |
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
| Failures, retries, and manual replays are observable. | TestAFailedJobIsReplayed; TestGmailAccessIsRevoked; TestTheAIIsUnreachableAndComesBack; TestAccessEndsAndIsGivenAgain; replies.TestUnavailableToolIsRetriedThenGivenToAPerson; followup.TestAIDownIsReportedAndQueued (an AI that cannot be reached is asked once a look); gmail.TestRateLimitsAndOtherFailures (the log names Gmail's limit); alerts.TestEachConditionIsReportedOncePerDay |
| Audit records capture every approval and external action. | TestADayWithTheMonitor; TestAnyOtherEmail; TestAReplyToAFollowUp; review.TestApprovingCreatesOneTask; ledger.TestAnActionIsDoneOnce; db.TestAuditLogIsAppendOnly |
| A follow-up task whose person has replied gets no reminder. | TestADayWithTheMonitor; followup.TestPersonWhoRepliedGetsNoReminder; rules.TestDecide |
| A follow-up task gets no reminder when staff engaged that day. | TestADayWithTheMonitor; followup.TestStaffEngagementTodayMeansNoReminder; followup.TestEngagementThatCannotBeCheckedMeansNoReminder |
| At most one reminder is created per thread per day, and drafts are not counted as reminders. | TestAFollowUpThatDidNotChangeIsNotAnalysedAgain; TestStoppedInTheMiddle; followup.TestDraftIsNotAReminderDay; followup.TestTwoPeopleInOneThreadGetOneDraft |
| After three reminder days without a reply, one High-priority call task is created or proposed, and never duplicated. | TestADayWithTheMonitor; TestTwoWorkersAndTwoTicksAtOnce; followup.TestThreeReminderDaysGiveOneCallTaskProposal; rules.TestTheFirmChoosesWhenToCall and followup.TestTheFirmsNumberOfReminderDays (two, five, lowered during the day, raised while a proposal waits); TestFromTheFirstReminderToTheCall (six working days lived through) |
| Every AI-drafted email ends with "Regards," and the firm's sign-off line ("Baksh Law Closing" for the first firm), with no personal name after "Regards,". | TestTheFormatOfEveryEmail, and every test that reads o.drafts; rules.TestSalutationAndComposeEmail; rules.TestValidateSentences |
| The daily report is kept up to date through the day and reports tool failures as errors. | TestADayWithTheMonitor; TestAReplyToAFollowUp; TestClioIsDownAndComesBack; TestGmailAccessIsRevoked; TestTheReportKeepsWhatHappenedEarlierInTheDay; TestTheReportShowsThatTheCallTaskWasCreated |
| A follow-up is looked at again when an email arrives in its conversation, and within 15 minutes of a change to its task or matter in Clio. A follow-up that has not changed is not analysed again. | TestAReplyToAFollowUp; TestATaskThatFallsDueLaterIsPickedUpAtTheNextLook; TestACorrectionInClioIsPickedUpAtTheNextLook; TestAnAddressIsCorrectedInClio; TestATaskThatIsRenamedToAnotherPerson; TestAFollowUpThatDidNotChangeIsNotAnalysedAgain |
| A reply that arrives before staff have sent the reminder takes the unsent draft back and is reported as a response. | TestAReplyToAFollowUp; TestAReplyLeavesADraftThatAPersonChanged; followup.TestReplyTakesBackTheUnsentReminder |
| A test shows that one firm cannot read another firm's records. | TestTwoFirmsOnOneInstallation; TestWhatOneFirmChangesLeavesTheOtherAlone; db.TestOneFirmCannotReachAnotherFirmsRows; db.TestEveryFirmTableIsProtected; api.TestOneFirmCannotReachAnotherFirmsRecords |
| An administrator can switch the AI provider, and the change is in the audit log. | TestAnotherAIProviderIsChosenAndEvaluated; TestSettingsChangedWhileAnEmailWaits; api.TestAISettingsRules |
| The follow-up criteria above pass on each AI provider the firm may use. | Not automated: it needs the real models and their keys, and tests never call them. An administrator runs the evaluation set against the saved provider in Settings, or `luxora eval` does. That this works is checked by TestAnotherAIProviderIsChosenAndEvaluated, against a stand-in. |
| Staff can complete a full day in the web app without anyone touching the database. | In part: TestANewFirmFromSignInToItsFirstReport and TestADayWithTheMonitor do every step of the day through the API the web app calls. The screens themselves are driven by the browser tests in `web/e2e`, against the demo: the report, an approval, the answer to a reply, settings and users. |
| Security and privacy review is completed. | Not automated: it is a review by people. Tests that support it: TestMailThatCannotBeTrusted; TestTwoFirmsOnOneInstallation; auth.TestNothingIsKeptInTheClear; ai.TestUntrustedTextStaysInItsBlock. |

**Several mailboxes (PRD 1.5, 29 December 2026).** These are not lines of section 13, which is older. All against stand-ins.

| What | Checked by |
|---|---|
| A matter is followed up from the mailbox that handles its Clio field, and from no other. Bank closings are skipped until a mailbox handles them. | rules.TestMatterMailbox; rules.TestFollowUpMailbox; followup.TestAMatterIsFollowedUpFromTheMailboxThatHandlesIt; followup.TestBankClosingsWithoutAMailboxAreSkipped; followup.TestAMatterThatTwoMailboxesClaimGoesToAPerson |
| A changed rule never gives a second reminder, and one mailbox that is down does not stop the other. | followup.TestAChangedMailboxNeverGivesASecondReminder; followup.TestAFollowUpWithoutAReminderMovesWithItsMatter; followup.TestOneMailboxDownDoesNotStopTheOther; followup.TestAReplyBringsBackTheFollowUpOfItsOwnMailbox |
| One field belongs to one mailbox. | api.TestTheMattersOfAMailbox; the browser test of Connections |
| The daily report and the review queue are narrowed to one mailbox. | api.TestTheWorkOfOneMailbox; browser test `07-mailboxes.spec.ts` |
| Each mailbox has its own two sending switches, and one mailbox's switch never lets another send. | api.TestEachMailboxHasItsOwnSwitches; drafts.TestTheSwitchAndTheHoursAreReadAtTheMomentOfSending; the sending tests of `followup`, `replies`, `review` and `e2e`, which all switch the mailbox; the browser test of Connections |
| Who sent a firm email is said only on proof: the ledger, Gmail's delegate mark, the user's own mailbox, otherwise "unknown". Mail that arrived names nobody (PRD 1.6, FR-16). | rules.TestAttribution; api.TestAConversationSaysWhoSentEachEmail; the browser test of the call task's conversation |
| A conversation becomes a matter's by a matched email, by the follow-up monitor, or by what the firm itself wrote. No email text is kept (FR-17). | rules.TestLinkSent; rules.TestSummarise; conversations.TestAConversationTheFirmBeganIsNotedUnderItsMatter; conversations.TestTheSweepReadsWhatWasLinkedButNeverRead; followup.TestEveryConversationOfTheMatterWithThePersonIsNoted; sync.TestMailboxCheck |
| Matters with two or more conversations are listed by overlap, the same conversation in two mailboxes counts once, and a person's decision is kept until another conversation joins. | rules.TestConversationsAndOverlap; api.TestTheConversationsOfAMatter; api.TestAClosedMattersConversationsAreNotListed; browser test `08-conversations.spec.ts` |
| The context is written from the emails that can be relied on and from no other, and a model that cannot answer leaves a sentence, not a failed job (FR-17). | conversations.TestTheContextIsWrittenFromWhatCanBeReliedOn; conversations.TestAContextIsSavedOnlyForTheRequestItWasWrittenFor (a second request overtakes a slow model) |
| One new conversation: only people of the chosen conversations, one draft, inside business hours, never sent by the system; sent by a person it is the matter's, deleted it ends the request. | api.TestANewConversationIsAskedForFromTheMattersPage; conversations.TestANewConversationIsDraftedOnceAndFollowedUntilAPersonSendsIt; conversations.TestADraftThatAPersonDeletedEndsTheRequest; conversations.TestNoNewConversationWithoutTheLabel; gmail.TestADraftThatBeginsANewConversation; rules.TestNewConversationEmail; the third browser test of `08-conversations.spec.ts` |
| A staff member who is limited to mailboxes gets nothing of another mailbox from any route, for reading or deciding. | api.TestAStaffMemberSeesOnlyTheirMailboxes; db.TestEveryFirmTableKeepsFirmsApart for the new table; the browser test of Users for the administrator's side |
| Deleting a mailbox deletes its data, and nothing of another mailbox or another firm: no row and no stored report names it afterwards (PRD 1.7). A connected mailbox, and a default with a connected sibling, are refused. | api.TestDeletingAMailboxDeletesItsData; api.TestWhichMailboxCanBeRemoved; core.TestAReportWithoutAMailbox; browser tests `03-connections.spec.ts` and `09-reset.spec.ts` |
| A reset empties the firm's work and its audit log, keeps users, settings and connections, switches sending off, and touches no other firm (PRD 1.7). Every table with firm data is named as cleared or kept. | api.TestAResetDeletesTheFirmsWorkAndKeepsItsSettings; api.TestAResetNamesEveryFirmTable; db.TestAResetEmptiesOnlyTheOwnAuditLog; db.TestOnlyTheKnownFunctionsCrossFirms; browser test `09-reset.spec.ts`, which runs last because it empties the copy |
| A person signs in with an email address and a password that an administrator gave them. Every refused password gets one answer, five wrong ones lock the address for 15 minutes, and no password is written anywhere (PRD 1.9, FR-15). | auth.TestWhoMaySignInWithAPassword; auth.TestFiveWrongPasswordsLockAnAddress; auth.TestChangingOnesOwnPassword; api.TestPasswordsThroughTheAPI; api.TestAPasswordDoesNotAcceptAFirmForTheAddressesOwner; the route tests of `auth/password` in the web app; the browser tests of the two password forms and of the sign-in page |
| The Dashboard lists an email once it has been unread and unanswered for an hour, each email once with the lists its sender is on, and lets it go when it is answered, read, or a day old. A draft answers nothing (FR-18). | TestAnEmailOnTheDashboardFromItsArrivalUntilItLeaves and TestAnEmailThatNobodyTouchesLeavesTheDashboardAfterADay, through the worker's own check and the API; api.TestTheEmailDashboardListsWhatIsUnreadAndUnanswered; rules.TestReadAnswering; inbox.TestAConversationIsFollowedFromItsFirstEmailToItsAnswer; inbox.TestOnlyProofMakesAnAnswer; inbox.TestAfterACheckTheRowsFollowGmail. Browser: "the dashboard lists each unread, unanswered email once, and each of the four lists narrows it", "an email leaves the dashboard when a person reads it in the mailbox, and the other stays" |
| A failure on the way to the Dashboard is an error and never "nothing waits": Gmail not answering a search or a conversation, a statement the database refuses, a search answer that is full. Nothing is half written, and the next check does the work. | inbox.TestWhenGmailDoesNotAnswerACheck; inbox.TestACheckThatCannotBeWrittenDownIsAnErrorAndChangesNothing; inbox.TestAConversationThatCannotBeSavedIsAnErrorAndSavedTheNextTime; inbox.TestOneConversationOfBeforeThatCannotBeSavedDoesNotLoseTheOthers; inbox.TestAFullSearchAnswerTakesNothingForRead; inbox.TestWhatIsKeptFitsTheDatabase; api.TestTheEmailScreensThatCannotBeReadAreErrors |
| A mailbox that is not checked lists nothing and says so, on the Dashboard and in Email Replies; the switcher narrows the Dashboard to one mailbox. | TestAnEmailOnTheDashboardFromItsArrivalUntilItLeaves (its last part); api.TestTheEmailRepliesSayWhatTheFirmDid; api.TestAStaffMemberSeesOnlyTheirMailboxes. Browser: "the dashboard shows one mailbox when the switcher names one, and says which" |
| What the Dashboard itself decides: the longest wait first, the count and the longest wait on each tab, the first eight of a long list, when a mailbox was last checked. | web `overview/_components/queue.test.mjs` (8 tests, on the answer of the contract file) |
| Preview, print and desktop alerts: one email read from Gmail at the click and still unread there; every waiting email on the printed sheet, which is in the page only while it prints; an alert once for each email, after the person allowed it. | api.TestPreviewingAnEmail; web `email-actions.test.mjs`. Browser: "an email is previewed from the mailbox...", "the dashboard prints every waiting email as a plain table...", "desktop alerts are asked for once...". The browser's own print dialog and permission question are replaced by stand-ins in those two tests |
| The priority contacts and the VIP clients are taken from Clio's address book and never typed; every client of Clio with an email address is a priority contact by itself and follows Clio; a contact without an address is on no list; the lead sources are still typed (FR-18, [DECISIONS.md](DECISIONS.md) 16.6). | clio.TestContactsOfTheAddressBook (each address once, in lower case, the main one first; what is no address left out; Clio's own filters; a refusal is an error and never an empty address book) and TestContactsAreReadPageByPage. sync: TestThePriorityContactsAreCliosClients (added, renamed, another address, no longer a client, two clients with one address, another firm); TestAContactTakenFromClioFollowsClio (also a contact that becomes a client, and one that loses its last address); TestTheListsStayWhenClioCannotBeRead; TestTheAddressBookIsReadWithEveryRefresh (and stands aside for the follow-up monitor); three cases of TestAJobThatCannotSaveSavesNothing. api: TestAContactIsTakenFromClioAndNeverTyped (what Clio offers, a typed name or address refused on the two lists, a contact added with every address, already on the list, no address in Clio, search of a list, a change refused, a removal of the whole contact, another firm, the audit lines); TestAClientThatFollowsClioStays; TestTheContactListsWhenClioCannotBeAsked; TestClioOffersSoManyContactsAtOnce; TestAListOfContactsIsChangedWholeOrNotAtAll. Web `email-actions.test.mjs` (only Clio's id is sent; an id or a list that the windows could not have sent is refused before anything is sent; what was typed into a search is one value of the request). Browser: "the priority contacts are Clio's clients, and another contact is taken from Clio, never typed" |
| A screen that is one list fills the window: its last box ends where the page does, however few rows it has ([DECISIONS.md](DECISIONS.md) 16.9). | Browser: `06-every-screen.spec.ts` measures it on each of the 14 list screens, in a window far taller than the rows need, in an ordinary one and at a phone's width. Looked at by hand on 31 December 2026 with one bank closing file, and measured on Daily report, Connections and Settings too, which end where their content ends, as before |
| "Disconnect and delete data" is the two existing requests one after the other, offered only where the delete would be allowed; a refused delete leaves the mailbox disconnected with its data ([DECISIONS.md](DECISIONS.md) 5.8). | api.TestAMailboxCanBeDisconnectedAndDeletedInOneStep; web `actions.test.mjs` ("disconnecting and deleting a mailbox is the two requests in a row...", and "no Server Action lets a browser choose an API path", which holds that no action reaches two endpoints). Browser: "Disconnect offers to delete the mailbox with its data in the same step, and says what that means" |
| The bank closing files and the screens that read Clio fail closed: a file is saved whole or not at all, and a list whose notes cannot be read is an error (FR-20, FR-21). | api.TestABankFileIsSavedWholeOrNotAtAll; api.TestTheClioScreensThatCannotBeReadAreErrors, beside the tests of 30 December in `bankfiles_test.go`, `clioviews_test.go` and `clio/lists_test.go` |
| Files can be attached to the one new conversation: up to 10, 20 MB in all; the draft carries them; they are kept encrypted only until the draft exists or the request ends; the draft is never sent by the system (FR-17, [DECISIONS.md](DECISIONS.md) 15.8). | conversations.TestTheDraftCarriesTheFilesAndTheyAreGone (also the job that runs twice: one draft, no file left); TestARequestThatEndsWithoutADraftLeavesNoFile; TestARequestThatEndsWhileItIsDrafted. gmail.TestADraftWithFiles (names with spaces, quotes, other alphabets, a path, a reading-direction mark and a line break that would write a header; a type that would be read as part of the email; the most a person can attach against what Google takes for one draft). api.TestFilesForANewConversation (11 files, 20 MB and one byte, exactly 20 MB in ten files with an empty one among them, a form that is not the agreed one, another firm, a staff member limited to another mailbox, no other endpoint takes a form), the access test's case "a form with files, as a page can send it", which is refused without the web app's header, and the new table in the fail-closed, reset and separation tests. Web: `forms.test.mjs` and `actions.test.mjs`. Browser: the conversations test attaches a file, sees it on the stand-in Gmail's draft with its name, type and size, and finds its name and size in the audit log. drafts.TestOnlyThisPackageSends still holds that nothing else sends |
| A custom reminder holds the everyday reminders of one task back until its day, is written on that day, and then the everyday rule goes on (section 6A step 11, [DECISIONS.md](DECISIONS.md) 2.17). | rules.TestDecideOnTheCustomDay. followup: TestNothingIsDoneBeforeTheCustomDay (no reminder, no call task, the report's line); TestTheCustomDay (as a draft, sent when the switch is on, the next working day after a closed day, the everyday rule from the day after); TestTheCustomDayPassesOverNoCheck (a reply, staff in touch, a message that cannot be relied on, a check that could not be made; tried again the next working day); TestACustomReminderWhileACallTaskIsProposed; TestACustomReminderThatIsRemovedBeforeItsDay; TestOneOfTwoTasksWaits; TestACustomReminderAfterTodaysDraft; TestACustomReminderSetWhileTheMonitorIsAtWork; TestACustomReminderThatCouldNotBeSentGoesOutTheNextDay; TestACustomReminderThatCannotBeRead. api: TestACustomReminderIsSetMovedAndRemoved; TestADayThatCannotBeACustomReminder; TestATaskThatLexoraDoesNotFollow; TestWhoMaySetACustomReminder; TestACustomReminderIsSavedWholeOrNotAtAll. e2e.TestACustomReminderFromTheTasksScreen. Web: `tasks/_components/reminder.test.mjs` ("in N days" from the firm's day). Browser: `08e-task-reminder.spec.ts` sets a day, moves it with "in N days", sees it on the Tasks screen, on the matter's page, in the daily report and in the audit log, and removes it |
| The Dashboard's three figures count the last 24 hours in the connected mailboxes, whatever became of the mail ([DECISIONS.md](DECISIONS.md) 16.9). | api.TestTheEmailDashboardListsWhatIsUnreadAndUnanswered follows them through each step: an email in its first hour counts, one older than a day does not, a read email is no longer unread, an answered and unopened one still is, and a mailbox that is not connected counts for nothing. Web `queue.test.mjs` ("the strip above the list..."). Browser: the Dashboard test reads the three figures, and the test in which a person reads an email sees Unread go down by one |
| Bank Closing Status is shown at 115%, and still fits the window ([DECISIONS.md](DECISIONS.md) 16.7). | Browser: "a file is found by search and by the filter of a column" measures the zoom of the row, the status list, the counts, the New File button, the search field and the filter's pop-up, finds the heading at its usual size, and checks that the page is no wider than the window; `06-every-screen.spec.ts` still finds the screen filling the window |
| The list of bank closing files goes out as an Excel workbook with a green heading row and Excel's filter, or to a PDF and to paper under the firm's name, each with the columns a person chose ([DECISIONS.md](DECISIONS.md) 16.7). | Web `bank-files.test.mjs`: "the Excel file is a workbook..." reads the archive back from its directory as a program does, checks every part's checksum against Node's own, and finds the headings in their style, the chosen columns only, a date as 2026-12-07, the filter over the list, the frozen heading row and the green; "Excel runs nothing that a person typed..." holds that a text beginning like a formula stays text, that the same list gives the same bytes, and that a list without a file is a heading row. Browser: "the list goes to Excel, to a PDF and to paper with the columns a person chose, under the firm's name" downloads the file and reads the sheet in it, sees the window remember the choice, and reads what the page holds for the printer: the title, the firm's name, the chosen headings and every matching row |
| A link into Gmail goes through Google's account chooser with the mailbox's address, and the web app takes a link to Google only ([DECISIONS.md](DECISIONS.md) 16.10). | api.TestTheEmailDashboardListsWhatIsUnreadAndUnanswered takes both links apart as a browser does: the chooser, the mailbox's address, and the link into Gmail with the conversation or the search; a mailbox without an address gets the plain link and an email without a Message-ID no search link. Web `data.test.mjs` ("a link into Gmail is taken only when it leads to Gmail or to Google's account chooser"). Browser: the Dashboard and Staff Responders tests read the link's address. What Google does with the link is no test's: section 7 |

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

**On the test accounts, end to end.** On 29 December 2026 the installation on this PC ran with the firm's test mailbox, a second test mailbox as the other side's attorney, the Clio trial account and `openai/gpt-6.1-terra` through OpenRouter, after a reset of the firm's data. Everything was done in a browser, as a person would: a new matter with three follow-up tasks in Clio, eleven emails from the firm's mailbox (two of them from a send-as alias), and six replies from the second mailbox. Each result was read on the product's screen and in Gmail or Clio, and confirmed by counts in the database.

| Check | Result |
|---|---|
| **Who sent an email (FR-16).** A person wrote from the mailbox, whose address is a user's | "Sent by <the user> (own mailbox)", on a review item and on the matter's page. |
| An email sent from a send-as alias that no user has | "Sent from <the alias> — individual sender unknown". |
| An answer approved on its review item and sent by the system | "Approved by <the user>, sent by Lexora". |
| An answer the system wrote and sent by itself | "Sent by Lexora (automatic)". |
| An email that arrived | No sender line. |
| Markup typed into an email (`<b>`, `<script>`) and into a mailbox's name | Shown as typed, on the review item, the mailbox card and the audit log. |
| **Conversations (FR-17).** The firm's email names the matter's number; another names only the client | Linked, as "the matter's number" and "the client's name". |
| An email that names neither | Not linked. When the attorney replied in it, it went to Review with three matters to choose from. After the choice the conversation was the matter's: "A person chose this matter". |
| The list, with its reason and overlap | High: one person, written to from the mailbox and from the alias. Medium: more than one conversation with a person. Low: "The conversations are with different people". High came first. |
| Search | By a subject and by a client's name: one row each. |
| Reviewed, keep separate, open again | Each changed the status and is in the audit log. |
| A reviewed matter when a third conversation joins | Open again by itself. |
| One conversation taken off the matter | Gone from the page, and still off after the next checks. |
| A matter marked dead in Clio, with two conversations | Not listed. |
| A matter closed in Clio during the test | Left the list at the next Clio check, ten minutes later. Its page no longer opens. |
| **The context.** Written by the real model for three conversations, and again for six | About 20 seconds each. Every statement was in the emails, and the open points were right. The markup of one email was not repeated. It was in no draft. |
| **One new conversation.** To one chosen person of two | A draft to that person only. |
| To everyone, two people who were never in one conversation | The warning showed before. Both addresses in the draft. |
| A person who is no contact of the matter; the firm's own address | Marked "Not a contact of this matter"; not offered. |
| The button pressed twice | One draft, one ledger entry, one job. |
| What the draft holds | The matter's number and description as subject, the text, "Regards," with the sign-off line, and the footer that was set in Settings for the test. |
| A word added to the draft in Gmail, and sent from there | 20 seconds later: "Consolidation completed", the label Email Replies on the sent email, and the conversation listed under the matter. |
| The draft deleted in Gmail (twice) | "No new conversation was started", and the matter counts as reviewed. |
| **Follow-ups and answers.** After the reset | Two reminder drafts, each in its conversation with its label. Two follow-ups without a conversation, each with an item. No reminder for the new matter's two follow-ups: the firm had written that day. |
| The attorney replies to a follow-up | Read and summarised correctly, and a labelled answer drafted. The reminder draft stayed: the conversation held two, one from before the reset, so the system took neither back and raised an item (see below). |
| A question the matter's fields answer, sent to the firm's address, sending on | Answered from the field and sent by the system two seconds after the draft, with its label. |
| The same question sent to the alias | Held: "The email was not addressed to the firm itself". The text was changed on the review item, approved, and sent once with the change. |
| Three questions the records do not answer | No draft. An item for a person each. |
| Emails the system sent in the whole test | Two answers. Both sending switches were off again afterwards. |
| **The other screens.** Daily report, Review, Failed jobs | The counts matched the database. Two failed jobs were replayed and ended. |
| Settings | The model check answered. A value that was too small was refused with its sentence. Business hours, the footer, the Gmail interval and the active instructions were each changed, found in the audit log, and put back: the settings afterwards equalled the ones before. |
| Users | A user was added, made administrator and staff again, limited to one mailbox, and removed. When that mailbox was deleted, the user saw no mailbox, not all of them. |
| Connections | A second mailbox card was added, renamed, given a Clio field, and deleted. Both labels show "Found". The switcher narrowed the report and the queue to the chosen mailbox. |
| Audit log | 71 lines since the reset, newest first. A search for the sending event found exactly the two emails. |

**Sign-in with a password and the new look** (PRD 1.9, 30 December 2026) were tried on this PC the night they were built, with a throwaway user of an `example.com` address and generated passwords. An administrator added the user and set a password on the Users screen; a password that was too short was refused on the form with its sentence. The user signed in with it, was asked whether this is their firm, and saw no administration screen. A wrong password, and the old one after a change, got the one sentence of `wrong_password`, and nothing that was typed stood in the address of the page. The user changed their own password in the user menu: a wrong current one was refused on its field, the right one was accepted, and the browser stayed signed in. Five wrong passwords locked the address, and the right password was then refused too. The administrator's new password lifted the lock at once. The user was removed, and their session and their password were worth nothing afterwards. The audit log held one line for each step and no password. The sign-in page was compared with the Figma design at 1440 by 1024: the picture as shown differed from Figma's own render of it by 0.7 of 255 on average. It was looked at on a phone's width, where the picture is left out, and in dark mode. A wrong password was also sent through the tunnel's address, with an invented address, and was refused the same way.

That try found one fault, which is fixed: **the development web server wrote each Server Action into its log with what it was given,** so the password set on the Users screen stood in `.dev/web.log` in clear. This installation runs the development server (`CLAUDE.md`, rule 13). `logging.serverFunctions` is now off in `web/next.config.mjs`, a unit test fails when it is not, and after the restart a new password left no line in any log. Not tried by hand: the person's own Google account beside a password, and a real administrator's own password, which they set themselves.

The automated security review of the change found a second fault the same night, also fixed: **an administrator could sign in with the password they had set for a person and answer "Is this your firm?" in that person's place,** for good. Such an answer no longer counts for the address's owner ([DECISIONS.md](DECISIONS.md) 11.3, migration `0840`, `api.TestAPasswordDoesNotAcceptAFirmForTheAddressesOwner`). This was run in tests only, not by hand: it needs a second Google account.

**The number of reminder days before a call task** became a setting on 29 December (PRD 1.8), and was tried at once on the same accounts. Zero was refused on the form with its sentence. With the number at one, the next check looked at every follow-up again and proposed a call task for the one with one reminder day. The proposal was approved, and the task stood in Clio once, as proposed. The number was then put back to three.

Not run that day, and why: a Gmail delegate (Gmail asks the mailbox's owner to verify their identity before it grants access); a reminder sent by the system (it sends only reminders written after the switch is on, and the day's were written before); taking a reminder back from a conversation with one draft (seen on 28 December); "Reject draft" (no second held draft came about); and unrelated mail being skipped (no other mail arrived in that hour).

The day found four faults of our own, all fixed with tests:

- **A job whose row is gone failed five times and raised an alert.** Two follow-up jobs that a restart had left marked as running came back twenty minutes after the reset. Such a job now ends at once without an error, in the follow-up monitor and for an approval (`TestALookAtAFollowUpThatIsGoneEndsQuietly`, `TestAComparisonForADayThatIsGoneEndsQuietly`, `TestAJobWhoseApprovalIsGoneEndsQuietly`; the answer and conversation jobs already did, and now have tests too).
- **The firm's own send-as alias counted as somebody outside,** so the dialog for one new conversation offered it as a person to write to. An address the firm itself sent from is the firm's (`rules.TestTheFirmsOwnAliasIsNotSomebodyOutside`, migration `0810` for the summaries that existed).
- **After a reply, the report could go on naming a reminder that was already removed,** when the look that removed it could not save its result. Found by a new test, not by hand (`TestOneDatabaseFailureLosesAndDoublesNothing`, the story "reply to a reminder").
- **The reminder history missed a draft** in the same kind of failure. Same test, the story "reminder".

What the day showed and nobody has decided yet is in [TASKS.md](TASKS.md), section 8: the drafts that a reset leaves in Gmail, a matter that stays "Consolidation completed" when more conversations join, and a context that outlives a conversation taken off its matter.

**The four parts of PRD 2.1** (31 December 2026) were looked at in the throwaway copy of the demo before the browser run: the Dashboard's strip at 1440 pixels, at a phone's width and in the dark theme; the Tasks screen with its Reminder column, where "in 5 days" filled in the fifth day from the firm's day; the window for one new conversation with two files, one of them with a very long name, which wraps inside the window; and Bank Closing Status, empty and with two files, at three widths: bigger, no wider than the window, and both boxes down to the bottom. The two migrations were tried on a scratch copy of this PC's database before the restart, and this PC's installation runs the new code since. **Not seen:** any of it with the real Gmail or Clio, and any of the new screens in a signed-in browser on this PC, which is the owner's. That evening the owner saw "Open in Gmail" open another account than the email's. The link now goes through Google's account chooser ([DECISIONS.md](DECISIONS.md) 16.10), and Google's answer to it was looked at with an invented address, by the page it ended on and the address field only: in a browser with no Google account, the sign-in page with the address filled in; in a browser with four accounts, "Choose an account". With the mailbox signed in it was not seen.

**The contact lists from Clio** (31 December 2026) were looked at in the demo: Priority Contacts with seven clients that nobody added and the title agency that staff took from Clio, the window "Add from Clio" with the four attorneys it offers there, and the same window at a phone's width. The migration was tried on a scratch copy of this PC's database first; it deleted nothing, because both lists were empty. **With the real test Clio,** read only: this PC's installation read Clio's address book at its next regular reading and found no client with an email address, so its priority list is empty, as the rule says; our own copy of the four test matters shows the same, four clients and none with an address. Asked once more through a second, read-only copy of the API, Clio offered two contacts with an email address for each list, neither of them a client. So the real Clio takes the request with its filters and answers in the form the connector reads. **Not seen with the real Clio:** a client with an email address becoming a priority contact, a contact with more than one address, and a firm with more clients than one page of 200.

**The Excel file of the bank closing files** (31 December 2026) is written by our own code, so a sample with four invented files was opened in the real Excel on this PC, hidden and read-only, through Excel's own automation: it opened without a repair, the sheet is named "Bank Closing Status", the heading row is white bold on green (107C41), Excel's filter covers A1 to N5, the first row is frozen, a cell that held "=1+1" is text and no formula, and quotes, an ampersand, angle brackets, a line break, letters of other alphabets and an emoji came back as typed. Python's `zipfile` found no bad entry in the archive. **Not seen:** the file in another spreadsheet program, and a list of thousands of files.

**The screens of PRD 2.0** (30 December 2026) were built and tried the same day. In the throwaway copy of the demo every new screen was opened and looked at: the Dashboard with its four lists, VIP Clients with its list of contacts, Email Replies, Bank Closing Status, Matters and Tasks. That look found one fault, fixed before the browser tests ran: the time of an email was printed with a pair of format options that the server refuses, so the Dashboard showed "This page could not be loaded".

On this PC, with the real test mailbox and the real test Clio account:

| What | Result |
|---|---|
| The two migrations, on a scratch copy of this PC's database first | Applied without an error. The scratch copy was removed. |
| The first check of the mailbox after the restart | It read the 18 conversations that Gmail listed as unread in the last day and kept a row for each, one of them of the firm's own mail. The worker's log has no error. |
| The email dashboard's answer for that data | 14 emails listed, each from 83 minutes to 18 hours old, each with a link into Gmail and a search link. |
| The email replies' answer | 17 conversations, all awaiting: nobody had answered one of them. |
| Matters from the real Clio | 4 matters, 3 Open and 1 Closed, each with its client and the date it was opened. The status filter gave the 3 open ones. The test account names no responsible attorney and no practice area. |
| Tasks from the real Clio | 10 tasks, all "pending" in Clio's own word. The backend counts 9 as overdue. 8 carry a note of what Lexora did. Clio accepted the filters for in progress and for completed and had no such task. |
| One matter's own page | Its custom fields, contacts and tasks came. |
| "Open in Clio" | The address opened the matter in Clio's own web app, in a browser signed in to the test account. |

**The Dashboard was drawn again the same night** ([DECISIONS.md](DECISIONS.md) 16.9), and looked at in the copy of the demo at 1280, 1366 and 1440 pixels wide, at a phone's width and in dark mode, with each of the three mailboxes chosen in the switcher. Looking found two faults that no test had: at 1280 pixels the names on the tabs broke into two lines, so the counts under them no longer stood in one row (the page now goes by the room it has, not by the window); and the question of Disconnect, with its new third answer, let its text and its last button hang out of its box (it is wider now, and its browser test measures that nothing hangs out). A test of my own locked itself and ran until it was stopped: the helper that breaks a database statement held its lock while it ran a statement of its own.

**Not seen that day:** the new screens in a signed-in browser on this PC. The browser's session had ended, and signing in is the owner's. The answers above were read from the API itself, through a second copy of the program that ran for a few seconds on this machine only. Not tried at all: "Open in Gmail" and the search link in a real mailbox (opening an email there marks it as read), "Preview email" with a real email, a desktop alert, a printed list, a list of contacts with real addresses, and a bank closing file that a person typed.

**The walk before the product was shown to the client** (the evening of 30 December 2026 in New York, the morning of 31 December on this PC), on this PC's installation with the real test mailbox, the second test mailbox, the Clio trial account and the hosted model `openai/gpt-6.1-terra`. Every email in it was written for the test, between the two test mailboxes. The firm's test mailbox also holds a person's own mail: none of it was opened, and what the lists said about it was read as counts only.

Set up for the walk, with the owner's word for each: the second mailbox was disconnected in Lexora and its data kept; the business hours were opened to the whole day; sending of reminders was switched on for the firm's mailbox; in the Clio trial account a client with an invented email address, a matter (`00005-Whitlock`), another attorney as its related contact and one follow-up task were created; and the second mailbox got one "Send mail as" address in Gmail, a plus-address, so that it could write as that attorney.

| Step | What was seen |
|---|---|
| A new matter and task in Clio | The Tasks screen and the matter's own page showed them at once: they are read from Clio for each page. Lexora's own copy had them at the next reading of Clio, seven minutes later. |
| A client with an email address in Clio | At that reading the client stood on Priority Contacts by itself, marked "Client in Clio", with no button to remove it. **First seen with the real Clio.** |
| "Add from Clio" | For the priority list Clio offered its two contacts with an address that are no clients, and not the client; for the VIP list it offered the client too, marked as one. No field to type into. One contact was added to the priority list and removed again (the question says that every address goes), one was added to the VIP list. |
| A custom reminder | Set as "in 5 days": the day was counted from the firm's day, which was a day behind this PC's. The daily report said "Waits for the custom reminder of Jan 4, set by" the person. Changed by the calendar field, set and removed on a second task, each in the audit log. |
| The other side writes a question that nothing on file answers | A minute and a half after it arrived: matched to its matter by the sender's address and the number, the AI asked, no draft, and an item in Review: "The AI asked for a person, or could not write an answer from the conversation and the matter." |
| The other side answers in a conversation the firm began | A minute and a half after it arrived: a draft in the conversation with the label "Email Replies", to the sender alone, of one sentence that confirms what the firm itself had proposed, and no item in Review. Staff sent it from Gmail unchanged. |
| Email Replies | The unanswered email: "Awaiting staff response", unread, with its matter. The other, while the draft waited: "In progress". After staff sent the draft: "Completed", "The firm sent the last email of this conversation", with who sent it. **"Completed" first seen with a real mailbox.** |
| "Preview email" | The email's text as plain text, read at the click, with the sentence that it is not marked as read. It was still unread an hour later. |
| "Open in Gmail" | In the Chrome that is signed in to the mailbox, the link went through Google's account chooser without a stop and opened the right conversation in the right mailbox. **The click that had been the owner's to try.** |
| The conversations of the matter | Two conversations, each with who is in it and who of the firm sent each email. The first opening took eight seconds, Gmail did not answer in time, and the page said "Gmail could not be read just now"; the next opening took two seconds and showed the emails. |
| The context written by AI | Four sentences on both conversations, right in every point, with the one question that is still open. |
| One new conversation with a file | Asked for with a small text file attached. Seconds later the page said that a draft waits; in Gmail the draft is addressed to the attorney, ends with the firm's closing line and carries the file. Nothing was sent. **First draft with a file in a real mailbox:** Gmail takes the upload as its documentation says. |
| Bank Closing Status | The Excel file was caught in the page instead of saved: a workbook of six parts, a heading row and one row, the filter on every column, named with the firm's day. The sheet for the printer held the firm's name and only the column that was chosen. |
| The AI evaluation in Settings | 12 of 12 cases passed in 50 seconds. |
| The Dashboard | Its three figures, the counts of the four lists and the links of its rows were read as numbers: every link goes through the account chooser. |
| An unanswered email of a VIP on the Dashboard | The question that nothing on file answers was left unread. An hour and three minutes after it arrived it stood on the VIP Clients screen and under the Dashboard's VIP tab, with its matter and the words "Unread, and nobody of the firm has answered it after 60 minutes." **First list mark seen on a real email.** It was then opened in Gmail through its own link: at the next check, two minutes later, it was off both lists, and Email Replies still said that it waits for an answer. |
| The custom reminder on its day | Changed to the next day. Forty-seven seconds after midnight in New York the AI was asked, the reminder was written in the conversation of the first request, labelled "Task Draft (Clio)" and sent, with four lines in the audit log. The daily report said "Custom reminder of Dec 31, set by" the person, reminder day 1 of 3, sent; the Tasks screen "Reminder 1 of 3 sent." In the other mailbox it arrived in the same conversation as the request. **First reminder sent by the product in a real mailbox, and first custom reminder.** |
| The other side answers the reminder, with "Send answers" on | Forty seconds after the reply arrived the AI was asked for an answer; two seconds later the answer was a labelled draft, and two seconds after that it was sent, with the audit lines "Sent an answer to an incoming email". Seventeen seconds later the follow-up monitor had the AI read the reply: the daily report says what the attorney wrote and that staff need not act, and the Tasks screen says "The person has replied." Email Replies: "Completed", "Sent by Lexora (automatic)". **First answer sent by the product in a real mailbox.** |
| The context again, with three conversations | Six sentences on all three conversations, right in every point, with both things that are still open. |
| The follow-ups of the earlier walks, the next morning | Both went to Review: "The firm's last message in the conversation did not go to this person". That is the first finding below. |
| After the walk | Both sending switches off, each with its line in the audit log, and the business hours back to 09:00 to 19:00, Monday to Friday. The AI cost 4 cents: 20 calls, about 24,500 tokens in and 3,200 out. No call failed. |

**What the walk found: one fault in the product, fixed that night.** The first email about the new matter was sent a few minutes before Lexora had read the matter from Clio. Its recipient was held in Clio for one other matter, a closed one, so the conversation was filed under that matter, by the address alone. It stayed there: when Lexora knew the new matter, and even when the follow-up monitor sent the reminder in it for the new matter, because a conversation that had a matter was never given another one by the rules. The reminder and the report were right; the Conversations screen and the AI's context were not. Since the fix a link that was made from an address alone gives way to the firm's own words: the matter's number in what the firm wrote, or the conversation of a matter's follow-up ([DECISIONS.md](DECISIONS.md) 15.1; `TestAGuessFromAnAddressGivesWayToTheFirmsOwnWords`, which fails in three ways when the fix is broken in a copy). Seen with the real mailbox after the fix: at the next message the conversation moved to the new matter, and the matter's page listed three conversations.

Two things about the installation and its data:

- **The second test mailbox had become the firm's own.** That day its address was connected as a second mailbox of the firm and added as a user. The firm's own addresses are every mailbox on the Connections screen, connected or not, and every user; mail from a removed user's address counts as unverified from then on ([DECISIONS.md](DECISIONS.md) 4.3). The test attorney of the earlier walks has exactly that address in Clio, so her emails now count as the firm's: the conversations page calls her "The firm", a reply of hers is no reply, and her two follow-ups went to Review the next morning. The walk used another attorney, whose address is a plus-address. Disconnecting the mailbox does not undo it, and removing the user would make her emails unverified, which holds a conversation for staff. For the same reason no new call task could be produced: the rules ask for three days of reminders without a reply, and the only conversations that old are hers.
- **Clio's own page said that this was the last day of the account's trial.**

**The reading of thirteen of the AI's texts** is in [TASKS.md](TASKS.md), section 3, under the AI. In short: twelve were checked against the emails and each was right, and none invented anything; one long context was only read through. The emails to the attorney open with "Dear Counsel," as the PRD asks for an attorney's office (FR-12).

The trial setup with a real mailbox and a stand-in Clio ([deploy/README.md](deploy/README.md)) was started once with invented addresses. `TestTrialWithARealMailbox` runs it with the test's mailbox in the real one's place.

---

## 8. Not tested

- **Real services, by any automated test.** Gmail, Clio, Google sign-in and each AI provider. One run by hand is in section 7; the rest is in [TASKS.md](TASKS.md), section 3.
- **AI quality.** The tests check the form of an answer and what the system does with it, not whether a reminder reads well or a reply is judged correctly. The evaluation set in Settings is the tool for that, and its cases are invented by us.
- **What the demo cannot show in a browser.** It has one connected mailbox, no sign-in and one administrator. So no browser test covers: choosing the default mailbox, a reminder from a second mailbox, what a staff member who is limited to mailboxes sees, creating a missing label, checking a draft, choosing a matter for an unclear email, a real sign-in, the question about the firm at a first sign-in, and "Completed" in Email Replies. The API under each of them is tested. Since 31 December 2026 the browser tests do cover what a staff member sees (`09b-staff.spec.ts`), every menu screen at a phone's width and in the dark theme, and the layout preferences (`08g-appearance.spec.ts`); the dark theme is measured on the menu screens only, not on the pages of one matter or one review item. Three refusals have a unit test and no browser test: a refused action on the Priority and VIP lists, Clio being away on the Matters screen, and a refused replay of a failed job.
- **Attached files with the real Gmail, beyond one small file.** A draft with one small text file was made in a real mailbox on 30 December 2026, and a custom reminder was written and sent on its day (section 7). Not known: whether Gmail refuses a blocked file type when the draft is made or only when it is sent, and how a file name with a double quote arrives. No test uploads files near the 20 MB limit through the web app; that was tried once by hand in a small Next.js app of its own, not in this one.
- **The web app's components.** Nothing renders a component outside the browser tests. The unit tests cover the functions the components call.
- **The browser's own part of desktop alerts and printing.** No test opens the browser's print window or saves a PDF: the tests read what the page holds for the printer at that moment, on the Dashboard and on Bank Closing Status. How the sheet of the bank closing files looks was seen once in the copy with the browser set to print, at the width of a sheet turned sideways: the title, the firm's name under it, and fourteen columns that fit. A real printer and a saved PDF were not tried. On the Dashboard both are driven by a browser test, with a stand-in for the browser's alerts and for its print: that the product asks once, announces each email once, and puts every row on the sheet. The browser's permission question, the alert on a real desktop and the printed sheets themselves are not. On the four list screens and for the bank closing files they share the Dashboard's components, and only the functions behind the bank closing files' export have tests of their own.
- **The Dashboard with more than eight emails, with an email of a known matter, and with no mailbox at all,** in a browser. The demo's mailbox holds two waiting emails of people without a matter. The rule for the first eight has a unit test, the matter on an alert an API test, and "no mailbox" was looked at by hand through the switcher.
- **How many requests the email dashboard costs a busy mailbox.** Each check adds two searches, and one read for each unread conversation it has never read, at most 25 in a check. The tests count none of it against Gmail's allowance ([TASKS.md](TASKS.md), section 6).
- **A Clio that does not answer at all.** The tests answer for Clio with 401, 403, 422, 429 and 500. None lets a request to Clio hang until the 8-second limit of the screens that read Clio.
- **Old migrations with old data.** The data changes of migrations `0740`, `0780` and `0810` (follow-ups, linked conversations, aliases) have no test that upgrades a database holding rows. Every installation that exists has them applied; a new installation runs them on an empty database, which is tested.
- **Contrast in the light theme below the usual minimum for text (4.5 to 1),** measured by a browser test on 31 December 2026 and left as the owner's choice of colour: white on the brand blue and the blue "Open in Gmail" links (3.9), the red buttons (3.8), the notice that a mailbox is not being checked (4.2 to 4.4), and the Settings tabs that are not selected (4.1). The dark theme's test accepts 3.8 for the blue and red buttons.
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

**Sign-in with a password (30 December 2026) was broken on purpose eleven times** in a copy outside the repository, and its tests noticed each: five wrong passwords that do not lock, a locked address whose password is still looked at, another answer for an unknown address, a count that a right password does not start again, a change of one's own password without the current one, a new password from an administrator that leaves the person signed in, a password of any length, a password written into the audit log, a first sign-in with Google that does not ask about the firm again, a password session that answers after the address was proven with Google, and a password session that is not marked as one.

**On 29 December 2026 four more agents wrote tests for what no test ran,** package by package, with a list of the statements that were left. They added 41 test files and no product code. Most of the new tests make one database statement fail in the middle of real work and then check three things: the failure was reported and not passed off as "nothing to do", nothing was left half done, and the same work ends right once the database answers again, with one draft, one email or one task. Each agent broke its own packages on purpose in a private copy; afterwards seven more breaks were made, one for each fix of that day and one in an agent's package, and each was noticed by its test. The tests found two faults (section 7). What stayed unrun was left unrun on purpose: an error branch that valid input cannot reach is not worth a test that only runs the line.

**On 31 December 2026, before the product was shown to the client, four AI agents went through the whole product once more,** each on folders of its own: the API and the contract files; the follow-up monitor with the rules, the mailbox and Clio checks and the end-to-end stories; every other backend package; and the web app. Each had the list of statements that no test ran and a table to fill: for every route of `routes.go`, every step of PRD section 6A and every requirement, is there a test for the normal case, each refusal, another firm, a second mailbox or a limited staff member, and for Gmail, Clio, the AI and the database failing in the middle. They added 64 backend test functions (and about 80 cases to existing tables), 27 unit tests and 30 browser tests, and proved them by breaking the code in copies outside the repository:

| Part | Breaks | Noticed at once | What the rest showed |
|---|---|---|---|
| `api`, `contract` | 83 | 81 | Two tests of "two people at the same moment" passed by luck of timing. Both were rewritten to hold a database lock, so that the race happens on every run. |
| `followup`, `rules`, `sync`, `store`, `inbox`, `e2e` | 50 | 46 | Three breaks swallowed an error that PostgreSQL then reported anyway, or removed a join that row-level security makes harmless. One check passed although every mailbox's mark was cleared; its test was extended. A first run of 40 breaks was thrown away: its script started no test and called every break noticed. |
| The other backend packages | 58 | 58 | In a first pass 9 were not noticed: eight ignored database errors, whose tests now demand the cause, and one test of an approval in a second mailbox that did not notice when any mailbox's switch counted. |
| Web unit tests | 56 | 55 | One test of the mailbox choice was changed. |
| Browser tests | 28 | 26 | Proven by a wrong expectation or an injected fault, because a break needs a rebuilt copy. Two passed for a known reason: a closing animation, and a heading that is narrower than the test's limit. |

**The round found ten faults in the product, all fixed, each with a test; the walk with the real accounts that followed found an eleventh ([section 7](#7-checked-by-hand)).** In the backend: the limits of a new conversation's subject and text counted bytes, so a text with accents or curly quotes was refused as too long (`TestTheLimitsOfTheLists`); a matter field with an address and no name gave a reminder that opened "Dear —," and a call task that failed five times (`TestAFieldWithoutANameGoesToAPerson`); an unfinished reminder draft was looked up by its conversation without its mailbox (`TestAnUnfinishedDraftIsKnownByItsMailbox`); a custom reminder's draft that was held overnight and then held once more, because the firm closed between the last look at the clock and the sending or because staff completed one of its two tasks, used the custom reminder up although nothing went out, so that a call task followed the next working day (`TestACustomReminderIsNotUsedUpByADraftThatIsHeldAgain`); the emails of two mailboxes with one Gmail id were shown to the AI as written by the same side, when it wrote a matter's context (`TestAContextFromTwoMailboxes`); a page of Clio's address book that failed returned the part read so far beside the error (`TestAListThatBreaksOffGivesNothing`); a search of a contact list for a NUL character, and a daily report asked for the year 0, answered 500 where 400 is right. In the web app: on a phone the menu stayed open over the page after a tap on one of its entries, on every screen (the 17 phone tests of `08g-appearance.spec.ts`); and a session cookie with a line break in it made the password sign-in and signing out answer 500 until the cookie was deleted (`api.test.mjs`, `routes.test.mjs`).

**Tests that were wrong, corrected the same night:** `alerts.TestWhereEachAlertBegins/a_job_put_off_long_ago` depended on how busy the PC was, and a trigger in the test's own database now holds its job still; `clio.TestAnAnswerThatIsCutOffByStopping` stopped before or during the answer by chance; `sync.TestTheListsStayWhenClioCannotBeRead` made the first reading fail where it said the second; two web test files hid coverage by importing copies of the files they test; and `followup.TestTheCustomDayWithoutGmailOrTheAI`, new that night, let five cases that run at the same time share one variable, which the race detector found. And one fault in the demo's own data, which showed when the browser tests ran in the first hour after midnight in New York: five tests of the Dashboard failed, because the demo then listed three waiting emails and not two. The replies "of yesterday, 11:00" in the demo's mailbox were unread, and before 11:00 they are less than 24 hours old, which is the Dashboard's window. Every run before that had begun after 11:00. The demo's mailbox now holds those replies as read, as [README.md](README.md) describes the demo, and `standins.TestTheDemoHasTwoWaitingEmailsAndOneCanBeRead` asks for exactly two waiting emails just after midnight, at 10:00 and at 15:00; with the old data it fails at the first two hours.

Not broken on purpose: the SQL of the migrations, the stand-ins, `internal/testkit`, and most of the code that reads the colours and styles of an HTML email.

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

---

## 12. What no test runs

Measured on 31 December 2026 with `scripts/go test ./... -coverpkg=./... -coverprofile=<file>`, a statement counting as run when any package's tests ran it: 11,703 of 11,950 statements are run. The 247 others:

**133 are in the stand-in servers and the test helpers** (`cliofake` 42, `gmailfake` 46, `dbtest` 23, `testkit` 10, `authfake` 7, `aifake` 5). They are answers to requests the product never sends (a wrong filter, a wrong field, an unknown path), which catch a malformed request of our own, a few search words of Gmail that the product does not use (`subject:`, `rfc822msgid:`, `in:anywhere`, `before:`), and the lines that end a test when the test database itself fails.

**114 are in the product.** Each is an error branch that valid input and a working system do not reach, and no test was written only to run it:

| Why it cannot happen | Where (file and line) |
|---|---|
| Writing our own plain data as JSON cannot fail | `ai/client.go` 326; `alerts/alerts.go` 368; `auth/auth.go` 182; `auth/tokens.go` 35; `clio/api.go` 571; `followup/collect.go` 494, 498, 557; `followup/group.go` 1641; `followup/report.go` 174; `rules/key.go` 27; `store/store.go` 162; `api/forget.go` 113, 117 |
| Writing an email into memory cannot fail | `gmail/reply.go` 108, 118, 121, 132, 137, 142, 152 |
| Encryption and random numbers do not fail with a valid key, and the key's length is checked when the settings are read | `secrets/secrets.go` 26, 30, 41; `auth/session.go` 40; `auth/password.go` 60; `auth/auth.go` 186; `auth/connect.go` 78, 268; `auth/signin.go` 60; `auth/tokens.go` 212; `conversations/files.go` 29; `api/settings.go` 327; `cmd/luxora/main.go` 256, 304 |
| The address was checked when it was saved, or when the connection was built | `ai/client.go` 333; `ai/models.go` 59; `alerts/alerts.go` 372; `clio/api.go` 576; `auth/connect.go` 180, 190; `auth/tokens.go` 101; `connect/standins.go` 32 |
| A file that is built into the program is always there | `ai/eval.go` 93, 204; `evaluation/evaluation.go` 89, 216; `seed/seed.go` 84, 97, 142, 173; `seed/trial.go` 60; `migrations/migrations.go` 28, 82, 94; `contract/contract.go` 34 |
| A key made from ids that were just read is never empty | `conversations/newthread.go` 341, 492; `replies/reply.go` 102, 572, 597; `review/carryout.go` 455, 496, 579; `api/connections.go` 401; `followup/group.go` 944, 988, 1061, 1206, 1225, 1261 |
| The timezone, the hours or the follow-up rule were checked earlier in the same job | `replies/reply.go` 536, 792; `review/carryout.go` 330; `followup/followup.go` 365; `followup/collect.go` 158; `sync/tick.go` 75 |
| The function called returns only the kind of error that is handled just above | `followup/collect.go` 262; `followup/group.go` 405, 441, 590; `replies/reply.go` 165 |
| A draft's label is always known, an incoming email always has one, a sent message always has a date | `followup/group.go` 439, 516, 872, 1005, 1257; `replies/reply.go` 329 |
| A call task at that point has a task, a person with a name and valid hours (since the fix of 31 December a person without a usable name never gets there) | `followup/group.go` 1334, 1338 |
| The loop always returns before this line | `ai/check.go` 197; `clio/api.go` 559 |
| The text of an internal error that nobody prints, or a method that exists only for Go's error interface | `replies/replies.go` 233; `review/carryout.go` 110; `review/review.go` 81; `followup/followup.go` 270; `api/request.go` 38 |
| Two readings in one transaction, moments apart, cannot disagree | `replies/match.go` 43; `followup/report.go` 118; `api/settings.go` 219 |
| Reading a column of a known type cannot fail | `api/review.go` 85; `api/taskreminders.go` 68 |
| The number was checked by a pattern before it is read | `api/request.go` 157 |
| The contract files hold only the six kinds of JSON value, and every list in them has an element | `contract/contract.go` 74, 140 |
| The queue's settings are constants of our own | `cmd/luxora/main.go` 267, 325; `migrations/migrations.go` 116 |
| The search for a matter's conversations passes no task and no sender | `followup/thread.go` 37, 39 |
| A missing service is refused earlier | `auth/connect.go` 96 |
| A panic on a wrong constant in our own code | `core/date.go` 42 |

**Two can happen and have no test:** `cmd/luxora/main.go` 328, when the database goes away within milliseconds of two queries that worked (the program then ends with the error), and `replies/reply.go` 509, a connection lost while rows arrive, which is handled as the failure of the same query that is tested.

**In the web app** the unit tests leave these: `formatCurrency` in `src/lib/utils.ts` (lines 16 to 35), a leftover of the template that nothing calls; `|| "?"` in the same file, behind a line that has already returned for an empty name; `if (!(error instanceof ApiError)) throw error` in the seven route handlers, in `runAction` and in `refusal`, because a request that changes something only ever throws an `ApiError`; `mailboxes[0] ?? null` in `mailbox.ts`, behind a check that the list holds one; and the branch for a column past Z in `xlsx.ts`, where the sheet has fourteen columns. Plain files that no unit test loads are words, constants and wiring (`review-kinds.ts`, `size.ts`, `roles.ts`, `app-config.ts`), or need a real page and are run by the browser tests (the stores of the layout preferences and the theme).
