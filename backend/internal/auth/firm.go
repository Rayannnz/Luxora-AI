package auth

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"luxora/backend/internal/clio"
	"luxora/backend/internal/core"
)

// NewUser is a person to add. Their first sign-in ties them to a Google account.
type NewUser struct {
	Name, Email string
	Role        core.Role
}

// ErrEmailTaken means the address already belongs to a user, of this firm or of another.
var ErrEmailTaken = errors.New("auth: this address already belongs to a user")

// Check tidies the values and says what is wrong with each field, by its JSON name.
func (u *NewUser) Check() map[string]string {
	fields := map[string]string{}
	u.Name, u.Email = strings.TrimSpace(u.Name), strings.ToLower(strings.TrimSpace(u.Email))
	switch {
	case u.Name == "":
		fields["name"] = "Enter the person's name."
	case utf8.RuneCountInString(u.Name) > 100 || strings.ContainsFunc(u.Name, unicode.IsControl):
		fields["name"] = "Keep it under 100 characters, on one line."
	}
	address, err := mail.ParseAddress(u.Email)
	if err != nil || address.Address != u.Email || !isASCII(u.Email) || len(u.Email) > 254 ||
		!strings.Contains(u.Email[strings.LastIndex(u.Email, "@")+1:], ".") {
		fields["email"] = "Enter an email address, such as name@example.com."
	}
	if u.Role != core.RoleAdministrator && u.Role != core.RoleStaff {
		fields["role"] = "Choose administrator or staff."
	}
	return fields
}

// AddUser adds a checked user to a firm and returns the user's id.
func AddUser(ctx context.Context, tx pgx.Tx, firmID string, u NewUser) (string, error) {
	var id string
	err := tx.QueryRow(ctx, "insert into users (firm_id, name, email, role) values ($1, $2, $3, $4) returning id::text",
		firmID, u.Name, u.Email, string(u.Role)).Scan(&id)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.ConstraintName == "users_email_key" {
		return "", ErrEmailTaken
	}
	if err != nil {
		return "", err
	}
	// Someone who comes back is the firm again: see migration 0610.
	_, err = tx.Exec(ctx, "update users set removed_at = null where firm_id = $1 and lower(email) = lower($2) and removed_at is not null", firmID, u.Email)
	return id, err
}

// NewFirm is a firm to set up. Name, AdminName and AdminEmail are required.
type NewFirm struct {
	Name, AdminName, AdminEmail string
	Timezone                    string   // America/New_York when empty
	SignOffLine                 string   // the firm's name when empty
	ClioRegion                  string   // us, eu, ca or au; us when empty
	Mailboxes                   []string // a name for each Gmail mailbox; reminders are sent from the first
}

// AddFirm creates a firm with its first administrator, and an unconnected card for each mailbox
// and for Clio, and returns the firm's id. It is provisioning, so owner connects as the role that
// owns the tables, as in seed-dev.
//
// The Clio role and field names, and the follow-up rule, start as those found in discovery (PRD
// FR-02). Compare them with the firm's own Clio before the follow-up monitor first looks at its tasks.
func AddFirm(ctx context.Context, owner *pgxpool.Pool, f NewFirm) (string, error) {
	f.Name = strings.TrimSpace(f.Name)
	admin := NewUser{Name: f.AdminName, Email: f.AdminEmail, Role: core.RoleAdministrator}
	var problems []string
	for field, problem := range admin.Check() {
		problems = append(problems, "administrator's "+field+": "+problem)
	}
	if f.Name == "" {
		problems = append(problems, "the firm needs a name")
	}
	if f.Timezone == "" {
		f.Timezone = "America/New_York"
	}
	// "Local" loads without an error. It is the timezone of whatever machine runs the program.
	if _, err := time.LoadLocation(f.Timezone); err != nil || f.Timezone == "Local" {
		problems = append(problems, "the timezone is not known")
	}
	if f.ClioRegion == "" {
		f.ClioRegion = "us"
	}
	if _, err := clio.BaseURL(f.ClioRegion); err != nil {
		problems = append(problems, "the Clio region must be us, eu, ca or au")
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		return "", errors.New("auth: " + strings.Join(problems, "; "))
	}
	if f.SignOffLine == "" {
		f.SignOffLine = f.Name
	}
	if len(f.Mailboxes) == 0 {
		f.Mailboxes = []string{"Main mailbox"}
	}

	var id string
	err := pgx.BeginFunc(ctx, owner, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			insert into firms (name, timezone, sign_off_line, follow_up_task_rule, attorney_roles, custom_field_names)
			values ($1, $2, $3, 'follow up', '{Seller Attorney,Buyer Attorney}',
				'{"law_firm_name":"LAW FIRM NAME","law_firm_email":"LAW FIRM EMAIL ADDRESS","law_firm_telephone":"LAW FIRM TELEPHONE",
				  "title_company":"TITLE COMPANY","lender_attorney":"LENDER ATTORNEY","special_instructions":"SPECIAL INSTRUCTIONS",
				  "dead":"DEAD","bank_closing":"BANK CLOSING"}')
			returning id::text`, f.Name, f.Timezone, f.SignOffLine).Scan(&id)
		if err != nil {
			return err
		}
		if _, err := AddUser(ctx, tx, id, admin); err != nil {
			return err
		}
		for i, name := range f.Mailboxes {
			if _, err := tx.Exec(ctx, "insert into integrations (firm_id, provider, name, sends_reminders) values ($1, 'gmail', $2, $3)",
				id, name, i == 0); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, "insert into integrations (firm_id, provider, name, region) values ($1, 'clio', 'Clio Manage', $2)",
			id, strings.ToLower(f.ClioRegion))
		return err
	})
	if errors.Is(err, ErrEmailTaken) {
		return "", err
	}
	if err != nil {
		return "", fmt.Errorf("auth: adding a firm: %w", err)
	}
	return id, nil
}
