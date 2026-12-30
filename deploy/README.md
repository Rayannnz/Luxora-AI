# Running Lexora

Lexora watches a law firm's Clio tasks and Gmail, drafts follow-up reminders for staff to send, and queues for a person whatever it is unsure about. It sends email only from a mailbox for which the firm's administrator switched that on, and it is off at first.

This guide is for the person who installs and runs it. All commands are run from the folder that holds `compose.yaml`. On Windows, run the `deploy/...` scripts in Git Bash.

| Service | What it does | Reachable from |
|---|---|---|
| `web` | The web app that staff open. | Outside, on `LUXORA_WEB_PORT`. |
| `api` | Answers the web app. | The other containers only. |
| `worker` | Works around the clock: mailbox checks, the follow-up monitor, email replies, alerts. | Nothing. |
| `db` | PostgreSQL 17. All data and the job queue. | The other containers only. |
| `migrate` | Brings the database up to date at each start, then exits. "Exited (0)" is normal. | Nothing. |

You need Docker with Compose 2.24 or later, about 4 GB of disk, and internet access while the images are built.

## Try the demo first

The demo is the whole product with an invented firm. Its Gmail, Clio and AI are stand-ins on your own machine, so no account is needed.

```bash
deploy/make-env demo
docker compose --profile demo up -d --build --wait
```

Open http://localhost:3100. Within a minute:

- **Daily report** shows what the follow-up monitor found today: one reminder drafted, one reply received, one matter where staff already called, one matter left out because it is dead, one call task proposed, and one task that does not say who must answer. The monitor compares the tasks with Clio every 15 minutes and keeps the report up to date; the screen reads it again every minute.
- **Review** holds the proposed call task for Helen Brandt. Approve it, and the task is created once in the stand-in Clio. To see it there:

  ```bash
  docker compose exec standins wget -qO- 'http://127.0.0.1:8080/api/v4/tasks.json?fields=id,name,priority,due_at'
  ```

- After five minutes, the **Audit log** shows an alert: the sample firm's Bank Closings mailbox needs reconnecting.

To see what happens when an email arrives, make the Harlow attorney answer before you "send" the reminder:

```bash
docker compose --profile demo exec standins wget -qO- --post-data='' http://127.0.0.1:8080/demo/reply
```

Within a minute the mailbox check finds the message. The follow-up is then looked at again, at the earliest two minutes after its last look: the reminder draft is taken back and the daily report lists the answer under **Responses received** instead. The reply workflow drafts an answer to it, labelled **Email Replies**. The audit log shows each step.

Each day just after midnight, New York time, the stand-ins add the same scenario on new matters, so the monitor has something to find every day. The demo firm is open around the clock except for the last minute of each day. The stand-ins keep what they hold in memory, so drafts and created tasks are gone from them after a restart.

**Everyone who opens the demo is its administrator, without signing in.** Leave `LUXORA_WEB_BIND` at `127.0.0.1`. The demo answers only at `localhost` (or `127.0.0.1`), under no other name.

**Nothing can be connected in the demo.** Its Gmail and Clio are stand-ins, so **Connect**, **Reconnect** and **Disconnect** on the Connections page only say so. To connect a real mailbox, run the trial below.

Stop it and delete its data:

```bash
docker compose --profile demo down -v
rm .env      # before you make the settings for a real installation
```

## A trial with a real Gmail mailbox

The step after the demo. You sign in with Google and connect a real Gmail mailbox, and the product works on real mail. Clio is still a stand-in, so you need no Clio account.

**Nothing here has been tried with a real Google account yet.** Expect to find faults. When something does not happen, read the worker's log and the **Audit log** and **Failed jobs** screens.

Use a mailbox made for testing, never one that holds client mail.

| You need | It plays |
|---|---|
| A Gmail mailbox to connect | The firm's mailbox. Drafts and labels appear in it. |
| A second mailbox of your own, at any provider | The other attorney, "Dana Reyes". You write to it and answer from it. |
| A Google account to sign in with | The trial firm's administrator. It may be the first mailbox. It must not be the second: a user's address counts as the firm's own, so its replies would not count as answers. |
| A Google Cloud OAuth client | Sign-in and the Gmail connection. Step 1 makes it. |

### 1. Create the Google client

In the [Google Cloud console](https://console.cloud.google.com), in a project of your own:

1. In the API Library, choose **Gmail API** and click **Enable**.
2. Go to **Google Auth platform** > **Branding** > **Get started**. Give an app name and your support email. For **Audience** choose **External**. Finish with **Create**.
3. Under **Audience** > **Test users**, add the account you sign in with and the mailbox you connect. Leave the publishing status at **Testing**.
4. Under **Data access** > **Add or remove scopes**, add `https://www.googleapis.com/auth/gmail.modify` and save.
5. Under **Clients** > **Create client**, choose **Web application**. Under **Authorized redirect URIs** add these two, then create the client:

   ```
   http://127.0.0.1:3100/auth/callback
   http://127.0.0.1:3100/connect/callback
   ```

6. Copy the client ID and the client secret. Google shows the secret once.

The addresses say `127.0.0.1` and not `localhost` because Clio accepts a plain-HTTP address only in that form, and one address serves both services. `deploy/make-env` sets it as `LUXORA_WEB_URL`.

Google says a change to a client's addresses can take from five minutes to a few hours to work. While the app is in testing, Google ends the Gmail access after seven days. The Connections page then says that the mailbox needs reconnecting.

### 2. Write the first email

From the mailbox you will connect, write to the second mailbox and ask for the signed contract. For example, with the subject "2026-0412 Harlow purchase":

> Dear Counsel, would you please send us the signed contract? Regards, Baksh Law Closing

Do this before step 4. The monitor looks for the conversation when it first looks at the follow-up. It does not notice an email that the firm sends later that day.

### 3. Start

```bash
docker compose --profile demo down -v     # only if the demo is running
rm .env                                   # only if it is the demo's
deploy/make-env trial
```

Fill in four lines of `.env`:

| Line | Value |
|---|---|
| `LUXORA_GOOGLE_CLIENT_ID`, `LUXORA_GOOGLE_CLIENT_SECRET` | From step 1. |
| `LUXORA_TRIAL_ADMIN_EMAIL` | The Google account you sign in with. |
| `LUXORA_TRIAL_CONTACT_EMAIL` | The second mailbox. |

Write each address exactly as its mailbox shows it, dots included. Gmail delivers `jane.doe` and `janedoe` to the same person, but the product compares addresses as they are written.

```bash
docker compose up -d --build --wait
```

### 4. Sign in and connect

1. Open http://127.0.0.1:3100, with exactly this address and not `localhost`, in Chrome, Edge or Firefox, and choose **Continue with Google**. Google warns that the app is not verified. Continue, and confirm the firm. Safari does not keep the sign-in cookie of a site without HTTPS.
2. On **Connections**, connect "Closings mailbox". Choose the mailbox and leave every permission ticked.
3. On the same page, press **Create label** for each of the two Gmail labels.

### 5. What to expect

The stand-in Clio holds one matter, **2026-0412 · Harlow purchase**. On it the firm waits for the signed contract from the seller's attorney, and the follow-up task is due.

- **Within 15 minutes** the daily report lists the follow-up. On the day you wrote the email it says "Held back: staff engaged today".
- **Answer from the second mailbox.** Within a few minutes the report lists the answer under **Responses received**, and a draft answer appears in the conversation in Gmail, labelled **Email Replies**.
- **From the next day,** if nobody answered, a reminder draft appears in the conversation, labelled **Task Draft (Clio)**. Send it from Gmail, and the day after brings the next one. After three reminder days the product proposes a call task under **Review**.

A day is the firm's day. The trial firm is in New York time and open around the clock. Both can be changed under **Settings**.

Stop the trial and delete its data with `docker compose down -v`.

### The AI in a trial

The trial starts with the stand-in AI, which answers at once with fixed sentences. To use a model of your own, choose it under **Settings** > **AI provider** and run the evaluation there. For Ollama on this machine: provider "local", address `http://host.docker.internal:11434/v1`, and the model's name.

- A local model is asked to answer without thinking first. On a machine without a large graphics card, each answer still takes a while and keeps the processor busy meanwhile.
- Ollama cuts off a prompt that is longer than its context length, and does not say so. Set Ollama's context length to at least the "context tokens" in Settings, or lower that setting to Ollama's.
- **Measured on 24 December 2026** on a PC with 12 processor threads and an old graphics card (Quadro K620, which Ollama 0.40 cannot use): `qwen3.5:4b` needed about 130 seconds for one answer to a prompt of 1,250 tokens, and about 60 when it could reuse the start of the last prompt. That was with Ollama started so that it ignores the card (`CUDA_VISIBLE_DEVICES=-1` in Ollama's environment). Left to itself, Ollama was four times slower. Set the "Timeout" in Settings well above what you measure: 600 seconds was enough there.
- A model this small is not good enough for the work. It misread a real reply and wrote a weak answer ([TASKS.md](../TASKS.md), section 3). The product then does the safe thing, which is to refuse the answer and pass the case to a person, but nothing useful gets drafted.
- **Write the instructions about tone and content only.** The program adds the greeting, "Regards," and the sign-off line itself, and refuses an answer that repeats them. A model that is told to write them does, and every answer is then refused. The daily report names the rule an answer broke.

### A hosted model through OpenRouter

OpenRouter gives one key for models of several makers.

1. Under **Settings** > **AI provider** choose "OpenRouter". The form puts the standard address, `https://openrouter.ai/api/v1`, into the address field by itself. The dropdown beside the field, "Standard addresses", offers the known addresses of the chosen provider.
2. Press **Choose a model** beside the model's name. The list comes from OpenRouter, grouped by maker, and you can search it. It holds only models that support "structured outputs": Lexora asks every model for an answer in a fixed form, and asks OpenRouter to use only a provider that keeps to it. The list needs no key.
3. Paste the key into the key field yourself. The key is stored encrypted and is never shown again.
4. Press **Check model**. It asks the model one small question with that key, sends no firm data and saves nothing. It says whether the key is accepted and the model answers in the fixed form; a refusal is shown under the field at fault.
5. Save, and run the evaluation on the same screen before you rely on the model. The check shows that the model works, the evaluation how well.

The same two buttons work for "OpenAI API", which lists its models only once the key is in the field, and for a local model. For AWS Bedrock the model's name is typed. A firm that was set up earlier as "OpenAI API" with OpenRouter's address keeps working as it is.

What leaves the machine then: the parts of a conversation and the matter data that a request needs go to OpenRouter and to the provider it chooses. Read their terms before real client mail is processed. Written from OpenRouter's documentation on 25 December 2026. Its list of models was read once through the product that day; nothing has been tried with a key.

## Automatic sending

At first Lexora sends nothing: every email stops as a labelled draft in Gmail. An administrator can switch sending on for each mailbox by itself: **Connections**, the mailbox's card, **Sending**. There are two switches, for follow-up reminders and for answers to incoming email. One mailbox can send while another keeps every email as a draft.

- A reminder is then sent as soon as it is written, when the conversation names the matter or the client and the AI was sure about it. Otherwise it stays a draft, and the daily report says why.
- An answer is sent only when every check passed. One with a doubt stays a draft, and approving its item on the Review screen sends it.
- More answers wait for a person than you may expect: when the matter was found by the sender's address alone, when the email is more than two days old, has attachments or mentions payments or bank details, and when the answer holds an amount or a long number.
- Only what is written after the switch is turned on is sent. A draft that is already waiting in Gmail stays a draft.
- Lexora never answers an out-of-office message or a mailing list by itself. It sends at most one answer a day by itself in one conversation, and three a day to one address.
- It sends inside the firm's business hours only. The business hours do not know public holidays: on a holiday that is a working day in Settings, switch sending off or change the hours.
- Every sending is in the audit log, and the daily report says for each reminder whether it was sent.
- No new permission from Google is needed: the mailbox's existing connection covers it.

Switch it on for reminders first, and read what was sent for some days before you switch on the answers. To stop it, switch it off: that also stops work that is already in progress, and what is already a draft stays a draft.

## Keeping it running on one PC

The demo, a trial and a firm's installation all run the same way: as Docker containers on this machine. Nothing has to be deployed anywhere, and no terminal or browser has to stay open.

- **The automation is the `worker` container.** It checks each connected mailbox every 60 seconds at any hour. In the firm's business hours it reads Clio and looks at the follow-ups every 15 minutes, and drafts answers to incoming email.
- **It runs for as long as Docker runs.** The containers start again by themselves when Docker starts. Let Docker Desktop start when you sign in to Windows: Docker Desktop > Settings > General.
- **A PC that sleeps or is switched off does nothing meanwhile.** When it is back, the mailbox check reads what arrived in between, and the next look at the follow-ups comes within 15 minutes.
- **Plain HTTP at `http://127.0.0.1:3100` is enough** while the web app is opened only on this PC. Leave `LUXORA_WEB_BIND` at `127.0.0.1` and `LUXORA_ENV` at `dev`, as `deploy/make-env trial` sets them. `prod` insists on HTTPS, which is needed as soon as another machine opens the web app.
- **Connecting a real mailbox needs a Google client** even on one PC. Google gives no application access to Gmail without one. It is free and is made in the Google Cloud console: step 1 of the trial above.

| To | Run |
|---|---|
| See that everything runs | `docker compose ps` |
| See what the automation did | The **Audit log** screen, or `docker compose logs --tail 100 worker` |
| Pause everything, and keep the data | `docker compose stop` |
| Go on | `docker compose up -d --wait` |

### With the real Clio too

The trial keeps Clio as a stand-in. An installation with the real Clio needs a Clio application as well as the Google client. These steps were followed once, on 23 and 24 December 2026, with a Clio trial account in the United States: connecting, reading tasks, matters, contacts and notes, and picking up a changed task all worked. Custom fields and creating a task in Clio were not tried.

**1. A Clio account to build against.** Clio has no separate test system.

- *For testing with invented data:* sign up for a free 7-day Clio Manage trial through Clio's link for developers, https://www.clio.com/signup/?country=us&referral_code=api-dev (`gb`, `ca` or `au` for the other regions). To keep it, apply at https://www.clio.com/partnerships/developers/developer-intake/. Clio reviews the application and then turns the trial into a free developer account. Its documentation does not say how long the review takes.
- *For the firm's real data:* the firm's own Clio Manage account. Clio calls this a private app. It needs a paid plan other than EasyStart, and Clio does not review it.

**2. The application.** Signed in to that account, open https://developers.clio.com/apps/new (`eu.`, `ca.` or `au.developers.clio.com` for the other regions).

- **Name** and **Website URL:** your own. For one PC, `http://127.0.0.1:3100`.
- **Redirect URIs:** `http://127.0.0.1:3100/connect/callback`. Clio's form accepts only HTTPS addresses and `http://127.0.0.1`. It refuses `http://localhost`.
- **App Permissions:** read and write for **Tasks**, because an approved call task is created in Clio. Read only for **Matters**, **Contacts**, **Custom Fields**, **Users**, and notes if they are listed on their own. Clio's "Matters" permission covers notes. When you connect, the product asks Clio for one record of each kind, and refuses the connection with a message when Clio refuses one of them; the server's log names which. After a change of permissions, Clio must be connected again. **Look at the permissions again after every edit of the application:** in the first real test, changing the Redirect URI cleared every tick, and Clio then answered "403 forbidden" to everything.
- Afterwards the application's page shows its **Client id** and **Client secret**.

**3. The installation.**

```bash
deploy/make-env local
```

Fill in `LUXORA_GOOGLE_CLIENT_ID`, `LUXORA_GOOGLE_CLIENT_SECRET`, `LUXORA_CLIO_CLIENT_ID` and `LUXORA_CLIO_CLIENT_SECRET` in `.env`. Then start it and add the firm. The address is the Google account that signs in:

```bash
docker compose up -d --build --wait
docker compose run --rm migrate add-firm -name "Example Law" \
  -admin-name "Alex Morgan" -admin-email alex.morgan@example.com \
  -mailboxes "Closings mailbox"
```

**4. In the web app,** at http://127.0.0.1:3100: sign in, connect the mailbox and Clio on **Connections**, and create the two labels. Under **Settings**, choose the AI provider, write the instructions and make them the active version, and check the business hours and the Clio field and role names against the Clio account.

**5. Something to follow up on.** A new Clio account is empty. For a first test, add one matter with a related contact whose relationship is "Seller Attorney" and whose email is your second mailbox, and a task on that matter named "Follow up with seller attorney re: signed contract", due today and assigned to yourself.

## On a firm's own machine

> **Before a firm can use it** you need a Google Cloud OAuth client and a Clio developer application, and their ids and secrets in `.env` (see "Sign-in with Google, and connecting Gmail and Clio" in `.env.example`). Without the Google client nobody can sign in. Sign-in and both connections were tried once with real accounts, on one PC with a Clio trial account ([TASKS.md](../TASKS.md), section 3, says what was seen and what was not): try them with the firm's own accounts before you rely on them.

1. Create the settings, with fresh random secrets:

   ```bash
   deploy/make-env            # or: deploy/make-env ollama   for a local AI model
   ```

   Keep a copy of `.env` in a safe place, such as a password manager. It is not in the backups.

2. Start:

   ```bash
   docker compose up -d --build --wait
   docker compose ps
   ```

   Every service except `migrate` must say `healthy`.

3. Add the firm and its first administrator. The address is the Google account they will sign in with.

   ```bash
   docker compose run --rm migrate add-firm -name "Example Law" \
     -admin-name "Alex Morgan" -admin-email alex.morgan@example.com \
     -timezone America/New_York -mailboxes "Closings mailbox"
   ```

   It also adds the firm's Clio connection and one Gmail mailbox for each name, all not yet connected. At the first sign-in the administrator confirms the firm, as does everyone added later, and then connects them on the Connections page. A new firm has no instructions for the AI: the administrator writes them under **Settings** and makes that version the active one. Until then the daily report says that the AI was not used. Run `docker compose run --rm migrate add-firm -h` for every option.

4. Put HTTPS in front of the web app (next section).

5. Set up [backups](#backups).

The containers start again by themselves after a restart of the machine, as long as Docker starts.

| To | Run |
|---|---|
| See the state | `docker compose ps` |
| Read the log | `docker compose logs --tail 100 worker` (or `api`, `web`, `db`) |
| Stop | `docker compose down` |
| Start again | `docker compose up -d --wait` |
| **Delete everything, data included** | `docker compose down -v` |

### A local AI model

`deploy/make-env ollama` adds Ollama. After the start, download a model once, then choose it in the web app's Settings: provider "local", address `http://ollama:11434/v1`, and the same model name.

```bash
docker compose exec ollama ollama pull qwen2.5:14b
```

Without a graphics card a model of this size is slow. To give the container a card, follow Docker's guide for GPU support in Compose. To use Ollama installed on the machine itself, make the settings without `ollama`, set `LUXORA_AI_ALLOW_PRIVATE_ADDRESSES=1`, and use `http://host.docker.internal:11434/v1`.

## HTTPS

The web app speaks plain HTTP and by default listens on this machine only. Put a proxy on the same machine in front of it. With [Caddy](https://caddyserver.com), which gets and renews the certificate itself, the whole configuration is:

```
luxora.example-firm.com {
	reverse_proxy 127.0.0.1:3100
}
```

- With another proxy, pass on the original `Host` header (nginx: `proxy_set_header Host $host;`). Without it the web app refuses every button and form.
- Open only ports 80 and 443 in the firewall.
- If the proxy is on another machine, set `LUXORA_WEB_BIND` to this machine's address on the private network, and let the firewall admit only the proxy to that port.

## Many firms, with a managed PostgreSQL

The same images, without the database container. Every firm's rows are kept apart inside the database.

1. Create an empty PostgreSQL 17 database named `luxora`. You need its owner's address. The owner must be allowed to create roles, because the first migration creates `luxora_app`.
2. Run `deploy/make-env`, then set in `.env`:

   ```
   LUXORA_DATABASE_OWNER_URL=postgres://owner:password@host:5432/luxora?sslmode=verify-full
   LUXORA_DATABASE_URL=postgres://luxora_app:password@host:5432/luxora?sslmode=verify-full
   ```

   The password in the second address is the value of `LUXORA_APP_DB_PASSWORD`. If the provider uses its own certificate authority, `sslmode=require` encrypts without checking the certificate.
3. Leave `LUXORA_AI_ALLOW_PRIVATE_ADDRESSES` empty, so that no firm can point its AI address into your network. The firms share the AI workers: each worker runs `LUXORA_AI_WORKERS` AI jobs at once (8 here), and one firm gets at most `LUXORA_AI_JOBS_PER_FIRM` of them (2 here), so a firm whose AI provider never answers cannot stop the others. Raise the first when jobs in the queue "ai" wait while the AI providers are not busy, and keep the second well below it.
4. Start with both files, and as many workers as you need:

   ```bash
   docker compose -f compose.yaml -f deploy/hosted.yaml up -d --build --wait --scale worker=3
   ```

5. Add each firm with `docker compose -f compose.yaml -f deploy/hosted.yaml run --rm migrate add-firm ...`, as in step 3 above.

Use the provider's direct address, or a pooler in *session* mode. A pooler in *transaction* mode breaks the job queue and the migration lock.

The scripts for backups are for the bundled database only. Here, turn on the provider's own backups and restore one as a test.

On another platform, run the images `luxora-backend` (commands `migrate`, `api`, `worker`) and `luxora-web` with the environment shown in `compose.yaml`. Run `migrate` to its end before the others start. Give a stopping worker 40 seconds. The API's health check is `GET /readyz` on port 8080. Never publish the API.

## Settings

All of them are in `.env`. After a change, run `docker compose up -d --wait`.

| Setting | Meaning |
|---|---|
| `LUXORA_DB_OWNER_PASSWORD` | The database owner's password. It is read only when the database is new. |
| `LUXORA_APP_DB_PASSWORD` | The password the API and the worker use. Letters and digits only. To change it, change it here and start again; with a managed database, change it in `LUXORA_DATABASE_URL` too. |
| `LUXORA_SECRET_KEY` | Encrypts saved Gmail and Clio access and AI keys: 32 bytes in base64. |
| `LUXORA_ENV` | `prod`. Only the demo and a trial use `dev`. |
| `COMPOSE_PROFILES` | Extra services: empty, `ollama`, or `demo` for the stand-ins of the demo or of a trial. |
| `COMPOSE_PROJECT_NAME` | The name in front of containers and volumes. A new name means a new, empty database. |
| `LUXORA_VERSION` | The version of the images. |
| `LUXORA_WEB_BIND`, `LUXORA_WEB_PORT` | Where the web app listens. `127.0.0.1` and `3100` by default. |
| `LUXORA_AI_ALLOW_PRIVATE_ADDRESSES` | `1` allows an AI provider on this machine or a private network. |
| `LUXORA_AI_WORKERS` | How many AI jobs one worker runs at once, for all firms together. 4 by default, 8 with `deploy/hosted.yaml`. |
| `LUXORA_AI_JOBS_PER_FIRM` | The most AI jobs one firm may run at once; smaller than `LUXORA_AI_WORKERS`. `0`, the default, leaves it to the firm's own setting; 2 with `deploy/hosted.yaml`. |
| `LUXORA_OLLAMA_VERSION` | The version of the Ollama image. Set a fixed one for a real installation. |
| `LUXORA_ALERT_WEBHOOK_URL` | Where alerts are posted. Optional. |
| `LUXORA_DATABASE_OWNER_URL`, `LUXORA_DATABASE_URL` | A managed database. Empty for the bundled one. |
| `LUXORA_DEV_LOGIN`, `LUXORA_STANDIN_GMAIL_URL`, `LUXORA_STANDIN_CLIO_URL` | The demo, and the last one a trial too. The program refuses them in `prod`. |
| `LUXORA_TRIAL_ADMIN_EMAIL`, `LUXORA_TRIAL_CONTACT_EMAIL` | A trial only: who signs in, and whom the stand-in Clio says the firm is waiting for. |

## Alerts

Every five minutes, at any hour, the worker looks for:

| Alert | What to do |
|---|---|
| A connection needs reconnecting | An administrator reconnects it on the Connections page. |
| A mailbox has not been checked for 30 minutes, or for three times its interval | See whether the worker is healthy and can reach Google. |
| Jobs have waited more than 15 minutes | Read the worker's log. For the queue "ai", check the AI provider. Run more workers if the load is real. |
| Jobs keep failing | Open Failed jobs, correct the cause, replay them. |
| The program's own job keeps failing | Read the worker's log. It affects every firm. |

Each is written once a day per problem to the firm's audit log and to the worker's log at level `ERROR`. With `LUXORA_ALERT_WEBHOOK_URL` set, it is also posted there as JSON with the fields `text`, `type`, `firm_id` and `day`. An alert holds the connection's name and counts, never email text, a subject, a token or a key.

The worker sends the alerts, so it cannot report that it is itself down. Let your monitoring watch that `docker compose ps` shows every service healthy. Docker restarts a program that stops, but not one that is merely unhealthy.

## Backups

```bash
deploy/backup                        # writes deploy/backups/<name>-<time>.dump
deploy/check-backup                  # proves that a backup can be restored
deploy/restore <file>                # into an installation with an empty database
deploy/restore <file> --replace      # throws away the present data
```

- Run `deploy/backup` every night with cron or the Task Scheduler, and copy the file to another machine. The script does not delete old files.
- A backup holds client data. Store it encrypted, with access for few.
- `.env` is not in a backup. Without its `LUXORA_SECRET_KEY` the data can be read, but every connection must be made again.
- `deploy/check-backup` backs up, restores the file into an empty database next to the real one, and compares every row and access rule. The API and the worker pause meanwhile. Run it monthly, outside business hours.
- To move to a new machine: copy the program, `.env` and the backup there, then run `deploy/restore <file>`.

## Upgrades

1. `deploy/backup`
2. Get the new version of this folder, and compare `.env.example` with your `.env` for new settings.
3. Set `LUXORA_VERSION` in `.env` to the new version's name, so the old images stay.
4. `docker compose up -d --build --wait`. The migration runs first; the rest starts only if it succeeds.
5. `docker compose ps`, then open the web app.

The database only moves forward. To go back, get the old version of the folder, set the old `LUXORA_VERSION`, and run `deploy/restore <the backup from step 1> --replace`. Work done since that backup is lost from the database, while drafts and Clio tasks made since then still exist.

## When the secret key must change

Change `LUXORA_SECRET_KEY` when someone who should not have seen it may have. There is no way to re-encrypt with a new key: what was saved with the old one is forgotten and entered again.

1. `docker compose stop web api worker`
2. Forget what the old key encrypted:

   ```bash
   docker compose exec -T db psql -U postgres -d luxora -v ON_ERROR_STOP=1 < deploy/change-secret-key.sql
   ```

3. Put a new key in `.env`: `head -c 32 /dev/urandom | base64`
4. `docker compose up -d --wait`
5. An administrator of each firm reconnects Gmail and Clio, and types the AI key again.
6. If the old key may have leaked together with a database or a backup, also withdraw the old access at Google and Clio, and replace the AI keys at the provider.

Old backups still need the old key. Keep it with them, or accept connecting again after restoring one.
