package rules

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"luxora/backend/internal/core"
)

// Key turns an action and its named parts into a stable idempotency key (PRD FR-09). The order
// of the parts does not matter. An empty part is an error: two different actions that both
// lack an id would otherwise share a key, and one would be skipped as already done.
func Key(action string, parts map[string]string) (string, error) {
	if action == "" || len(parts) == 0 {
		return "", fmt.Errorf("rules: an idempotency key needs an action and parts")
	}
	for name, value := range parts {
		if value == "" {
			return "", fmt.Errorf("rules: idempotency key for %s has no %s", action, name)
		}
	}
	// JSON quotes the values and sorts the names, so no two sets of parts read the same.
	text, err := json.Marshal([]any{action, parts})
	if err != nil {
		return "", fmt.Errorf("rules: %w", err)
	}
	sum := sha256.Sum256(text)
	return hex.EncodeToString(sum[:]), nil
}

// ReminderDraftKey allows one reminder draft per thread per firm-timezone date (section 6A, step 8).
// mailboxID is our id of the mailbox the thread is in: Gmail's thread ids are unique within one
// mailbox only, and a firm can have several.
func ReminderDraftKey(firmID, mailboxID, threadID string, date core.Date) (string, error) {
	return Key("reminder_draft", map[string]string{"firm": firmID, "mailbox": mailboxID, "thread": threadID, "date": keyDate(date)})
}

// keyDate leaves a zero date empty, so that Key refuses it.
func keyDate(d core.Date) string {
	if d.IsZero() {
		return ""
	}
	return d.String()
}

// ReplyDraftKey allows one reply draft per incoming email.
func ReplyDraftKey(firmID, incomingMessageID string) (string, error) {
	return Key("reply_draft", map[string]string{"firm": firmID, "message": incomingMessageID})
}

// SendKey allows one sending per reminder draft. draftKey is the key the draft was created
// under (ReminderDraftKey), so a reminder is sent once whoever asks for it: the look that wrote
// it, or a later look that finds it waiting.
func SendKey(firmID, draftKey string) (string, error) {
	return Key("send_draft", map[string]string{"firm": firmID, "draft": draftKey})
}

// AnswerSendKey allows one answer to be sent per incoming email, by the email's own Message-ID
// header. That header is the same in every mailbox the email reached, so an email that two
// connected mailboxes both received is answered once. It is also the same for the job that
// wrote the answer and for the person who approves it.
func AnswerSendKey(firmID, messageIDHeader string) (string, error) {
	return Key("send_answer", map[string]string{"firm": firmID, "message": messageIDHeader})
}

// LabelKey allows one application of a label to a message.
func LabelKey(firmID, messageID string, label core.GmailLabel) (string, error) {
	return Key("apply_label", map[string]string{"firm": firmID, "message": messageID, "label": string(label)})
}

// CallTaskKey allows one call task per person per matter per round of follow-ups (section 6A,
// step 9): firm, matter, person, and the date the round started. Take that date from
// ReminderHistory.RoundStarted. It stays the same through a round, and a later round gets a new
// key. A new round does not prove the last call task is done: still check for a pending one.
func CallTaskKey(firmID, matterID string, person Person, roundStarted core.Date) (string, error) {
	return Key("call_task", map[string]string{
		"firm": firmID, "matter": matterID, "person": person.Key(), "round": keyDate(roundStarted),
	})
}
