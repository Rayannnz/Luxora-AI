# Luxora AI web app

The Next.js front end of the Gmail + Clio task assistant described in [`../PRD.md`](../PRD.md), requirement FR-15.

Staff see the daily report and the review queue. Administrators manage connections, settings, users, the audit log and failed jobs.

## Run it

The app needs the Go API. For development, `scripts/dev-api up` (from the repository root, needs Docker) starts a stub of it on http://localhost:8080 that answers with made-up data.

```bash
npm install
npm run dev
```

To use another API address, copy `.env.example` to `.env.local` and change `LUXORA_API_URL`.

Then open http://localhost:3100. The app opens on the daily report.

## What works today

Every screen shows what the API returns, and buttons such as Approve, Save and Replay send their action to it. Against the stub API an action is accepted but changes nothing.

People sign in with Google. The API decides whether a sign-in is needed: with its development login or as a stub, the app opens without one. Connect and Reconnect send the browser to Google or Clio. All of this was tested against stand-in servers only; no real account has been connected yet.

All requests are made on the server, in `src/lib/api.ts`. The browser never calls the API.

## Checks

```bash
npm run check   # lint and format
npm test        # settings rules, API client, API contract
npm run build   # compile and type-check, no API needed
```

## More

`AGENTS.md` has the conventions for working on this code. The app is built from the MIT-licensed template [next-shadcn-admin-dashboard](https://github.com/arhamkhnz/next-shadcn-admin-dashboard); its licence is in `LICENSE.template`.
