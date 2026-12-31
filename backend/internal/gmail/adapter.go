package gmail

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"
	gmailapi "google.golang.org/api/gmail/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"luxora/backend/internal/core"
)

const (
	me = "me" // the mailbox the token belongs to

	// defaultRetryAfter is used when Gmail rate limits without saying for how long. Its quotas
	// are counted per minute.
	defaultRetryAfter = time.Minute
)

// Adapter is the Client that talks to Google.
type Adapter struct {
	users *gmailapi.UsersService
}

var _ Client = (*Adapter)(nil)

// New connects to the mailbox the token source gives access to. The caller owns storing and
// refreshing tokens. Tests pass option.WithEndpoint with the address of a gmailfake server.
func New(ctx context.Context, tokens oauth2.TokenSource, opts ...option.ClientOption) (*Adapter, error) {
	if tokens == nil {
		// Without this the library would look for credentials on the machine instead.
		return nil, errors.New("gmail: a token source is required")
	}
	service, err := gmailapi.NewService(ctx, append([]option.ClientOption{option.WithTokenSource(tokens)}, opts...)...)
	if err != nil {
		return nil, fmt.Errorf("gmail: %w", err)
	}
	return &Adapter{users: service.Users}, nil
}

func (a *Adapter) Profile(ctx context.Context) (Profile, error) {
	p, err := a.users.GetProfile(me).Context(ctx).Do()
	if err != nil {
		return Profile{}, wrap("read profile", err)
	}
	return Profile{Address: p.EmailAddress, Position: strconv.FormatUint(p.HistoryId, 10)}, nil
}

func (a *Adapter) Changes(ctx context.Context, position string) (ChangeSet, error) {
	start, err := strconv.ParseUint(position, 10, 64)
	if err != nil {
		return ChangeSet{}, errors.New("gmail: the saved history position is not a number")
	}
	var found refs
	var latest uint64
	err = a.users.History.List(me).StartHistoryId(start).HistoryTypes("messageAdded").MaxResults(500).
		Pages(ctx, func(page *gmailapi.ListHistoryResponse) error {
			latest = page.HistoryId
			for _, h := range page.History {
				for _, added := range h.MessagesAdded {
					found.add(added.Message)
				}
			}
			return nil
		})
	if err = wrap("read history", err); errors.Is(err, ErrNotFound) {
		return ChangeSet{}, ErrHistoryExpired
	} else if err != nil {
		return ChangeSet{}, err
	}
	// Never move backwards, whatever the last page says.
	return ChangeSet{Added: found.list, Position: strconv.FormatUint(max(latest, start), 10)}, nil
}

func (a *Adapter) Recent(ctx context.Context, since time.Time) (ChangeSet, error) {
	// The position is read before the list. A message that arrives in between is then reported
	// again by the next Changes, instead of being missed.
	profile, err := a.Profile(ctx)
	if err != nil {
		return ChangeSet{}, err
	}
	// One second early, because Google does not say whether after: includes the second itself.
	query := fmt.Sprintf("after:%d", max(since.Unix()-1, 0))
	var found refs
	err = a.users.Messages.List(me).Q(query).MaxResults(500).
		Pages(ctx, func(page *gmailapi.ListMessagesResponse) error {
			for _, m := range page.Messages {
				found.add(m)
			}
			return nil
		})
	if err != nil {
		return ChangeSet{}, wrap("list messages", err)
	}
	return ChangeSet{Added: found.list, Position: profile.Position}, nil
}

// refs collects message references without duplicates.
type refs struct {
	list []MessageRef
	seen map[string]bool
}

func (r *refs) add(m *gmailapi.Message) {
	if m == nil || r.seen[m.Id] {
		return
	}
	if r.seen == nil {
		r.seen = map[string]bool{}
	}
	r.seen[m.Id] = true
	r.list = append(r.list, MessageRef{ID: m.Id, ThreadID: m.ThreadId})
}

func (a *Adapter) Thread(ctx context.Context, threadID string) (core.Thread, error) {
	t, err := a.users.Threads.Get(me, threadID).Format("full").Context(ctx).Do()
	if err != nil {
		return core.Thread{}, wrap("read thread", err)
	}
	sort.SliceStable(t.Messages, func(i, j int) bool { return t.Messages[i].InternalDate < t.Messages[j].InternalDate })
	thread := core.Thread{ID: t.Id}
	for _, m := range t.Messages {
		message, err := readMessage(m)
		if err != nil {
			return core.Thread{}, fmt.Errorf("gmail: message %s: %w", m.Id, err)
		}
		thread.Messages = append(thread.Messages, message)
	}
	return thread, nil
}

func (a *Adapter) SearchThreads(ctx context.Context, query string, limit int) ([]string, error) {
	var ids []string
	for token := ""; len(ids) < limit; {
		page, err := a.users.Threads.List(me).Q(query).MaxResults(int64(min(limit-len(ids), 500))).
			PageToken(token).Context(ctx).Do()
		if err != nil {
			return nil, wrap("search threads", err)
		}
		for _, t := range page.Threads {
			ids = append(ids, t.Id)
		}
		if token = page.NextPageToken; token == "" {
			break
		}
	}
	return ids[:min(len(ids), max(limit, 0))], nil
}

func (a *Adapter) CreateReplyDraft(ctx context.Context, replyTo core.Message, to, cc []core.Address, body string) (Draft, error) {
	message, err := buildReply(replyTo, to, cc, body)
	if err != nil {
		return Draft{}, fmt.Errorf("gmail: create draft: %w", err)
	}
	d, err := a.users.Drafts.Create(me, &gmailapi.Draft{Message: message}).Context(ctx).Do()
	if err != nil {
		return Draft{}, wrap("create draft", err)
	}
	return readDraft(d), nil
}

func (a *Adapter) CreateDraft(ctx context.Context, to, cc []core.Address, subject, body string, files ...File) (Draft, error) {
	message, err := buildNew(to, cc, subject, body, files)
	if err != nil {
		return Draft{}, fmt.Errorf("gmail: create draft: %w", err)
	}
	create := a.users.Drafts.Create(me, &gmailapi.Draft{Message: &gmailapi.Message{Raw: base64.URLEncoding.EncodeToString(message)}})
	if len(files) > 0 {
		// An email with files goes as an upload: that is the request for which Google states a size,
		// 35 MiB (drafts.create, mediaUpload.maxSize in the API's discovery document). In one
		// request, not in chunks, so that there is one answer to one draft.
		create = a.users.Drafts.Create(me, &gmailapi.Draft{Message: &gmailapi.Message{}}).
			Media(bytes.NewReader(message), googleapi.ContentType("message/rfc822"), googleapi.ChunkSize(0))
	}
	d, err := create.Context(ctx).Do()
	if err != nil {
		return Draft{}, wrap("create draft", err)
	}
	return readDraft(d), nil
}

func (a *Adapter) UpdateDraft(ctx context.Context, draftID string, replyTo core.Message, to, cc []core.Address, body string) (Draft, error) {
	message, err := buildReply(replyTo, to, cc, body)
	if err != nil {
		return Draft{}, fmt.Errorf("gmail: update draft: %w", err)
	}
	d, err := a.users.Drafts.Update(me, draftID, &gmailapi.Draft{Message: message}).Context(ctx).Do()
	if err != nil {
		return Draft{}, wrap("update draft", err)
	}
	return readDraft(d), nil
}

func readDraft(d *gmailapi.Draft) Draft {
	out := Draft{ID: d.Id}
	if d.Message != nil {
		out.MessageID, out.ThreadID = d.Message.Id, d.Message.ThreadId
	}
	return out
}

func (a *Adapter) Draft(ctx context.Context, draftID string) (core.Message, error) {
	d, err := a.users.Drafts.Get(me, draftID).Format("full").Context(ctx).Do()
	if err != nil {
		return core.Message{}, wrap("read draft", err)
	}
	if d.Message == nil {
		return core.Message{}, ErrNotFound
	}
	message, err := readMessage(d.Message)
	if err != nil {
		return core.Message{}, fmt.Errorf("gmail: draft %s: %w", draftID, err)
	}
	return message, nil
}

func (a *Adapter) DeleteDraft(ctx context.Context, draftID string) error {
	err := wrap("delete draft", a.users.Drafts.Delete(me, draftID).Context(ctx).Do())
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

func (a *Adapter) SendDraft(ctx context.Context, draftID string) (string, error) {
	sent, err := a.users.Drafts.Send(me, &gmailapi.Draft{Id: draftID}).Context(ctx).Do()
	if err != nil {
		return "", wrap("send draft", err)
	}
	return sent.Id, nil
}

func (a *Adapter) FindLabel(ctx context.Context, name core.GmailLabel) (string, bool, error) {
	list, err := a.users.Labels.List(me).Context(ctx).Do()
	if err != nil {
		return "", false, wrap("list labels", err)
	}
	// Gmail refuses to create a label whose name differs from an existing one only by case,
	// so a label a firm typed as "email replies" is the label we are looking for.
	for _, l := range list.Labels {
		if l.Type == "user" && strings.EqualFold(l.Name, string(name)) {
			return l.Id, true, nil
		}
	}
	return "", false, nil
}

func (a *Adapter) CreateLabel(ctx context.Context, name core.GmailLabel) (string, error) {
	l, err := a.users.Labels.Create(me, &gmailapi.Label{
		Name:                  string(name),
		LabelListVisibility:   "labelShow",
		MessageListVisibility: "show",
	}).Context(ctx).Do()
	if err != nil {
		return "", wrap("create label", err)
	}
	return l.Id, nil
}

func (a *Adapter) AddLabel(ctx context.Context, messageID, labelID string) error {
	_, err := a.users.Messages.Modify(me, messageID, &gmailapi.ModifyMessageRequest{AddLabelIds: []string{labelID}}).
		Context(ctx).Do()
	// Gmail answers an unknown label id with a 400, not a 404.
	var api *googleapi.Error
	if errors.As(err, &api) && api.Code == http.StatusBadRequest &&
		strings.HasPrefix(strings.ToLower(api.Message), "invalid label") {
		return ErrNotFound
	}
	return wrap("add label", err)
}

// wrap turns an error of Google's library into one of ours. Google's messages, the request URL
// (it holds the search query) and a token response can all carry private text, so none of them
// is copied.
func wrap(op string, err error) error {
	if err == nil {
		return nil
	}
	var token *oauth2.RetrieveError
	if errors.As(err, &token) {
		if token.ErrorCode == "invalid_grant" {
			return ErrNeedsReconnect
		}
		return fmt.Errorf("gmail: %s: the access token could not be refreshed", op)
	}
	var api *googleapi.Error
	if errors.As(err, &api) {
		reason := ""
		if len(api.Errors) > 0 {
			reason = api.Errors[0].Reason
		}
		switch {
		case api.Code == http.StatusUnauthorized:
			return ErrNeedsReconnect
		case api.Code == http.StatusNotFound:
			return ErrNotFound
		case api.Code == http.StatusTooManyRequests,
			api.Code == http.StatusForbidden && (reason == "rateLimitExceeded" || reason == "userRateLimitExceeded"):
			// Google's message is not copied (see above). It is only looked at for the one word
			// that tells its two limits apart, which the status and the reason do not.
			limit := strings.TrimSpace(fmt.Sprintf("%d %s", api.Code, reason))
			if strings.Contains(strings.ToLower(api.Message), "concurrent") {
				limit += ", too many at once"
			}
			return &RateLimitError{RetryAfter: retryAfter(api.Header), Limit: limit}
		}
		if api.Code == http.StatusBadRequest || api.Code == http.StatusRequestEntityTooLarge {
			return fmt.Errorf("gmail: %s: Google answered HTTP %d (%s): %w", op, api.Code, reason, ErrRefused)
		}
		return fmt.Errorf("gmail: %s: Google answered HTTP %d (%s)", op, api.Code, reason)
	}
	var request *url.Error
	if errors.As(err, &request) {
		err = request.Err
	}
	return fmt.Errorf("gmail: %s: %w", op, err)
}

// retryAfter reads the Retry-After header, which is a number of seconds or a date. A date is
// measured against the answer's own Date header, so our clock does not matter.
func retryAfter(h http.Header) time.Duration {
	value := h.Get("Retry-After")
	if seconds, err := strconv.Atoi(value); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	until, err := http.ParseTime(value)
	now, err2 := http.ParseTime(h.Get("Date"))
	if err == nil && err2 == nil && until.After(now) {
		return until.Sub(now)
	}
	return defaultRetryAfter
}
