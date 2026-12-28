// The live log of scripts/dev: follows the output of the API, the worker and the web app in
// .dev/ and writes it into one terminal, readable, as `next dev` writes its own.
//
//   node scripts/dev-log.mjs [api|worker|web]...   follow these, or all three
//   node scripts/dev-log.mjs --check               check the formatting and exit
//
// The Go program writes one JSON object per line, which a server needs and a person does not
// want to read. The files in .dev/ keep every line as it was written; this only shows them.
// Nothing here is email text, Clio text or an AI's answer: the program does not log those.
import { closeSync, existsSync, openSync, readSync, statSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const color = process.stdout.isTTY && !process.env.NO_COLOR;
const paint = (code, text) => (color ? `\x1b[${code}m${text}\x1b[0m` : text);
const NAMES = { api: 36, worker: 35, web: 32 }; // cyan, magenta, green

// Lines that say nothing to a person watching: the queue's count every five seconds, its
// own housekeeping, and health checks.
const NOISE = [/^producer: Producer job counts$/, /^maintenance\./, /^River client (started|stopped)$/];
const QUIET_PATHS = new Set(["/readyz", "/healthz"]);

// What the program wrote may hold any character. Only printable ones reach the terminal, so a
// line cannot move the cursor or change colours by itself.
const clean = (text) => String(text).replace(/[\u0000-\u0008\u000b-\u001f\u007f-\u009f]/g, "?");

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

const statusColor = (status) => (status >= 500 ? 31 : status >= 400 ? 33 : 32);

/** One line of a program's output as it is shown, or null when it is left out of the view. */
export function format(name, line) {
  const text = line.replace(/\r$/, "");
  if (text.trim() === "") return null;
  const label = paint(NAMES[name] ?? 37, name.padEnd(7));
  let entry;
  try {
    entry = text.startsWith("{") ? JSON.parse(text) : null;
  } catch {
    entry = null;
  }
  // Not JSON: Next.js's own lines, a Go panic, a migration's output. Shown as written.
  if (entry === null || typeof entry !== "object") {
    // Next.js colours its own lines. Those colours are kept; everything else odd is not.
    const shown = name === "web" ? text.replace(/[\u0000-\u0008\u000b-\u001a\u001c-\u001f\u007f-\u009f]/g, "?") : clean(text);
    return `${label} ${shown.replace(/^\s+/, "")}`;
  }

  const { time, level = "INFO", msg = "", ...rest } = entry;
  if (level === "DEBUG" || NOISE.some((pattern) => pattern.test(msg))) return null;

  if (msg === "request" && rest.method && rest.path) {
    if (QUIET_PATHS.has(rest.path)) return null;
    const status = Number(rest.status);
    return `${label} ${clean(rest.method)} ${clean(rest.path)} ${paint(statusColor(status), status)} in ${clean(rest.ms)}ms`;
  }

  // One firm works on a development machine, so its id says nothing. Other long ids are cut to
  // their first eight characters, which is enough to find the full one in the file.
  const details = Object.entries(rest)
    .filter(([key]) => key !== "firm_id")
    .map(([key, value]) => {
      const shown = clean(typeof value === "object" ? JSON.stringify(value) : value);
      return `${key}=${UUID.test(shown) ? shown.slice(0, 8) : shown}`;
    })
    .join(" ");
  const mark = level === "ERROR" ? `${paint(31, "ERROR")} ` : level === "WARN" ? `${paint(33, "WARN")} ` : "";
  const clock = typeof time === "string" && time.length >= 19 ? paint(90, time.slice(11, 19)) : "";
  return [label, clock, `${mark}${clean(msg)}`, details && paint(90, details)].filter(Boolean).join(" ");
}

function check() {
  const plain = (name, line) => format(name, line)?.replace(/\x1b\[\d+m/g, "") ?? null;
  const cases = [
    ["api", '{"time":"2026-12-25T03:57:16.95+05:00","level":"INFO","msg":"request","method":"GET","path":"/v1/me","status":200,"ms":4}', "api     GET /v1/me 200 in 4ms"],
    ["api", '{"level":"INFO","msg":"request","method":"GET","path":"/readyz","status":200,"ms":1}', null],
    ["worker", '{"time":"2026-12-25T03:47:46.45+05:00","level":"INFO","msg":"producer: Producer job counts","num_completed_jobs":2}', null],
    ["worker", '{"time":"2026-12-25T03:47:41.45+05:00","level":"INFO","msg":"worker started"}', "worker  03:47:41 worker started"],
    ["worker", '{"time":"2026-12-25T03:50:00.00+05:00","level":"WARN","msg":"job put off","kind":"email_reply","seconds":30}', "worker  03:50:00 WARN job put off kind=email_reply seconds=30"],
    ["worker", '{"time":"2026-12-25T03:51:00.00+05:00","level":"ERROR","msg":"job failed","error":"gmail: 500"}', "worker  03:51:00 ERROR job failed error=gmail: 500"],
    ["web", " GET /dashboard/settings 200 in 278ms", "web     GET /dashboard/settings 200 in 278ms"],
    ["api", "panic: runtime error", "api     panic: runtime error"],
    // A line cannot clear the screen or recolour the terminal.
    ["api", '{"level":"INFO","msg":"odd \\u001b[2J text"}', "api     odd ?[2J text"],
    ["worker", '{"time":"2026-12-28T19:46:35.00+05:00","level":"INFO","msg":"follow-up looked at","firm_id":"2615e29d-2843-40b7-9d27-497aacf362fc","group_id":"581e034c-4b4f-421f-a824-bc92217d990c","reminders":0}', "worker  19:46:35 follow-up looked at group_id=581e034c reminders=0"],
    ["worker", "", null],
  ];
  let failed = 0;
  for (const [name, line, want] of cases) {
    const got = plain(name, line);
    if (got !== want) {
      failed++;
      console.error(`wrong: ${JSON.stringify(line)}\n  got  ${JSON.stringify(got)}\n  want ${JSON.stringify(want)}`);
    }
  }
  console.log(failed === 0 ? `the log view formats ${cases.length} sample lines as expected` : `${failed} of ${cases.length} lines came out wrong`);
  process.exit(failed === 0 ? 0 : 1);
}

function follow(names) {
  const folder = join(dirname(fileURLToPath(import.meta.url)), "..", ".dev");
  // Each program writes two files: what it says and what it complains about.
  const files = names.flatMap((name) => ["log", "err"].map((kind) => ({ name, path: join(folder, `${name}.${kind}`), at: 0, rest: "" })));
  if (!files.some((file) => existsSync(file.path))) {
    console.error("Nothing has been started yet. Run: scripts/dev up");
    process.exit(1);
  }
  // Start with the last few lines of each, so the view is not empty.
  for (const file of files) {
    if (existsSync(file.path)) file.at = Math.max(0, statSync(file.path).size - 2000);
  }
  let first = true;
  const read = () => {
    for (const file of files) {
      if (!existsSync(file.path)) continue;
      const size = statSync(file.path).size;
      if (size < file.at) file.at = 0; // the program was started again, and its file with it
      if (size === file.at) continue;
      const buffer = Buffer.alloc(size - file.at);
      const handle = openSync(file.path, "r");
      readSync(handle, buffer, 0, buffer.length, file.at);
      closeSync(handle);
      const cutInALine = first && file.at > 0;
      file.at = size;
      const lines = (file.rest + buffer.toString("utf8")).split("\n");
      file.rest = lines.pop();
      if (cutInALine) lines.shift();
      for (const line of lines) {
        const shown = format(file.name, line);
        if (shown !== null) console.log(shown);
      }
    }
    first = false;
  };
  console.log(paint(90, `Following ${names.join(", ")}. Ctrl+C ends this view; the programs keep running.`));
  read();
  // ponytail: looks at the files four times a second. fs.watch misses changes on some
  // Windows drives, and three small files cost nothing to look at.
  setInterval(read, 250);
}

const args = process.argv.slice(2);
if (args.includes("--check")) check();
else {
  const names = args.filter((name) => name in NAMES);
  if (names.length !== args.length) {
    console.error("usage: scripts/dev logs [api|worker|web]...");
    process.exit(2);
  }
  follow(names.length > 0 ? names : Object.keys(NAMES));
}
