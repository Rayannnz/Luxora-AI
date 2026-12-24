// Package e2e holds the end-to-end tests: whole chains through the program's own wiring
// (internal/app and internal/api), on a real database, with stand-in Gmail, Clio and AI servers.
//
// A test acts and looks only from outside. It puts mail in the stand-in mailbox and tasks in the
// stand-in Clio, moves the clock, inserts the scheduler's ticks and calls the HTTP API as the web
// app does. It checks drafts, labels, tasks and what the API answers. setup_test.go has the
// shared parts. o.drafts checks the format and the recipients of every draft in every test.
//
// Run them with: scripts/go test ./e2e/...
//
// # The acceptance criteria (PRD section 13, version 1.3) and the tests that check them
//
// A name without a package is a test of this package. "Not automated" gives the reason.
//
//	| Criterion | Checked by |
//	|---|---|
//	| Gmail can be connected using approved OAuth scopes, including permission to create drafts and apply labels. | TestANewFirmFromSignInToItsFirstReport; api.TestConnectingThroughTheAPI; auth.TestConnectingAndUsingGmail. All against a stand-in Google. Not automated: Google's own consent page and its approval of the scopes, which need a registered app and a real account. |
//	| New Gmail events are ingested and deduplicated. | TestAnyOtherEmail; TestTwoWorkersAndTwoTicksAtOnce; sync.TestMailboxCheck; sync.TestMessageReportedTwiceIsRecordedOnce; replies.TestSameMessageTwiceAndJobTwiceGiveOneDraft |
//	| Full thread context can be retrieved. | gmail.TestThreadAsPlainText; replies.TestLongConversation; api.TestAReviewItemShowsItsConversation |
//	| Missed Gmail events can be recovered through reconciliation. | TestStoppedInTheMiddle (mail that came while the program was down); TestSwitchedOffOvernight (a night with the program off, and a history position that expired); sync.TestExpiredHistoryLeadsToFullResync; sync.TestFailedCheckLosesNothing; gmail.TestExpiredHistoryThenFullResynchronisation |
//	| Clio tasks can be retrieved and paginated correctly. | clio.TestTasksDueByReadsEveryPage; clio.TestTask; sync.TestClioCopy |
//	| Associated matters can be retrieved where authorized. | clio.TestMattersInBatchesWithCustomFields; clio.TestRelatedContacts; followup.TestExcludedMattersAreSkippedAndCounted (a task whose matter Clio does not give) |
//	| The firm's custom-field locations and identifiers are verified. | Not automated: a person compares the names in Settings with the firm's real Clio account. That the names in Settings are the ones used is checked by TestTheFieldForDeadMattersIsRenamed and api.TestClioSettings. |
//	| Due-today and overdue classification passes timezone and daylight-saving tests. | rules.TestClassify; rules.TestBusinessHours; core.TestDate; TestAWeekendPasses (both changes of the clocks); TestTheDaysOnWhichTheClocksChange; TestAFirmInAnotherTimezone |
//	| Email-to-task matching shows evidence and handles ambiguity safely. | TestAnUnclearEmailWaitsForAMatter; rules.TestMatchEmail; rules.TestDecideMatch; replies.TestAmbiguousMatchWaitsForAPersonThenDraftsOnce |
//	| AI output follows the approved schema and is validated. | TestInvalidAnswersFromTheAIReachAPerson; TestARefusedAnswerIsExplainedAndAChangeInClioBringsTheFollowUpBack; ai.TestCheckFollowUp; ai.TestCheckReply; ai.TestTextRules; ai.TestSchemasArePortable |
//	| The firm's prompt/instruction version is recorded for each recommendation. | TestADayWithTheMonitor (a reminder, in the audit log); TestAnyOtherEmail (a review item); replies.TestClearMatchGivesOneLabelledDraftInTheConversation |
//	| Out-of-hours events are queued and not processed for normal actions. | TestAWeekendPasses; TestALookThatIsUnfinishedAtClosing; TestADayOnWhichTheFirmIsClosed; TestLongerHoursReleaseWhatWaits; replies.TestMessageOutsideHoursWaitsForTheOpening; review.TestAnApprovalOutsideBusinessHoursWaits |
//	| Staff can approve, edit, and reject recommendations. | TestAnyOtherEmail; TestADayWithTheMonitor; review.TestDraftDecisions; api.TestApprovingThroughTheAPI |
//	| Every external email is created as a labeled Gmail draft and is never sent automatically in the first release. | gmail.TestNothingCanSend; TestTheFormatOfEveryEmail; TestAnyOtherEmail; TestADayWithTheMonitor |
//	| Every external draft or sent message is labeled with either Task Draft (Clio) or Email Replies. | TestTheFormatOfEveryEmail; rules.TestLabelFor; drafts.TestCreateOnce |
//	| Task-driven external mail receives the Task Draft (Clio) label. | TestADayWithTheMonitor; TestTheFormatOfEveryEmail; followup.TestReminderIsALabelledReplyInTheThread |
//	| Incoming-email replies receive the Email Replies label. | TestAnyOtherEmail; TestAReplyToAFollowUp; replies.TestClearMatchGivesOneLabelledDraftInTheConversation |
//	| A draft or send is not treated as complete if the required label cannot be applied. | TestAFailedJobIsReplayed; followup.TestLabelNeverAppliedLeavesNoDraft; followup.TestMissingLabelIsAnErrorUntilTheLabelExists; replies.TestMissingLabelLeavesNoDraftAndIsReported; drafts.TestNothingIsLeftBehind |
//	| Clio updates require explicit authorization and approval. | TestADayWithTheMonitor; TestTwoFirmsOnOneInstallation; TestTheApproverLeavesOvernight; review.TestApprovingCreatesOneTask; review.TestSomeoneWhoMayNoLongerApprove |
//	| Duplicate actions are prevented. | TestStoppedInTheMiddle; TestTwoWorkersAndTwoTicksAtOnce; ledger.TestAnActionIsDoneOnce; ledger.TestManyWorkersOneAction; TestAnApprovalWhoseLastWriteFails; ledger.TestALateFailureDoesNotUndoASuccess |
//	| Failures, retries, and manual replays are observable. | TestAFailedJobIsReplayed; TestGmailAccessIsRevoked; TestTheAIIsUnreachableAndComesBack; TestAccessEndsAndIsGivenAgain; replies.TestUnavailableToolIsRetriedThenGivenToAPerson; alerts.TestEachConditionIsReportedOncePerDay |
//	| Audit records capture every approval and external action. | TestADayWithTheMonitor; TestAnyOtherEmail; TestAReplyToAFollowUp; review.TestApprovingCreatesOneTask; ledger.TestAnActionIsDoneOnce; db.TestAuditLogIsAppendOnly |
//	| A follow-up task whose person has replied gets no reminder. | TestADayWithTheMonitor; followup.TestPersonWhoRepliedGetsNoReminder; rules.TestDecide |
//	| A follow-up task gets no reminder when staff engaged that day. | TestADayWithTheMonitor; followup.TestStaffEngagementTodayMeansNoReminder; followup.TestEngagementThatCannotBeCheckedMeansNoReminder |
//	| At most one reminder is created per thread per day, and drafts are not counted as reminders. | TestAFollowUpThatDidNotChangeIsNotAnalysedAgain; TestStoppedInTheMiddle; followup.TestDraftIsNotAReminderDay; followup.TestTwoPeopleInOneThreadGetOneDraft |
//	| After three reminder days without a reply, one High-priority call task is created or proposed, and never duplicated. | TestADayWithTheMonitor; TestTwoWorkersAndTwoTicksAtOnce; followup.TestThreeReminderDaysGiveOneCallTaskProposal; TestFromTheFirstReminderToTheCall (six working days lived through) |
//	| Every AI-drafted email ends with "Regards," and the firm's sign-off line ("Baksh Law Closing" for the first firm), with no personal name after "Regards,". | TestTheFormatOfEveryEmail, and every test that reads o.drafts; rules.TestSalutationAndComposeEmail; rules.TestValidateSentences |
//	| The daily report is kept up to date through the day and reports tool failures as errors. | TestADayWithTheMonitor; TestAReplyToAFollowUp; TestClioIsDownAndComesBack; TestGmailAccessIsRevoked; TestTheReportKeepsWhatHappenedEarlierInTheDay; TestTheReportShowsThatTheCallTaskWasCreated |
//	| A follow-up is looked at again when an email arrives in its conversation, and within 15 minutes of a change to its task or matter in Clio. A follow-up that has not changed is not analysed again. | TestAReplyToAFollowUp; TestATaskThatFallsDueLaterIsPickedUpAtTheNextLook; TestACorrectionInClioIsPickedUpAtTheNextLook; TestAnAddressIsCorrectedInClio; TestATaskThatIsRenamedToAnotherPerson; TestAFollowUpThatDidNotChangeIsNotAnalysedAgain |
//	| A reply that arrives before staff have sent the reminder takes the unsent draft back and is reported as a response. | TestAReplyToAFollowUp; TestAReplyLeavesADraftThatAPersonChanged; followup.TestReplyTakesBackTheUnsentReminder |
//	| A test shows that one firm cannot read another firm's records. | TestTwoFirmsOnOneInstallation; TestWhatOneFirmChangesLeavesTheOtherAlone; db.TestOneFirmCannotReachAnotherFirmsRows; db.TestEveryFirmTableIsProtected; api.TestOneFirmCannotReachAnotherFirmsRecords |
//	| An administrator can switch the AI provider, and the change is in the audit log. | TestAnotherAIProviderIsChosenAndEvaluated; TestSettingsChangedWhileAnEmailWaits; api.TestAISettingsRules |
//	| The follow-up criteria above pass on each AI provider the firm may use. | Not automated: it needs the real models and their keys, and tests never call them. An administrator runs the evaluation set against the saved provider in Settings, or `luxora eval` does. That this works is checked by TestAnotherAIProviderIsChosenAndEvaluated, against a stand-in. |
//	| Staff can complete a full day in the web app without anyone touching the database. | In part: TestANewFirmFromSignInToItsFirstReport and TestADayWithTheMonitor do every step of the day through the API the web app calls. The screens themselves are driven by the browser tests in `web/e2e`, against the demo: the report, an approval, the answer to a reply, settings and users. |
//	| Security and privacy review is completed. | Not automated: it is a review by people. Tests that support it: TestMailThatCannotBeTrusted; TestTwoFirmsOnOneInstallation; auth.TestNothingIsKeptInTheClear; ai.TestUntrustedTextStaysInItsBlock. |
package e2e
