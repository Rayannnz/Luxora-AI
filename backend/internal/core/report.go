package core

import "time"

// DailyReport is what the follow-up monitor has found on one day (PRD section 6A step 10 and
// FR-12). It is written again whenever the monitor learns something, so it is always the state
// of the day so far.
//
// It is stored as JSON in daily_runs.report and returned by GET /v1/daily-report exactly as
// stored, so its JSON names are the API contract (backend/contract/daily-report.json).
// Every slice must be non-nil when stored: an empty list is [], never null.
type DailyReport struct {
	// Date is the firm-local date.
	Date Date `json:"date"`
	// StartedAt is when the first check of the day began, and CheckedAt when the report was
	// last brought up to date.
	StartedAt time.Time `json:"startedAt"`
	CheckedAt time.Time `json:"checkedAt"`
	// Checking is how many follow-ups are being looked at right now. Their lines can still change.
	Checking int          `json:"checking"`
	Counts   ReportCounts `json:"counts"`
	// Errors lists failed tools and integrations. A failure is always reported here; it is
	// never reported as "no reminders needed".
	Errors       []ReportError      `json:"errors"`
	Responses    []ReportResponse   `json:"responses"`
	StaffEngaged []ReportEngagement `json:"staffEngaged"`
	Reminders    []ReportReminder   `json:"reminders"`
	CallTasks    []ReportCallTask   `json:"callTasks"`
	Exceptions   []ReportException  `json:"exceptions"`
}

type ReportCounts struct {
	TasksRetrieved        int `json:"tasksRetrieved"`
	FollowUpsKept         int `json:"followUpsKept"`
	FollowUpsSkipped      int `json:"followUpsSkipped"`
	FollowUpsNotProcessed int `json:"followUpsNotProcessed"`
}

type ReportError struct {
	Source  string `json:"source"` // "Gmail", "Clio" or "AI"
	Message string `json:"message"`
}

type ReportResponse struct {
	ID               string `json:"id"`
	Matter           string `json:"matter"`
	Person           string `json:"person"`
	Summary          string `json:"summary"`
	NeedsStaffAction bool   `json:"needsStaffAction"`
}

type ReportEngagement struct {
	ID       string `json:"id"`
	Matter   string `json:"matter"`
	Person   string `json:"person"`
	Evidence string `json:"evidence"`
}

type ReportReminder struct {
	ID          string     `json:"id"`
	Person      string     `json:"person"`
	Matter      string     `json:"matter"`
	Reason      string     `json:"reason"`
	ReminderDay int        `json:"reminderDay"` // 1, 2 or 3
	Label       GmailLabel `json:"label"`
	// Sent is true when the system sent the reminder itself, because the firm's administrator
	// switched sending on. False means a draft that waits in Gmail for a person to send.
	Sent bool `json:"sent"`
}

type ReportCallTask struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Matter string `json:"matter"`
	State  string `json:"state"` // "proposed", "created" or "already_open"
	Detail string `json:"detail"`
	// ReviewID is the review item to open, such as "R-1042". Empty when there is none.
	ReviewID string `json:"reviewId,omitempty"`
}

type ReportException struct {
	ID string `json:"id"`
	// Kind is "no_thread", "person_unclear", "missing_clio_data", "excluded_matter" or
	// "integration_error".
	Kind     string `json:"kind"`
	Matter   string `json:"matter"`
	Task     string `json:"task"`
	Detail   string `json:"detail"`
	ReviewID string `json:"reviewId,omitempty"`
}

// ReviewPayload is what review_items.payload holds: the details of one item that waits for
// a person. The feature packages write it; the API reads it to build the review screen's
// answer and to carry out an approved change.
//
// It must never hold a token or a key, and it does not hold email text other than the draft
// the system itself wrote.
type ReviewPayload struct {
	// MatterLabel and TaskName are what the screen shows, kept as they were when the item
	// was raised: "2026-0377 · Delgado purchase", "Follow up with lender re: payoff letter".
	MatterLabel string `json:"matterLabel,omitempty"`
	TaskName    string `json:"taskName,omitempty"`

	// CustomFields are only the Clio fields relevant to this item, each with where it came
	// from (PRD FR-04).
	CustomFields []ReviewField     `json:"customFields,omitempty"`
	Evidence     []ReviewEvidence  `json:"evidence,omitempty"`
	Candidates   []ReviewCandidate `json:"candidates,omitempty"`

	// Draft is the text of the draft as the system wrote it. GmailDraftID is the draft in
	// Gmail, and ReplyToMessageID is the message it replies to, which is the message the
	// Gmail label goes on.
	Draft            string `json:"draft,omitempty"`
	GmailDraftID     string `json:"gmailDraftId,omitempty"`
	ReplyToMessageID string `json:"replyToMessageId,omitempty"`
	// DraftTo and DraftCc are the draft's recipients, kept so that an edited draft is
	// written back to Gmail to the same people.
	DraftTo []Address `json:"draftTo,omitempty"`
	DraftCc []Address `json:"draftCc,omitempty"`

	ProposedChange *ProposedChange `json:"proposedChange,omitempty"`
}

type ReviewField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Source string `json:"source"` // for example "Clio matter 2026-0377, custom field"
}

type ReviewEvidence struct {
	Source      string `json:"source"`    // "Gmail" or "Clio"
	Reference   string `json:"reference"` // a thread id, a task id, a mailbox address
	Description string `json:"description"`
}

// ReviewCandidate is one matter an unclear email might belong to.
type ReviewCandidate struct {
	ID         string  `json:"id"`
	Matter     string  `json:"matter"`
	Task       string  `json:"task"`
	Confidence float64 `json:"confidence"`
	Evidence   string  `json:"evidence"`
	// MatterID and TaskID are our own ids for the matter and task, used when a person picks
	// this candidate. TaskID is empty when the matter has no matching task.
	MatterID string `json:"matterId,omitempty"`
	TaskID   string `json:"taskId,omitempty"`
}

// ProposedChange is a change to Clio that waits for approval. Summary, Fields and Note are
// shown to the reviewer. CreateTask is what is carried out if they approve.
type ProposedChange struct {
	Summary    string        `json:"summary"`
	Fields     []NameValue   `json:"fields"`
	Note       string        `json:"note"`
	CreateTask *ProposedTask `json:"createTask,omitempty"`
}

type NameValue struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// ProposedTask is a Clio task to create after approval. IdempotencyKey goes into the
// execution ledger, so approving twice creates one task.
type ProposedTask struct {
	MatterProviderID string `json:"matterProviderId"`
	Name             string `json:"name"`
	Description      string `json:"description"`
	Priority         string `json:"priority"`
	DueDate          Date   `json:"dueDate"`
	AssigneeID       string `json:"assigneeId"`
	IdempotencyKey   string `json:"idempotencyKey"`
}
