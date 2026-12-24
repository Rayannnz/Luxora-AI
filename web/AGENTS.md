# AGENTS.md

## Project overview

This is the Luxora AI web app: the Next.js front end of the Gmail + Clio task assistant described in `../PRD.md` (FR-15). Staff use it for the daily report and the review queue. Administrators use it for connections, settings, users, the audit log and failed jobs.

It is built from the template [arhamkhnz/next-shadcn-admin-dashboard](https://github.com/arhamkhnz/next-shadcn-admin-dashboard) at commit `3ec8ae6351bc60007d165209ce38563c4be0d804` (2026-12-23): Next.js 16, React 19, TypeScript, Tailwind CSS v4 and shadcn/ui in the `radix-nova` style. The template's demo screens were removed. Its licence is kept in `LICENSE.template`.

<!-- BEGIN:nextjs-agent-rules -->

## This is NOT the Next.js you know

This version has breaking changes — APIs, conventions, and file structure may all differ from your training data. Read the relevant guide in `node_modules/next/dist/docs/` (resolved from this file's directory; in monorepos the `next` package may not be visible from the repo root) before writing any code. Heed deprecation notices.

This block is written and re-added by `next dev` — verify at `node_modules/next/dist/server/lib/generate-agent-files.js`. Removing it from a diff only re-creates the uncommitted change; committing it with your work keeps the tree clean.

<!-- END:nextjs-agent-rules -->

## Design

Keep the template's default design: the neutral theme, the standard sidebar and header, and the template's own card, table and badge patterns. Do not add a custom colour theme, gradients or glass effects. A custom purple glass theme was built and rejected on 2026-12-23.

Status colours come from one place, `src/app/(main)/dashboard/_components/status-badges.tsx`. Use `StatusBadge` with a tone instead of writing colour classes on a screen.

## State of the build

- **Every screen shows what the Go API returns.** Its endpoints, bodies and errors are listed in `../backend/internal/api/routes.go`, and `../backend/contract/*.json` holds the exact JSON of each answer. Run `../scripts/dev-api up` for a stub API that answers from those files. `LUXORA_API_URL` sets the address (see `.env.example`).
- **All requests go through `src/lib/api.ts`, on the server.** `apiGet` reads and checks an answer against a zod schema, `apiSend` sends an action, and `ApiError` carries the API's `status`, `code`, `message` and `fields`. The browser never calls the API. The session goes with each request at the `SIGN-IN:` comment there. `apiAsk` is for the few POSTs that are answered with JSON.
- **Reading.** Each screen's `_components/data.ts` holds its zod schemas, the types inferred from them, and `getX()`. A file with a value that a Client Component needs, such as `review-kinds.ts`, stays separate: `data.ts` is server-only, so Client Components import only types from it.
- **Acting.** Each screen's `_components/actions.ts` holds its Server Actions, which call `runAction`: it sends the request, refreshes the screen and returns the result. Client Components run them with `useAction` (toast and pending state). Settings forms use `useSave`, which also puts each message of a 422 on its form field. Do not export `runAction` itself as a Server Action: that would let a browser call any API path.
- **Sending.** The system sends only what an administrator switched on in Settings (PRD FR-09), so no text may say that it never sends, or call an email sent unless the API says `sent: true`. An approval that sends (`approvalSends`) asks first. A decision carries `seenMessageId`, the last message of the thread as the screen rendered it: never read it again at the click.
- **Connecting accounts.** Connect and Reconnect are plain forms that POST to `connect/start`, which sends the browser to Google or Clio. They come back to `connect/callback`. A refusal returns to the Connections screen with `?problem=<code>`; the sentences are in `src/lib/sign-in-problems.ts`.
- **Loading and failure.** Each list screen has a `loading.tsx`. There is none at `dashboard/` or for `review/[id]`, because a sent loading state fixes the status at 200 and an unknown review item must answer 404. `dashboard/error.tsx` is the failure state for every screen. Until the follow-up monitor has finished its first check, the daily report shows an empty state. The report is kept up to date through the day, and the screen reads it again every minute.
- **Sign-in.** Google only; the product never handles a password. `auth/start`, `auth/callback` and `auth/sign-out` are route handlers that call the API from the server. The session token is in a cookie that page scripts cannot read (`src/lib/session.ts`), and only `src/lib/api.ts` reads it. `src/proxy.ts` sends a signed-out visitor to `auth/sign-in` and back; without a cookie it asks the API first, because the development login and the stub API need no session. The signed-in user comes from `GET /v1/me` (`dashboard/_components/me.ts`).
- **Staff and administrators.** The API decides. A screen it refuses to staff redirects to `unauthorized/`. The navigation and the search hide a group marked `adminOnly` in `sidebar-items.ts`.
- **Never export a Server Action that reads or writes a cookie by a name the browser gives.** It would hand the session cookie to page scripts.
- **Rules live in the backend.** Due status, business hours and matching are decided by the backend (PRD FR-03, FR-10, FR-05). The web app shows what it is given and never recomputes them.
- **Email and Clio text is untrusted.** Show it as plain text. Never render it as HTML.
- **Test data is invented.** Do not put real client, matter or contact data in this repository.

## Setup

This project uses npm.

```bash
npm install
npm run dev
```

The dev server runs on **http://localhost:3100**. Port 3000 does not work on the development machine: Windows reserves ports 2959 to 3058 there, and `next dev` fails with `listen EACCES`. If a server fails that way, check `netsh interface ipv4 show excludedportrange protocol=tcp`.

Before calling work done, run all three:

```bash
npm run check   # Biome: lint, format, import order
npm test        # Node's test runner: the forms' rules, src/lib/api.ts, the proxy, the sign-in routes, the Server Actions, and every contract file against its schema
npm run build   # compiles and type-checks every route; needs no API
```

`npm run check` reports one warning in the template's own `src/lib/highlighter.tsx`. Class-order notes are fixed with `npx biome check --write --unsafe <path>`.

## Browser tests

`e2e/` holds Playwright tests of every screen. They drive the Chrome that is installed on the machine, and they run against a throwaway copy of the demo with its own containers and data (`e2e/stack`), never against a development server or another installation.

```bash
e2e/stack reset        # builds the current code and starts a fresh copy at http://127.0.0.1:3199
npm run test:browser   # about seven minutes
e2e/stack down         # stop the copy and delete its data
```

- Run them for every change that people can see.
- **Every run needs a fresh copy.** The tests approve the day's one call task, change settings and add users, so a second run on the same copy fails. A run that crosses midnight in New York fails too.
- Files run in the order of their names, one at a time. The top of each file says what it changes in the copy. `support.ts` has the shared helpers.
- `second-copy.spec.ts` holds what cannot share a copy with the rest: rejecting the call task, and the Failed jobs screen with a failed job. It runs only with `LUXORA_E2E_SECOND_COPY=1`, on a fresh copy of its own, and takes about eight minutes because a job fails for six minutes before it gives up.
- `sending.spec.ts` shows automatic sending with real sendings from the stand-in mailbox. It runs only with `LUXORA_E2E_SENDING=1`, on a fresh copy started with `e2e/stack idle`, whose worker the test starts itself after it has switched sending on. It takes about three minutes.
- A new screen gets a test for loading and for its main action. Find a control by its role and name, as a person would, not by a CSS class.
- `support.ts` waits until React has taken over a page before it types. It looks for React's internal `__reactProps$` property; if a React upgrade renames it, every test times out in `patient()`.

## shadcn components

Always read the local component in `src/components/ui/` before using it; individual wrappers may use different primitives. Do not modify files inside `src/components/ui/` or `src/components/calendar/`. Apply styling where the component is used.

## Co-location-based structure

Keep feature code close to the route that owns it.

- Dashboard routes: `src/app/(main)/dashboard/<screen>/page.tsx`
- Screen-specific components, data and schemas: `src/app/(main)/dashboard/<screen>/_components/`
- Shared dashboard components: `src/app/(main)/dashboard/_components/` (status badges, confirm button, `useAction`, shell)
- Shared application components: `src/components/` (`data-table.tsx`, `date-time.tsx`)
- Local shadcn components: `src/components/ui/`
- Shared hooks and utilities: `src/hooks/` and `src/lib/`
- Navigation: `src/navigation/sidebar/sidebar-items.ts`. The search dialog reads the same file.

Keep a component inside its route until another feature reuses it.

## Creating or extending a screen

1. Read the closest existing screen first and follow it: a small server `page.tsx`, a `loading.tsx`, a `_components/data.ts` with the schemas, the types and one `getX()`, a `_components/actions.ts` when it has actions, and one or two components.
2. A list screen uses `DataTable` from `src/components/data-table.tsx`. It is TanStack Table v9; copy the column definitions from an existing table instead of writing the v8 API from memory. Declare `columns`, `getRowId` and `searchText` outside the component.
3. A form uses react-hook-form with a zod schema, and `FormField` from `settings/_components/form-field.tsx`. With the React Compiler on, read form values with `useWatch`, not `form.watch`.
4. An action that changes what the system does asks first: use `ConfirmButton`.
5. Print times with `DateTime` or `formatDateTime` (firm timezone), and date-only values with `formatDate`. Never print a date-only value in a local timezone.
6. Keep `page.tsx` a Server Component. Put interactive code in a Client Component.
7. Add the screen to `sidebar-items.ts` when it belongs in the navigation.
8. Use semantic theme tokens so the screen works in light mode, dark mode and the template's presets.
9. Keep screens accessible: one `h1`, labelled controls, keyboard support, visible focus.

## Code conventions

- TypeScript strict mode is on. Use precise types and avoid `any`.
- Use the existing `@/` import aliases. `cn` comes from the `cn` package.
- Follow the Biome configuration: double quotes, semicolons, two-space indentation, sorted imports, 120-character lines, Unix line endings.
- Avoid new dependencies.
- Keep changes focused and do not refactor unrelated files.

<!-- BEGIN:nextjs-agent-upgrade -->

## Next.js upgrade reminders

Upgrade reminders emitted by this project's installed Next.js CLI during `next dev` or `next build` are part of the `experimental.agentUpgrade` workflow. Follow these reminders' instructions while respecting user instructions declining upgrades.

<!-- END:nextjs-agent-upgrade -->
