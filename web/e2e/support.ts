import { test as base, expect, type Locator, type Page } from "@playwright/test";

import { execFileSync } from "node:child_process";
import { resolve } from "node:path";

export { expect };

/**
 * Makes a page wait, whenever it opens an address, until React has taken over every control the server sent. A test is
 * faster than a person: what it types or presses before that moment is lost. React marks each element it has taken
 * over with a property of its own ("__reactProps$..."), and there is no public sign.
 */
export function patient(page: Page): Page {
  const settle = () =>
    page.waitForFunction(() =>
      [...document.querySelectorAll("button, input, select, textarea")].every((control) =>
        Object.keys(control).some((key) => key.startsWith("__reactProps$")),
      ),
    );
  const [goto, reload] = [page.goto.bind(page), page.reload.bind(page)];
  page.goto = async (...args) => {
    const answer = await goto(...args);
    await settle();
    return answer;
  };
  page.reload = async (...args) => {
    const answer = await reload(...args);
    await settle();
    return answer;
  };
  return page;
}

/**
 * Every test fails when the browser's console showed an error that the test did not expect. The browser runs in
 * another timezone than the firm, as the owner's machine does: the screens must print New York time all the same.
 */
export const test = base.extend<{ consoleErrors: string[] }>({
  timezoneId: "Asia/Karachi",
  page: async ({ page }, use) => use(patient(page)),
  consoleErrors: [
    async ({ context }, use) => {
      const errors: string[] = [];
      context.on("console", (message) => {
        if (message.type() === "error") errors.push(message.text());
      });
      context.on("weberror", (error) => errors.push(String(error.error())));
      await use(errors);
      expect(errors, "errors in the browser's console").toEqual([]);
    },
    { auto: true },
  ],
});

export const SCREENS = [
  ["Dashboard", "/dashboard/overview"],
  ["Matters", "/dashboard/matters"],
  ["Email Replies", "/dashboard/email-replies"],
  ["Tasks", "/dashboard/tasks"],
  ["Bank Closing Status", "/dashboard/bank-closing"],
  ["Staff Responders", "/dashboard/staff-responders"],
  ["Priority Contacts", "/dashboard/priority-contacts"],
  ["VIP Clients", "/dashboard/vip-clients"],
  ["New Client Leads", "/dashboard/new-client-leads"],
  ["Daily report", "/dashboard/daily-report"],
  ["Review", "/dashboard/review"],
  ["Conversations", "/dashboard/conversations"],
  ["Connections", "/dashboard/connections"],
  ["Settings", "/dashboard/settings"],
  ["Users", "/dashboard/users"],
  ["Audit log", "/dashboard/audit-log"],
  ["Failed jobs", "/dashboard/failed-jobs"],
] as const;

const REPOSITORY = resolve(__dirname, "../..");

/**
 * Whether the page is wider than the window, and what of it is out of reach: text or a control that ends beyond the
 * right edge and is in no box that scrolls. The page's column cuts off what is too wide, so its width alone says little.
 */
export const outOfReach = (page: Page): Promise<string[]> =>
  page.evaluate(() => {
    const scrolls = (element: Element | null): boolean =>
      element !== null &&
      (["auto", "scroll"].includes(getComputedStyle(element).overflowX) || scrolls(element.parentElement));
    const root = document.documentElement;
    const beyond = [...document.querySelectorAll("main *")].filter((element) => {
      const { width, height, right } = element.getBoundingClientRect();
      // Two pixels: what only a screen reader reads is one pixel big.
      return width > 2 && height > 2 && right > innerWidth + 1 && element.checkVisibility() && !scrolls(element);
    });
    return [
      ...(root.scrollWidth > root.clientWidth ? [`the page is ${root.scrollWidth} pixels wide`] : []),
      ...beyond.map((element) => `${element.tagName}: ${element.textContent?.trim().slice(0, 60)}`),
    ];
  });

/** Asks the stand-ins of the throwaway copy, in the way deploy/README.md shows. A body makes it a POST. */
export function standins(path: string, body?: string): string {
  const post = body === undefined ? [] : [`--post-data=${body}`];
  return execFileSync(
    "docker",
    // biome-ignore format: one command
    ["compose", "-p", "luxora-uitest", "exec", "-T", "standins", "wget", "-qO-", "--header", "Authorization: Bearer test",
      ...post, `http://127.0.0.1:8080${path}`],
    { cwd: REPOSITORY, encoding: "utf8" },
  );
}

/** Starts the worker of a copy that `e2e/stack idle` made. */
export function startWorker() {
  execFileSync("docker", ["start", "luxora-uitest-worker-1"]);
}

/** Stops the API of the throwaway copy, and starts it again: the web app stays up, as when a server is restarted. */
export function api(what: "stop" | "start") {
  execFileSync("docker", [what, "luxora-uitest-api-1"]);
}

export interface ClioTask {
  id: number;
  name: string;
  priority: string;
  status: string;
  due_at: string;
  description: string;
  matter: { id: number };
}

export function clioTasks(): ClioTask[] {
  return JSON.parse(standins("/api/v4/tasks.json?fields=id,name,priority,status,due_at,description,matter")).data;
}

/** The ids of the messages in the stand-in Gmail that a search finds. */
export function gmailMessages(search: string): { id: string; threadId: string }[] {
  return JSON.parse(standins(`/gmail/v1/users/me/messages?q=${encodeURIComponent(search)}`)).messages ?? [];
}

/** Today's date in the firm's timezone, moved by some days, as YYYY-MM-DD. */
export function firmDate(days = 0): string {
  const today = new Intl.DateTimeFormat("en-CA", { timeZone: "America/New_York" }).format(new Date());
  const date = new Date(`${today}T00:00:00Z`);
  date.setUTCDate(date.getUTCDate() + days);
  return date.toISOString().slice(0, 10);
}

/** A date as the screens print it: "Dec 24, 2026", or "Dec 24" without the year. */
export function printed(date: string, year = true): string {
  return new Intl.DateTimeFormat("en-US", {
    timeZone: "UTC",
    month: "short",
    day: "numeric",
    year: year ? "numeric" : undefined,
  }).format(new Date(date));
}

/** The message an action answers with in the corner of the screen. */
export const notice = (page: Page, text: string) =>
  page.getByRole("region", { name: /Notifications/ }).getByText(text, { exact: true });

/** The table that has this column. */
export const tableWith = (page: Page, column: string) =>
  page.getByRole("table").filter({ has: page.getByRole("columnheader", { name: column, exact: true }) });

/** The card that has this title, or this small heading. */
export const card = (page: Page, title: string) =>
  page.locator('[data-slot="card"]').filter({ has: page.getByText(title, { exact: true }) });

/** Finds the one line of the audit log about something, and returns it. */
export async function auditRow(page: Page, search: string): Promise<Locator> {
  await page.goto("/dashboard/audit-log");
  await page.getByRole("searchbox", { name: "Search the log…" }).fill(search);
  return page.getByRole("row").filter({ hasText: search });
}

/** Opens a screen again and again until what is expected is there. For work that the product does in the background. */
export async function eventually(page: Page, path: string, timeout: number, check: () => Promise<void>) {
  await expect(async () => {
    await page.goto(path);
    await check();
  }).toPass({ timeout, intervals: [2_000] });
}
