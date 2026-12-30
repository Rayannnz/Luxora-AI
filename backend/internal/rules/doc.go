// Package rules holds the business rules of the Gmail + Clio task assistant as pure functions.
//
// Nothing here reads a database, the network or the clock, and nothing logs. The caller loads
// the data, passes "today" or "now" in, and acts on the answer. All email and Clio text is
// untrusted: it is searched and compared, never followed as an instruction.
//
// When a rule cannot be decided safely the function returns a *ReviewError. That means "queue
// this for a person", not "something broke". Its Reason holds no email or Clio text.
//
// # Which messages can be relied on
//
// Anyone can write any From address, and a message can carry text its reader never sees
// (core.Message.BodyUncertain). So outside mail with an unverified sender or uncertain text is
// never acted on automatically:
//
//   - The firm's: Gmail's SENT label, or SenderAuthenticated and exactly a known firm address.
//     BodyUncertain does not matter here: the firm wrote it.
//   - Claims the firm (a known address or its domain) without that proof: a *ReviewError from
//     the thread functions, and "unknown" from CheckEngagement.
//   - Outside, authenticated, and with certain text: Response.FromPerson or Response.FromOthers. This includes an
//     unknown address at the firm's own domain.
//   - Outside, and not authenticated or with uncertain text: Response.Unverified. It restarts no count, and Decide holds
//     the follow-up for staff until the firm writes again.
//
// In matching, an unverified sender, a matching domain or a matter number alone is weak evidence
// that always leaves the choice to a person. So is every match for a message with BodyUncertain.
//
// # Due status (FR-03)
//
//   - Classify
//
// # Business hours (FR-10)
//
//   - NewBusinessHours, BusinessHours.IsOpen, BusinessHours.NextOpening, BusinessHours.NextBusinessDay
//
// # Gmail label (FR-08)
//
//   - DraftOrigin, LabelFor
//
// # Follow-up reminders (section 6A), in the order the steps run
//
//   - Select: IsFollowUpTask, MatterExclusion, FollowUpMailbox, MatterMailbox
//   - Identify the person: IdentifyPerson, Person
//   - Group: GroupFollowUps, TaskReason
//   - Thread: ChooseThread
//   - Response: FindResponse
//   - Staff engagement: CheckEngagement
//   - Reminder days: CountReminderDays, DatesIn, CompareLoggedDates
//   - Decide: Decide
//   - Call task: NewCallTask
//
// # Email text (FR-12)
//
//   - Salutation, ValidateSentences, ComposeEmail
//
// # Email to matter (FR-05)
//
//   - MatchEmail, DecideMatch
//
// # Idempotency keys (FR-09)
//
//   - Key, ReminderDraftKey, ReplyDraftKey, LabelKey, CallTaskKey (per round, see ReminderHistory.RoundStarted)
package rules

// ReviewError means a rule could not be decided safely and a person must look. Test for it
// with errors.As. Reason is a sentence that can be shown to staff.
type ReviewError struct{ Reason string }

func (e *ReviewError) Error() string { return "rules: needs a person: " + e.Reason }

func review(reason string) error { return &ReviewError{Reason: reason} }
