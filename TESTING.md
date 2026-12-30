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

- The backend has 995 test functions in 31 packages (30 December 2026; 989 on 29 December, 795 on 25 December). Many hold several cases. They run the real code on a real PostgreSQL, with stand-in Gmail, Clio and AI servers and a clock that the test sets.
- The web app has 112 unit tests for its data shapes, forms, sign-in routes, proxy and Server Actions, and 70 browser tests that drive every screen in Chrome against a copy of the demo: 64 in the main run, 2 that need a copy of their own, and 4 for automatic sending.
- **The tests were themselves tested.** On 25 December 2026 a separate AI agent, which had written none of the code and none of the tests, broke the backend on purpose 324 times. The tests noticed 271 breaks at once. 43 breaks showed a hole, and each hole now has a test. 10 changed nothing that is promised. [Section 9](#9-do-the-tests-notice-a-fault) has the table.
- **The tests run 97.5% of the backend's statements** (30 December 2026: 10,360 of 10,631 in the coverage profile, measured with `-coverpkg=./...`; `go tool cover -func` prints 97.4% as its total; 6 of 953 functions are run by no test). It was 97.6% on 29 December, 91.0% that morning, 92.0% on 25 December and 86.8% on 24 December. The 271 statements that are left are mostly errors that cannot happen with valid input, such as encoding a plain struct; nobody wrote a test that only runs such a line.
- **No automated test calls a real Google, Gmail, Clio or AI service.** The product ran once with real accounts, on 23 and 24 December 2026 ([section 7](#7-checked-by-hand)). What depends on how those services really behave and is still untried is in [TASKS.md](TASKS.md), section 3.
- **The AI's quality is not tested:** whether a reminder reads well, and whether a model judges a reply correctly. The tests check the form of an answer and what the system does with it.
- Last full run, 30 December 2026, after sign-in with a password, the new look (PRD 1.9) and the two faults that their first try and its review found: `scripts/go vet ./...` is clean and all 31 packages pass. In `web/`, `npm run check` (one known warning), the 112 unit tests and `npm run build` pass, and the browser tests passed on a fresh copy: 64 of 64 in the main run. The six that need copies of their own were not run again. In the built copy the sign-in picture, the Google icon and the tab icon were each asked for and served.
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
npm run test:browser           # 62 tests, about six minutes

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
| `followup` | 145 | `gmail`, `ai` | 47 each | `alerts` | 14 |
| `api` | 107 | `drafts` | 42 | `ledger`, `cmd/luxora` | 13 each |
| `replies` | 98 | `clio` | 35 | `core` | 11 |
| `review` | 69 | `db`, `conversations` | 20 each | `migrations`, `connect`, `config` | 8 each |
| `rules` | 61 | `store` | 17 | `seed` | 7 |
| `sync`, `auth` | 54 each | `evaluation` | 15 | others | 22 |
| `e2e` | 52 | | | | |

Counted on 29 December 2026.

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

The trial setup with a real mailbox and a stand-in Clio ([deploy/README.md](deploy/README.md)) was started once with invented addresses. `TestTrialWithARealMailbox` runs it with the test's mailbox in the real one's place.

---

## 8. Not tested

- **Real services, by any automated test.** Gmail, Clio, Google sign-in and each AI provider. One run by hand is in section 7; the rest is in [TASKS.md](TASKS.md), section 3.
- **AI quality.** The tests check the form of an answer and what the system does with it, not whether a reminder reads well or a reply is judged correctly. The evaluation set in Settings is the tool for that, and its cases are invented by us.
- **What the demo cannot show in a browser.** It has one connected mailbox, no sign-in and one administrator. So no browser test covers: choosing the default mailbox, a reminder from a second mailbox, what a staff member who is limited to mailboxes sees, creating a missing label, checking a draft, choosing a matter for an unclear email, a real sign-in, and what staff see. The API under each of them is tested. Dark mode, the layout preferences and small screens have no test.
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

**Sign-in with a password (30 December 2026) was broken on purpose eleven times** in a copy outside the repository, and its tests noticed each: five wrong passwords that do not lock, a locked address whose password is still looked at, another answer for an unknown address, a count that a right password does not start again, a change of one's own password without the current one, a new password from an administrator that leaves the person signed in, a password of any length, a password written into the audit log, a first sign-in with Google that does not ask about the firm again, a password session that answers after the address was proven with Google, and a password session that is not marked as one.

**On 29 December 2026 four more agents wrote tests for what no test ran,** package by package, with a list of the statements that were left. They added 41 test files and no product code. Most of the new tests make one database statement fail in the middle of real work and then check three things: the failure was reported and not passed off as "nothing to do", nothing was left half done, and the same work ends right once the database answers again, with one draft, one email or one task. Each agent broke its own packages on purpose in a private copy; afterwards seven more breaks were made, one for each fix of that day and one in an agent's package, and each was noticed by its test. The tests found two faults (section 7). What stayed unrun was left unrun on purpose: an error branch that valid input cannot reach is not worth a test that only runs the line.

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
