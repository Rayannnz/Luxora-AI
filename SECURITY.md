# Security of Lexora AI

This document says what the system protects, how, and where in the code. It also says what it does not protect and what nobody has tested.

- It describes the code as it was on 24 December 2026.
- Paths without a folder in front, such as `db/db.go`, are under `backend/internal/`. All other paths start at the root of the repository.
- "PRD" is `PRD.md`, version 1.3. Its security requirements are in section 8 and FR-13.
- `deploy/README.md` explains how to install and run the system.

## 1. Summary

**What it can touch**

| Account or data | What the system does with it |
|---|---|
| The Gmail mailboxes that an administrator connects | Reads mail. Creates, changes and deletes drafts. Creates labels and adds them to messages. |
| The firm's Clio account | Reads tasks, matters, contacts, custom fields and notes. Creates tasks after a person approves. |
| The AI provider the firm chose | Sends it parts of conversations and some matter data. |
| Its own PostgreSQL database | Stores copies of Clio data, email subjects and senders, drafts, reports and an audit log. |

**What it never does**
- It never sends email unless the firm's administrator switched sending on. Then it sends only a labelled draft that it wrote itself (section 7, "Sending").
- It never creates anything in Clio without a person's approval.
- It never lets the AI approve an action.
- It never switches from one AI provider to another by itself.

**State of review**
- The project reviewed its own code for security problems on 23 and 24 December 2026, by reading it.
- No outside party has assessed the system. There has been no penetration test.
- No real Google, Gmail or Clio account has ever been connected. All tests use stand-in servers.
- Dependencies were not checked for known vulnerabilities.
- Section 10 lists what was reviewed. Section 11 lists what a firm must check before go-live.

## 2. What is protected, and from whom

**Data**
- Client email. Message bodies are read from Gmail when needed. The database has no table for the bodies of received messages.
- Clio data: tasks, matters, custom fields, and the names, addresses and telephone numbers of contacts.
- Text the system makes: drafts, daily reports, review items. These can repeat facts from client email.

**Credentials**
- Google and Clio tokens, AI keys, session tokens.
- The secrets of the installation: see section 9.

**Who to defend against**

| Party | What stops them | What does not |
|---|---|---|
| Another firm's administrator | Row-level security, section 3. The guard on the AI address, section 8. | They can fill shared AI workers together with other firms. They can add a stranger's address before the right firm does. |
| A staff member | The two roles, section 5. | Staff see every review item of their firm, with its conversation. |
| A former employee | Removal ends their sessions. Their later mail is not trusted. | A mailbox or Clio connection they made stays connected. |
| An outside party who can send email | The rules on verified senders and hidden text, section 6. | Some kinds of hidden text still get through. |
| Someone on the same network | Only the web app is published, on this machine only, by default. | The product has no HTTPS of its own. |
| Someone with a copy of the database | Tokens and AI keys are encrypted. Session tokens are stored as hashes. | All other data is plain text. |
| Someone with a copy of the logs | Logs hold ids, counts and outcomes, by rule. | See the limits in section 4. |

The system does not defend against whoever controls the server. That person has the secret key and the database owner's password.

## 3. Keeping firms apart

**Two database roles**

| Role | Used by | Rights |
|---|---|---|
| The owner of the tables | `luxora migrate` and `luxora add-firm`, the backup scripts, the demo | Everything. Row-level security does not apply to it. |
| `luxora_app` | The API and the worker | Owns nothing. Row-level security always applies to it. |

**The protections**
- **Row-level security.** Every table with a `firm_id` column has a policy that shows only the rows of the current firm. Where: `secure_firm_table` in `backend/migrations/0001_schema.sql`. The `firms` table has its own policy.
- **One way in.** `WithFirm` in `db/db.go` starts a transaction and sets the current firm for that transaction only. With no firm set, `luxora_app` sees no rows.
- **Linked rows.** References between firm tables include `firm_id`. A row cannot point to another firm's row.
- **Start-up check.** `CheckApplicationRole` in `db/db.go` refuses a superuser, a role with `BYPASSRLS`, and a role that owns tables. The API and the worker then do not start. It does not check which other roles `luxora_app` is a member of.
- **Append-only audit log.** `luxora_app` can add and read audit events. It cannot change or delete them. The owner can. One function, `clear_audit_events()`, removes the audit events of the caller's own firm. It exists for the reset that an administrator starts in Settings (`DECISIONS.md` 8.6), and it runs with the owner's rights, so its own condition on the firm is the separation, not row-level security.

Tests: `db/db_test.go`. One test fails if a new firm table has no row-level security.

**Functions that cross firms on purpose**

They run with the owner's rights. Only `luxora_app` may call them.

| Function | Returns | Used for |
|---|---|---|
| `system_firms` | Each firm's id, timezone, opening hours and check interval | The scheduler and the alerts |
| `auth_find_user` | One user, found by email address | Sign-in |
| `auth_use_session` | One user, found by the hash of a session token | Every request |

The last versions are in migrations `0001`, `0600` and `0620`.

`clear_audit_events` (migration `0800`) also runs with the owner's rights, for another reason: the program's role may not delete an audit line. It does not cross firms.

**The job queue's tables**
- The queue (River) has its own schema, `river`. **Its tables have no row-level security.**
- Queries that serve one firm filter on the `firm_id` in the job's arguments. Where: `failedJobs` in `api/read.go`, `replayJob` in `api/connections.go`, `lookAtJobs` in `alerts/alerts.go`.
- By rule, jobs hold ids only (`queue/queue.go`). No email text, token or key belongs there.
- A test checks that one firm cannot list or replay another firm's jobs (`TestFailedJobsBelongToOneFirm` in `api/api_test.go`).

**What this does not do**
- The program itself sets the current firm. Row-level security stops a forgotten filter. It does not stop an attacker who can run their own SQL as `luxora_app`.
- An email address can belong to one active user in the whole installation. If an address is taken, the answer does not say by which firm. It does show that the address is in use.
- Review numbers such as R-1042 are counted for all firms together.

## 4. Credentials

**Where each kind is stored**

| Credential | Place | Protection |
|---|---|---|
| Google and Clio tokens | `integrations.credentials_encrypted` | AES-256-GCM |
| The firm's AI key | `firms.ai_key_encrypted` | AES-256-GCM |
| Session token | A cookie in the browser. The database has only its SHA-256 hash. | See section 5 |
| State of a started sign-in or connection | A cookie in the browser | AES-256-GCM, valid for 10 minutes |
| Google and Clio client secrets, database passwords, the secret key | `.env` and the containers' environment | File permissions only |

**How encryption works** (`secrets/secrets.go`)
- One key, `LUXORA_SECRET_KEY`, encrypts everything for all firms.
- Each value is bound to its firm and its purpose. Tokens are also bound to their connection. A value copied to another row does not decrypt.
- There is no key rotation. To change the key, all saved credentials are erased and entered again. The steps are in `deploy/README.md`.
- There is no managed secrets store. PRD section 8 asks for one or for "equivalent protected storage".

**What is not encrypted by the application**
- Email subjects and sender addresses, task descriptions, custom fields, contacts, drafts, reports and firm instructions are plain text in PostgreSQL.
- Disk encryption is the installer's job.

**What stays out of logs, jobs and errors**
- `core.Secret` in `core/clock.go` holds a credential in memory. When printed, logged or written as JSON, it shows `[redacted]` or an address in memory.
- The API log has the method, path, status and time. It has no body, query string or header (`recoverAndLog` in `api/server.go`).
- The Gmail, Clio and AI connectors remove the provider's own error text and the request address (`wrap` in `gmail/adapter.go`, `transportError` in `clio/api.go`, `connectionError` in `ai/client.go`).
- The web app never gets the saved AI key back (`settings` in `api/settings.go`).
- An error the API does not expect becomes "Something went wrong" for the user. The detail goes to the server log (`fail` in `api/request.go`).
- `TestNothingIsKeptInTheClear` in `auth/auth_test.go` searches every table in the `public` schema and the log for tokens. It uses stand-in providers.

**Limits**
- "No email text in logs" is mostly a rule for developers (`backend/AGENTS.md`, rules 9 to 11). No filter enforces it.
- The failed jobs list shows raw error text to the firm's administrator. The text is cut at 300 characters.

## 5. Who is calling

**Sign-in with Google** (`auth/signin.go`, `auth/auth.go`)
- Users sign in with a Google account, or with a password (below).
- Google must say that the address is verified. The address must already belong to a user that an administrator added.
- The first sign-in ties the user to that Google account. Another Google account with the same address is refused later.
- The flow uses `state`, a nonce and PKCE. An answer that arrives in another browser is refused.
- After sign-in, the browser can go only to a page of this site (`isLocalPath`).
- Every refusal of an account has the same words. The server log has the reason.
- Signing in does not give access to anyone's mailbox.

**Sign-in with a password** (`auth/password.go`, `api/passwords.go`; DECISIONS.md 11.7)
- An administrator gives a person their password on the Users screen. Nobody signs up, and nothing is emailed.
- Only bcrypt's hash is stored (`users.password_hash`). A backup holds the hashes.
- A password is in no log, audit record, error message or address of a page. The web app's server sends it to the API (`web/src/app/(main)/auth/password/route.ts`); the browser never calls the API.
- An unknown address, a missing password, a wrong password and a locked address get the same answer, after the same work.
- Five wrong passwords in a row lock the password of that address for 15 minutes. The lock is written to the audit log.
- A new password from an administrator signs the person out everywhere. Changing one's own needs the current one and ends the other sessions.
- A password proves nobody's address. A firm that was accepted in a session that began with a password is asked for again at the person's first sign-in with Google, and after that only a session that began with Google can answer (`acceptFirm` in `api/access.go`, DECISIONS.md 11.3).
- Limits: there is no second factor. The lock is per address and there is no limit per caller. An administrator who sets a password knows it until the person changes it. Anyone who knows an address can lock its password for 15 minutes; sign-in with Google still works then.

**The session** (`auth/session.go`, `web/src/lib/session.ts`)
- The token is 32 random bytes. A session ends after 12 hours without use. It ends after 7 days in every case.
- In production the cookie is `__Host-luxora_session`: HTTPS only, not readable by page scripts, `SameSite=Lax`.
- The API reads the user and the role from the database at every request.

**Roles**
- There are two: administrator and staff. The API checks the role (`endpoint` in `api/server.go`). The list of endpoints is in `api/routes.go`.
- Staff can read the daily report and the review items, and decide on review items. This includes approving a Clio change.
- Everything else needs an administrator.
- One approval is enough. The system does not ask for a second person.
- There is no access per matter.

**Mailboxes a staff member may see** (`mayUse`, `chosenMailbox` and `itemAllowed` in `api/read.go`; `setMailboxes` in `api/settings.go`)
- An administrator can limit a staff member to chosen mailboxes of the firm (`users.all_mailboxes`, `user_mailboxes`, migration `0760`). Nobody is limited until an administrator does it.
- The API holds the rest back, not the screen: the list of mailboxes, the daily report and the review queue hold those mailboxes' share only, and `?mailbox=` with another mailbox's id is a 404.
- A review item of another mailbox answers 404 for reading and for deciding, with the same words as an item that does not exist. A decision is checked before anything else is.
- The limit is read from the database at every request, so it holds from the person's next click. Nobody needs to sign in again.
- Administrators always see every mailbox. A change is in the audit log (`user.mailboxes_changed`).
- What a limited person still sees: how many tasks were read from Clio, and a failure of Clio or the AI. Both concern every mailbox.
- It limits what the product shows. It does not limit the Gmail account: whoever can sign in to that mailbox at Google reads its mail there.
- The Conversations screen (`api/conversations.go`) follows the same limits: a person sees the conversations of their mailboxes, a number for the rest, and a 404 for a matter with none of theirs. They cannot take a conversation of another mailbox off a matter.

**Who sent an email, and the conversations of a matter** (`rules/attribution.go`, `rules/threads.go`, `internal/conversations`)
- A person is named as the sender of a firm email only on proof: the system's own ledger, Gmail's mark of a delegate, or a mailbox that is one user's own. Only for mail with Gmail's SENT label in a connected mailbox. A header on mail that arrived names nobody, and a name in a From line or a signature is never used.
- For a matter's conversations the database keeps subjects, addresses, Message-ID headers and times (`matter_threads`). It keeps no email text. The text is read from Gmail when a person opens the matter, and is shown as plain text.
- **One exception: the context.** When a person asks for it, the firm's AI writes a summary of chosen conversations, and that summary is kept with the matter (`matter_conversations.context_text`). It is as private as the emails. The AI is given only messages that can be relied on. A person sees the context only when they may see every conversation it was written from, and an answer is saved only under the request it was written for (`ContextArgs.Conversations`), so a slow answer cannot land under a later request for fewer conversations. It is shown as plain text and is part of no email. A database backup therefore holds these summaries.
- **One new conversation** (`internal/conversations/newthread.go`) writes to Gmail twice: one draft that a person asked for, and the label on it after a person sent it. It is never sent by the system (`DECISIONS.md` 14.8). Its recipients can only be people who are already in the conversations the person chose, and its mailbox one the person may use. The text the person wrote is kept only until the draft exists.

**Accepting a firm**
- An administrator can add any address. So being added is not consent.
- At first sign-in, the person must accept the firm. Until then they can only see who they are, accept, or sign out.
- Where: `users.joined_at` (migration `0620`) and the check in `endpoint`.

**Removing a user or changing a role** (`removeUser` in `api/access.go`, `changeRole` in `api/settings.go`)
- Both end all of the user's sessions at once.
- The firm's last administrator cannot be removed.
- An approval of a removed user that was not carried out yet is refused (`carryOut` in `review/carryout.go`).
- Removal does **not** disconnect a Gmail or Clio account that the person connected. An administrator must do that.

**Deleting a mailbox, and resetting the data** (`removeMailbox` in `api/connections.go`, `forgetMailbox` and `resetData` in `api/forget.go`)
- Both are for administrators, and the web app asks first. Neither changes anything in Gmail or Clio, and neither can be undone.
- **Deleting a mailbox deletes its data.** Only a mailbox that is not connected can go. Its review items, noted emails, conversations and the AI's text about them, follow-ups, reminder history, lines in the stored daily reports and the record of what was done in it are deleted in one transaction. The audit log keeps one line with the counts.
- **A reset deletes the firm's work and its audit log.** Users, settings, instructions and connections stay. The audit log then holds one line: who reset the data, and when. It is the one way to erase audit records, and the reason the reset is not open to staff.
- **A reset switches automatic sending off for every mailbox.** The system has forgotten what it sent and wrote, so it would write the same reminders again. An administrator switches sending on again.
- **A reset stays within the firm.** The tables are emptied through the firm's own transaction, the audit log through `clear_audit_events()`, which names the firm itself, and the queue by the `firm_id` in a job's arguments. Tests: `api.TestAResetDeletesTheFirmsWorkAndKeepsItsSettings`, `db.TestAResetEmptiesOnlyTheOwnAuditLog`.
- **Backups still hold what was deleted.** `deploy/backup` files are not touched by either. Whoever must be rid of the data deletes the backups too.

**Requests from other websites**
- Only the web app's server is meant to call the API. The API refuses a request that changes something when a browser marks it as coming from another site. It accepts only JSON bodies (`api/guard.go`).
- The web app's own sign-in and connection routes refuse such requests too (`isCrossSite` in `web/src/lib/session.ts`).
- For other buttons and forms, the web app relies on the origin check built into Next.js.

**The development login**
- `LUXORA_DEV_LOGIN` makes every visitor one chosen user, without sign-in. The demo uses it.
- The program does not start with it when `LUXORA_ENV` is `prod` (`config/config.go`). It has no effect when Google sign-in is set up.
- With it, the web app answers only at `localhost` or `127.0.0.1` (`web/src/proxy.ts`). The API does the same, and also answers to names in `LUXORA_DEV_LOGIN_HOSTS`. `compose.yaml` sets that to `api`, a name inside its network.
- This check reads the `Host` header. It stops other websites in a browser. It does not stop a program on the network, which can write any `Host` header. Keep `LUXORA_WEB_BIND` at `127.0.0.1` for a demo.
- When `LUXORA_ENV` is not set, the program assumes `dev`. `compose.yaml` sets `prod`.
- `LUXORA_STUB_API=1` makes the API answer with invented data, without sign-in and without a database. It is for development. Production does not refuse it, but `compose.yaml` does not pass it on.

**Not found in the code**
- No limit on the number of requests or sign-in attempts.
- No security headers such as `Content-Security-Policy` or `X-Frame-Options`.

## 6. Text the firm did not write

Anyone can write any address in the From line. An email can also hold text that the reader does not see. All email text, Clio text and AI output is treated as untrusted.

**Which messages are relied on** (`rules/doc.go`, `rules/thread.go`)

| Message | Treated as |
|---|---|
| Has Gmail's `SENT` label | The firm's own |
| Verified sender, and exactly a known address of the firm | The firm's own |
| Claims the firm's address or domain, without proof | Goes to a person. Nothing is decided from that conversation. |
| From outside, verified, all text visible | Can be used |
| From outside, not verified, or with uncertain text | Goes to a person. Not shown to the AI. |

- The firm's known addresses are its mailboxes and all its users, including users who have not accepted the firm yet (`FirmAddresses` in `store/store.go`).
- Mail from a removed user's address counts as the firm's only if Gmail received it before the removal (`connect/former.go`).

**How a sender is verified** (`senderAuthenticated` in `gmail/read.go`)
- The code reads only the first `Authentication-Results` header. It must come from `mx.google.com`.
- It accepts a DMARC pass for the From domain. If the domain has no DMARC policy, it accepts a matching SPF or DKIM pass.
- A value in an unexpected form means "not verified".
- **This was never tried on a real mailbox.** The exact form of the real header is unknown. How much genuine mail will be held for a person is unknown too.

**Hidden text** (`htmlToText` in `gmail/read.go`)
- The code removes text that a mail program would not show. Examples are `display:none`, text in nearly the background colour, tiny text, text pushed off the page, and text in a box too small for it.
- If it finds any, the whole message is marked uncertain and goes to a person.
- The code does not draw the message as a browser does. Four kinds still get through: text covered by another element, text far below many blank lines, web fonts that show other letters than the text holds, and long unbroken words that run off a coloured box.
- Expected false alarms: some Gmail link chips, coloured buttons with a fixed height, newsletters with style sheets. A false alarm means that a person reads the email.
- **This was never tried on real mail.**

**What the AI is shown** (`askAI` in `replies/reply.go`, `forAI` in `followup/thread.go`, `ai/tasks.go`)
- The conversation: sender, subject, time, body, and names of attachments. Attachments are never opened.
- For an answer to an email: the task's name and due date, the matter's number, description and status, and up to four custom fields when the email mentions their topic.
- For a follow-up: the name of the person.
- The firm's own instructions.
- The firm's own messages are shown even when part of their text is uncertain. The hidden text itself is removed.
- Left out: drafts, mail between colleagues, task descriptions, and the special instructions field.
- For an answer to an email, messages that its sender did not receive are left out too.

**How the request is built** (`ai/prompt.go`)
- Outside text stands between markers with a random code, new for each request. The model is told that this text is data and not an instruction.
- This lowers the risk. It cannot make a model immune. The checks below do not depend on it.

**What is checked in the AI's answer** (`ai/check.go`, `ai/tasks.go`)
- It is exactly one JSON object with the expected fields. Its evidence names only messages it was shown.
- The text has at most two sentences. It has no greeting, closing, footer, web address, email address or placeholder. A reminder has no amount of money.
- The program checks some facts itself, for example whether anyone wrote after the firm.
- An invalid answer is asked for once more. After that a person gets the item.

**Why the AI cannot authorise an action**
- Program code decides due dates, business hours, matching, recipients and whether a reminder is due.
- The AI has no tools. It returns text and a judgement.
- A change in Clio needs a person's recorded approval.

**What the AI can still influence**
- The words of a draft. By default a person reads the draft before sending it. Where a firm switched sending on, nobody reads a reminder or an answer without a doubt before it leaves: the checks in section 7, "Sending", are then all that stands in between.
- Whether a verified message counts as a reply. If the AI says yes, the system makes no reminder. It also withdraws a call task that waits for approval, and removes its own unsent, unchanged reminder draft (section 7). No person approves this step.
- So a wrong judgement can hold back a reminder. The daily report shows the reply that was found.

## 7. Actions outside the database

**Sending**
- The Gmail permission is `gmail.modify`. Google includes sending in it. Google has no permission that allows labels and blocks sending (comment on `gmailScope` in `auth/connect.go`). So only our code decides what is sent.
- By default nothing is sent. Each mailbox of a firm has two switches, for reminders and for answers, both off until the firm's administrator switches them on for that mailbox. The change is in the audit log (`settings.sending_changed`), with the mailbox.
- One function sends: `drafts.Send`. It sends an existing draft that `drafts.Create` made, and nothing else. `TestOnlyThisPackageSends` in `drafts/send_test.go` fails when any other code calls `SendDraft`. `TestOnlyAnExistingDraftCanBeSent` in `gmail/adapter_test.go` fails when the Gmail adapter gains another call that sends, inserts or imports a message.
- It sends once: through the ledger, under a key of its own. An answer's key is built from the incoming email's Message-ID header, so two mailboxes that received the same email answer it once.
- It checks at the moment of sending, whatever its caller checked: the switch of the mailbox the draft is in is on now, the firm is open now, and the draft with this id is exactly what the system wrote. A draft whose words, recipients, blind copies or attachments a person changed is left alone, and so is one that a person sent or deleted.
- It sends only what was written to be sent. A draft that was waiting when a switch was turned on, or that was held back because of a doubt, is never sent by the system later.
- A sending whose outcome is unknown is settled, not repeated. A mark of the text is saved before Gmail is asked. If Gmail's answer is lost, the next attempt finds the sent message by the mark, records and labels it, and sends nothing (`drafts.Confirm`). So no email of the system is missing from the audit log.
- An answer is sent by the system only when no check raised a doubt. An unverified sender or a message with hidden text never reaches that point (section 6). An answer goes to the sender only, and a reminder to the recipients of the firm's own last message.
- More holds an answer back where answers are sent (`replies.held`; DECISIONS.md, 14.4): a matter found by the sender's address alone, a bank closing, an email that is old, has attachments or was not addressed to the firm, and anything about payments or bank details, an amount or a long number in the answer. Where answers are sent, the AI is not given the task's name and dates or the matter's description.
- A reminder is sent only into a conversation that names the matter or the client, and only when the AI had no doubt about its reading.
- It does not answer a program: automatic mail is recognised by its headers and by no-reply senders. The system sends at most one answer a day by itself in one conversation, three in 24 hours to one address, and fifty in 24 hours for a firm.
- An approval sends only what the person was asked and saw: the screen said that approving sends, the draft is as the item showed it, and no message arrived after the newest one on that screen.
- **What remains:** where sending is on, an email reaches the other side without a person reading it. A verified, known contact can write an email that leads the AI to a wrong or unwise answer, within the two sentences the AI writes and the matter data it is shown. The checks lower that risk. They do not remove it. The business hours do not know public holidays. Between the last look at a draft and the send call, one request long, a person's change in Gmail would still be sent.
- A stolen Gmail token could be used to send mail, as before.

**Every action the features take**

| Action | Starts from | Approval |
|---|---|---|
| Create a draft and label the conversation | An incoming email, or a reminder that is due | None. A person sends the draft. |
| Change or delete a draft | A decision in the review screen | A person |
| Delete an unsent reminder draft | The person has replied | None. See below. |
| Create a Clio task | A proposed call task | A person |
| Create one of the two labels | A click on the Connections page | An administrator |

The Clio connector can also add a note to a matter. No feature uses it.

**The ledger** (`ledger/ledger.go`)
- Each action has a key. The ledger does an action with the same key only once, also after a restart.
- A successful action is written to the audit log.
- One gap: if the worker dies between the action and the record, and the provider cannot be asked, the action can run twice. This applies to changing and deleting a draft. Repeating those has the same result.

**Checks before an approved action** (`review/carryout.go`)
- The approver may still approve.
- The firm is open.
- The records are read again. For a Clio task: the original task is still open and on the same matter, the matter is not closed or dead, and no task with the same name is open.
- For a draft: it still reads as it did in the review item. A draft that a person changed in Gmail is left alone.

**Business hours**
- Jobs that write to Gmail or Clio check the hours before they start and again shortly before they write. Outside hours they wait (`rules/hours.go`).
- Holidays are not known to the system.
- **Known exception:** creating a Gmail label from the Connections page does not check the hours. It is an administrator's own click. It goes through the ledger and the audit log.

**The reminder draft that is removed** (`takeBack` in `followup/group.go`)
- When a person replies, the system removes the reminder draft it made for them. Before it does, it checks the business hours and reads the conversation again.
- It looks only at a draft that answers the firm's last message. A draft that answers the person's email, such as the reply workflow's, is never touched.
- It removes only a draft it made itself, and only if its words and recipients are unchanged and nothing is attached.
- It does not remove a draft that is also the reminder for another follow-up in the same conversation.
- If it cannot tell, it leaves the draft and tells staff.
- Between this check and the removal there is a short moment. A change made to the draft in that moment is lost.

**Files attached to a new conversation** (since PRD 2.1, [DECISIONS.md](DECISIONS.md) 15.8)
- A person can attach up to 10 files, 20 MB in all, to the one new conversation of a matter. They are the only content of an email that the system keeps, and only from the request until the draft exists in Gmail or the request ends without one. A trigger in the database deletes them in the same transaction that ends the request.
- They are encrypted with the installation's key (`internal/secrets`), bound to the firm, the matter and the position, so a file cannot be read under another matter's name. A backup made while files wait holds them encrypted.
- The API reads the form in memory and writes no temporary file to disk. It accepts a form only with the header `X-Lexora-Files: 1`: a web page of somebody else can send a form to the API, but cannot add that header.
- A file's name is untrusted. It is cleaned before it reaches a header of the email or the audit log: no control characters or line breaks, no slashes, at most 200 bytes. A file that names itself an email or a part of one is attached as a plain file.
- The audit log holds the names and sizes of the files. The program's log holds nothing of them.
- The draft with the files is never sent by the system. It is created once, through the ledger, as before.

## 8. Requests the server makes

**The AI address** (`ai/client.go`)

A firm's administrator types this address. Without a guard, it could point into the server's own network.

- By default the address must use HTTPS and must be public.
- The check runs again when the connection is made, on the real network address. A name that points to a private address is refused too (`refusePrivate`).
- Redirects are not followed.
- A saved key is kept only while provider and address stay the same. If either changes, the key must be typed again (`saveAI` in `api/settings.go`).
- `LUXORA_AI_ALLOW_PRIVATE_ADDRESSES=1` **switches the guard off** for the whole installation. It is meant for a local model at one firm. Leave it empty where several firms share an installation.
- With that setting, a provider of the kind "local" may use plain HTTP, also to a public address. Email text would then travel without encryption.

**Google and Clio** (`auth/auth.go`, `clio/api.go`)
- The addresses are fixed in the code. Clio's depends on the region, from a list of four.
- Requests for tokens and to Clio do not follow redirects.
- In production, `LUXORA_WEB_URL` must be HTTPS when Google or Clio is set up.

**The alert webhook** (`alerts/alerts.go`)
- Whoever runs the installation sets `LUXORA_ALERT_WEBHOOK_URL`. A firm cannot set it.
- Plain HTTP and private addresses are allowed here. The message is not signed.
- An alert holds the name of a connection, counts, a firm id and a day. It holds no email text.
- The address can contain a secret. Its path and query are removed from the log. The host name can appear there.

## 9. Running it

**What `compose.yaml` publishes**
- Only the web app, by default on `127.0.0.1:3100`.
- The API and the database are reachable only from the other containers.
- **HTTPS is not part of the product.** The installer puts a proxy in front of the web app.
- Traffic between the containers is not encrypted. For a managed database, use `sslmode=verify-full` as `deploy/README.md` shows.

**How the containers are restricted**

| Container | No new privileges | All capabilities dropped | Read-only file system | Runs as |
|---|---|---|---|---|
| `api`, `worker`, `migrate` | Yes | Yes | Yes | User 10001 |
| `web` | Yes | Yes | No | User `node` |
| `db`, `ollama` | Yes | No | No | Set by the image |

- There are no limits on memory, processor time or outgoing connections.
- Base images are named by version, not by a fixed digest. `ollama` uses `latest` unless you set a version.

**Secrets in `.env`**
- `LUXORA_SECRET_KEY`, `LUXORA_DB_OWNER_PASSWORD`, `LUXORA_APP_DB_PASSWORD`, `LUXORA_GOOGLE_CLIENT_SECRET`, `LUXORA_CLIO_CLIENT_SECRET`.
- `LUXORA_DATABASE_OWNER_URL` and `LUXORA_DATABASE_URL` contain passwords. `LUXORA_ALERT_WEBHOOK_URL` can contain a token.
- `deploy/make-env` creates random secrets and sets the file to mode 600. Git ignores `.env`. The API and the worker do not get the owner's password.

**Backups**
- `deploy/backup` writes the whole database to one file. **The file is not encrypted.** Tokens and AI keys inside it are.
- The secret key is not in the backup. Keep a copy of `.env` in another place.
- The script does not delete old backups. `deploy/check-backup` tests that a backup can be restored.

**Monitoring**
- The worker looks for problems every five minutes: a lost connection, an unchecked mailbox, waiting jobs, failing jobs.
- The alerts run inside the worker. They cannot report that no worker is running. Use outside monitoring.
- The worker's health check only sees whether a network connection is open. It does not prove that jobs are done.

## 10. What was reviewed and what was not

### Internal review, 23 and 24 December 2026

The project did this itself, by reading the code. It was not an outside assessment and not a penetration test. It found seven things.

1. **Hidden text in HTML mail could reach the AI.** Near-white text, large offsets and clipped boxes were not noticed.
   - Fixed in `gmail/read.go`. Tests: `gmail/read_hidden_test.go`.
   - Open: the four kinds of text listed in section 6.
2. **A removed employee could still write as the firm** from an address they keep.
   - Fixed with `users.removed_at` (migration `0610`) and `FormerStaff` in `connect/former.go`. Tests: `connect/former_test.go`.
   - Open: if that address is also a connected mailbox, its later mail without the `SENT` label goes to a person.
3. **An administrator could enrol another firm's employee** into their own firm.
   - Fixed: a person must accept the firm (migration `0620`, `api/server.go`). Test: `TestAFirmMustBeAcceptedFirst`.
   - Open: the entry that was not accepted still stops the right firm from adding that address.
4. **One firm could hold every AI worker.**
   - Fixed with `LUXORA_AI_WORKERS` and `LUXORA_AI_JOBS_PER_FIRM`.
   - Open: several misbehaving firms together can still fill the workers. The default has no limit per firm. That is right only for an installation with one firm. `deploy/hosted.yaml` sets 8 workers and 2 jobs per firm.
5. **A failed alert webhook showed the operator's internal host name** to a firm's administrator.
   - Fixed in `alerts/alerts.go`. Test: `TestAFailedWebhookDoesNotSayWhereItIs`.
   - Open: the failed jobs list still shows the raw errors of other kinds of jobs.
6. **Another website could reach the development login** through the web app.
   - Fixed in `web/src/proxy.ts` and `api/guard.go`. The development login is refused in production.
   - Open: the limit described in section 5, under "The development login".
7. **Creating a Gmail label does not check business hours.**
   - Not changed. It is a known exception, described in section 7.

### Found and fixed earlier, during the build

Each has tests.

- A From address, which anyone can write, was trusted.
- A secret inside a struct field could be printed. Now `core.Secret`.
- The AI address could point into the server's own network.
- A saved AI key could be sent to a changed address.
- Forged `Authentication-Results` headers could be believed.
- A rejected draft was deleted without looking at it again.

### Never tried against the real services

- Sign-in with Google.
- Connecting Gmail and Clio, renewing the access and withdrawing it.
- The form of the `Authentication-Results` header on a real mailbox.
- The hidden-text checks on real mail.

### Not done

- An assessment by an outside party, or a penetration test.
- A check of dependencies for known vulnerabilities.
- Google's verification of the app. A hosted version needs it. It has not been started.

## 11. Known limits and open items

A firm can go through this list before go-live.

**Decide or arrange first**
- [ ] Put an HTTPS proxy in front of the web app.
- [ ] Encrypt the server's disk and the backups.
- [ ] Set up outside monitoring of the worker.
- [ ] Keep `LUXORA_ENV=prod`.
- [ ] Shared installation: leave `LUXORA_AI_ALLOW_PRIVATE_ADDRESSES` empty and set `LUXORA_AI_JOBS_PER_FIRM`.
- [ ] Test sign-in, Gmail and Clio with real accounts and data that is not confidential.
- [ ] In that test, count how many genuine emails are held for a person.
- [ ] Check the dependencies for known vulnerabilities.
- [ ] Read the AI provider's terms for client data.
- [ ] Decide who in the firm may be a user. Every user sees every review item.
- [ ] Decide how long data may be kept.

**Accept or work around**
- [ ] **Sending.** The Gmail permission allows it. Only our code decides what is sent (section 7).
- [ ] **Clio access after disconnecting.** The system erases its tokens and asks Clio to end the access token. Clio has no way for us to end the refresh token (comment on `Withdraw` in `auth/connect.go`). It stays valid until a person removes the app in Clio.
- [ ] **Plain text.** Only tokens and AI keys are encrypted by the application.
- [ ] **No retention period.** No job deletes firm data. The queue's own finished jobs are the exception: failed ones go after 30 days.
- [ ] **The email dashboard shows who wrote and what about.** Every signed-in person sees the sender and the subject of the unread email in the mailboxes they may see, and can read one email through "Preview email". The mailbox limits apply (DECISIONS 11.6, 16.4). No email text is stored.
- [ ] **The bank closing files hold client data in plain text:** names, addresses, lenders and notes, typed by staff. Every signed-in person of the firm can read and change every file. The audit log names the fields that changed, never their values (DECISIONS 16.7).
- [ ] **Matters and tasks are shown as Clio gives them** to every signed-in person of the firm, whatever their own rights in Clio are: the firm's one Clio connection reads them (DECISIONS 16.8).
- [ ] **A link into Gmail names the mailbox** in its address (`authuser`), so that Gmail opens the right account. It is the firm's own address, shown to the firm's own staff.
- [ ] **The export of the bank closing files** is a file on the person's own computer. A cell that begins like a formula is made harmless.
- [ ] **No access per matter.** All staff see all review items and their conversations. This includes conversations from mailboxes they cannot open in Gmail.
- [ ] **Text leaves the firm.** A cloud AI provider receives the text of the conversations it is asked about.
- [ ] **Number of AI requests.** One incoming email can start two pieces of AI work: an answer draft, and a look at the follow-up it belongs to. Each can ask the provider twice, and failed work is tried again. The follow-up monitor also asks without a new email.
- [ ] **No forced AI test.** An administrator can run the evaluation set. The system does not demand it before a provider is used.
- [ ] **Removed users.** Connections they made stay active until an administrator disconnects them.
- [ ] **No key rotation.** A new secret key means connecting everything again.
- [ ] **No request limits and no security headers.** The proxy can add both.
- [ ] **Open points of the review.** See the lines marked "Open" in section 10.

## 12. Reporting a problem

The contact address for security problems is **still to be decided**. It must be added here before the first firm uses the system.

Do not put client data, tokens or keys in a report.
