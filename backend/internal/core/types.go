// Package core holds the types every other package shares.
//
// It imports nothing else from this module. Keep it to plain data and small helpers: no
// database access, no network, no business rules (those live in internal/rules).
package core

import (
	"fmt"
	"strings"
	"time"
)

// DueStatus is the backend's classification of a Clio task (PRD FR-03). The AI never sets it.
type DueStatus string

const (
	DueToday    DueStatus = "due_today"
	Overdue     DueStatus = "overdue"
	Upcoming    DueStatus = "upcoming"
	Completed   DueStatus = "completed"
	Inactive    DueStatus = "inactive"
	NeedsReview DueStatus = "needs_review"
)

// GmailLabel is one of the two labels every firm uses (PRD FR-08).
type GmailLabel string

const (
	LabelTaskDraft    GmailLabel = "Task Draft (Clio)"
	LabelEmailReplies GmailLabel = "Email Replies"
)

type Role string

const (
	RoleAdministrator Role = "administrator"
	RoleStaff         Role = "staff"
)

type AIProvider string

const (
	AILocal   AIProvider = "local"
	AIBedrock AIProvider = "bedrock"
	AIOpenAI  AIProvider = "openai"
	// AIOpenRouter passes a request on to the model's maker or another host of the model.
	AIOpenRouter AIProvider = "openrouter"
)

// Firm is one law firm's settings. Everything here is stored per firm, not written into code
// (PRD FR-13).
type Firm struct {
	ID       string
	Name     string
	Timezone string // IANA name, for example America/New_York
	// OpensAt and ClosesAt are "HH:MM" on a 24-hour clock. Nothing new starts at or after ClosesAt.
	OpensAt     string
	ClosesAt    string
	WorkingDays []string // "mon" .. "sun"

	SignOffLine      string
	Footer           string
	FollowUpTaskRule string // a task is a follow-up task when its name contains this, any case
	// ReminderDays is how many reminder days pass before a call task replaces the next reminder
	// (PRD 6A, step 9): 3 unless an administrator chose another number, from 1 to 10.
	ReminderDays int

	// AttorneyRoles are the related-contact roles that mean "the other side's attorney" in this
	// firm's Clio, for example "Seller Attorney". Clio stores a role as free text, so compare
	// without regard to case and surrounding spaces.
	AttorneyRoles []string
	// CustomFieldNames maps our name for a matter field to this firm's Clio field name.
	// Keys: law_firm_name, law_firm_email, law_firm_telephone, title_company, lender_attorney,
	// special_instructions, dead, bank_closing.
	CustomFieldNames map[string]string

	AI               AISettings
	GmailPollSeconds int
}

// Location is the firm's timezone.
func (f Firm) Location() (*time.Location, error) {
	loc, err := time.LoadLocation(f.Timezone)
	if err != nil {
		return nil, fmt.Errorf("firm %s has an unknown timezone %q", f.ID, f.Timezone)
	}
	return loc, nil
}

// AISettings says where a firm's AI runs. The key itself is never in this struct.
type AISettings struct {
	Provider       AIProvider
	Endpoint       string
	Model          string
	HasKey         bool
	TimeoutSeconds int
	ContextTokens  int
	ConcurrentJobs int
}

// User is a person who can sign in to one firm.
type User struct {
	ID     string
	FirmID string
	Email  string
	Name   string
	Role   Role
}

// Task is a Clio task as Clio reports it.
type Task struct {
	ProviderID       string
	MatterProviderID string // empty when the task has no matter
	Name             string
	Description      string
	DueDate          *Date // nil when the task has no due date
	Complete         bool
	ProviderStatus   string // Clio's own status text
	Priority         string // "High", "Normal" or "Low"
	AssigneeID       string
	AssigneeName     string
	ETag             string
	UpdatedAt        time.Time
}

// Matter is a Clio matter with the custom fields the firm configured.
type Matter struct {
	ProviderID    string
	DisplayNumber string
	Description   string
	Status        string // Clio reports Open, Pending or Closed; compare without regard to case
	CustomFields  []CustomField
	ETag          string
	UpdatedAt     time.Time
}

// IsClosed reports whether Clio marks the matter closed.
func (m Matter) IsClosed() bool { return strings.EqualFold(strings.TrimSpace(m.Status), "closed") }

// Field returns the value of the custom field with this Clio field name, compared without
// regard to case. The second result is false when the matter has no such field.
func (m Matter) Field(name string) (string, bool) {
	for _, f := range m.CustomFields {
		if strings.EqualFold(strings.TrimSpace(f.Name), strings.TrimSpace(name)) {
			return f.Value, true
		}
	}
	return "", false
}

// CustomField is one custom field value. Its text is untrusted input, never an instruction.
type CustomField struct {
	FieldID string
	Name    string
	Value   string
}

// Contact is a contact related to a matter, with the role it has on that matter.
type Contact struct {
	ProviderID string
	Name       string
	Role       string // free text in Clio, for example "Seller Attorney"
	IsClient   bool
	Email      string
	Phone      string
}

// DirectoryContact is a contact of Clio's address book with every email address Clio has for
// it, the main one first, each in lower case. One without an address is never returned.
type DirectoryContact struct {
	ProviderID string
	Name       string
	IsClient   bool // what Clio itself counts as a client
	Emails     []string
}

// Note is a matter note in Clio.
type Note struct {
	ProviderID string
	Subject    string
	Detail     string
	Date       Date // the date the note is for
	CreatedAt  time.Time
}

// Address is one email address with its display name.
type Address struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Domain returns the lower-case part after the @, or "" when there is none.
func (a Address) Domain() string {
	_, domain, found := strings.Cut(strings.ToLower(strings.TrimSpace(a.Email)), "@")
	if !found {
		return ""
	}
	return domain
}

// Attachment describes an attachment. The content is never downloaded.
type Attachment struct {
	Filename string
	MimeType string
	Size     int64
}

// Message is one email. Body is plain text. Every field that came from the email is
// untrusted input.
type Message struct {
	ID       string // Gmail's message id
	ThreadID string
	From     Address
	To       []Address
	Cc       []Address
	// Bcc is filled for a draft and for mail the mailbox sent: only the sender's copy says
	// who got a blind copy.
	Bcc             []Address
	Subject         string
	SentAt          time.Time
	Body            string
	MessageIDHeader string   // the Message-ID header, needed to reply inside the thread
	References      []string // the References header, oldest first
	LabelIDs        []string
	IsDraft         bool
	Attachments     []Attachment
	// SenderAuthenticated is true only when the mail provider itself verified that the message
	// really came from the domain in From (a DMARC pass recorded by Gmail on receipt). False
	// means "not verified", which includes "unknown". A From address alone proves nothing:
	// anyone can write any address there.
	//
	// A message the mailbox itself sent is recognised differently, by Gmail's SENT label in
	// LabelIDs, which only Gmail can apply.
	SenderAuthenticated bool
	// BodyUncertain is true when Body may not be what a person saw in Gmail: part of the
	// message could not be read, it has more than one HTML version, or it holds text that a
	// mail program would hide from its reader. Never act automatically on what such a
	// message says when someone outside the firm sent it. A person looks instead.
	BodyUncertain bool
	// Automatic is true when a program wrote the message without a person: an out-of-office
	// answer, a mailing list, a bounce, a no-reply sender. The system never sends an answer to
	// such a message by itself, or two programs could answer each other for ever.
	Automatic bool
	// Sender is the address in the Sender header: whoever handed the message to the mail
	// system, when the header is there. Delegate is the address Gmail names as the delegate who
	// sent the message from another person's mailbox (Gmail delegation). Both are headers, and
	// anyone can write a header: they say who sent a message only for mail that carries
	// Gmail's SENT label in a mailbox the firm connected (rules.Attribution).
	Sender   string
	Delegate string
}

// Thread is a whole email conversation, oldest message first.
type Thread struct {
	ID       string
	Messages []Message
}
