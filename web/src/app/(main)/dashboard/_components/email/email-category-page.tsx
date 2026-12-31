import { AutoRefresh } from "../../daily-report/_components/auto-refresh";
import { activeMailbox } from "../mailbox";
import { MailboxLine } from "../mailbox-line";
import { alertRows, PRINT_HEADINGS, printRow } from "./alert-cells";
import { AlertsTable } from "./alerts-table";
import { alertsOf, type CategoryKey, categoryOf } from "./categories";
import { MailboxProblems, WatchLine } from "./category-parts";
import { ContactButtons } from "./contact-list";
import { getContacts, getEmailAlerts } from "./data";
import { DesktopAlerts } from "./desktop-alerts";
import { PrintButton } from "./print-button";

/** How often an email screen reads its list again. Gmail itself is asked about once a minute. */
export const EMAIL_REFRESH_MS = 15_000;

/** The screen of one of the four email lists: every email on it, and for a list of contacts, the list itself. */
export async function EmailCategoryPage({ categoryKey }: { categoryKey: CategoryKey }) {
  const category = categoryOf(categoryKey);
  const mailbox = await activeMailbox();
  const [answer, contacts] = await Promise.all([
    getEmailAlerts(mailbox),
    categoryKey === "staff" ? null : getContacts(categoryKey),
  ]);
  const rows = alertsOf(categoryKey, alertRows(answer.alerts, answer.mailboxes, answer.responseMinutes));

  return (
    <div className="flex flex-1 flex-col gap-4 md:gap-6">
      <div className="flex flex-col gap-3 xl:flex-row xl:items-start xl:justify-between">
        <div className="min-w-0 space-y-1">
          <h1 className="text-3xl font-semibold tracking-tight">{category.title}</h1>
          <MailboxLine />
          <p className="text-sm">{category.describe(answer.responseMinutes)}</p>
          <WatchLine answer={answer} />
        </div>
        <div className="flex shrink-0 flex-col gap-2 xl:items-end">
          <div className="flex flex-wrap items-center gap-2">
            <DesktopAlerts
              alerts={rows.map((alert) => ({
                id: alert.id,
                title: `${category.title}: unread and unanswered in ${alert.mailbox}`,
                body: `${alert.fromName || alert.fromEmail}: ${alert.subject || "Untitled email"}`,
              }))}
            />
            <PrintButton
              title={`${category.title}: unread and unanswered`}
              headings={PRINT_HEADINGS}
              rows={rows.map(printRow)}
            />
          </div>
          {/* The list of contacts stands under the two small buttons: the emails keep the page. */}
          {categoryKey !== "staff" && contacts && <ContactButtons kind={categoryKey} list={contacts} />}
        </div>
      </div>
      <AutoRefresh ms={EMAIL_REFRESH_MS} />
      <MailboxProblems mailboxes={answer.mailboxes} />
      <AlertsTable alerts={rows} byMailbox={categoryKey === "staff"} emptyMessage={category.empty} />
    </div>
  );
}
