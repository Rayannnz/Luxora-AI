// What the Dashboard says about a list of waiting emails. No React here, so that these rules have tests of
// their own (queue.test.mjs). Which emails wait is the API's: nothing here decides that.
import { formatDateTime } from "@/lib/utils";

import { ageText } from "../../_components/email/age";

/** How many emails of a list the dashboard shows. The list's own screen has all of them. */
export const SHOWN = 8;

/** The email that has waited longest comes first: it is the one to answer first. */
export const longestFirst = <T extends { ageMinutes: number }>(rows: T[]): T[] =>
  rows.toSorted((a, b) => b.ageMinutes - a.ageMinutes);

/** Under a list's count: how long its oldest email has waited. */
export const waitNote = (rows: { ageMinutes: number }[]): string =>
  rows.length > 0 ? `Longest wait ${ageText(Math.max(...rows.map((row) => row.ageMinutes)))}` : "None waiting";

/** Under the rows: how they are ordered, and that the list has more than are shown. */
export const shownNote = (count: number): string => {
  if (count > SHOWN) return `The ${SHOWN} that have waited longest, of ${count}`;
  return count > 1 ? "Longest wait first" : "";
};

/** Under a mailbox: when Gmail was last asked about it, or that nobody asks. */
export const checkedNote = ({ connected, lastCheckedAt }: { connected: boolean; lastCheckedAt: string | null }) => {
  if (!connected) return "Not being checked";
  return lastCheckedAt
    ? `Checked ${formatDateTime(lastCheckedAt, undefined, { timeStyle: "medium" })}`
    : "No check has finished yet";
};

/** The line under a sender's subject: the mailbox, and the address when the row leads with a name. */
export const rowDetails = ({
  mailbox,
  fromName,
  fromEmail,
}: {
  mailbox: string;
  fromName: string;
  fromEmail: string;
}) => [mailbox, fromName && fromEmail].filter(Boolean).join(" · ");

/** The three figures of the strip above the list, with what each of them counts. */
export const mailFigures = ({
  totals,
  mailboxes,
  windowHours,
}: {
  totals: { mailboxes: number; received: number; unread: number };
  mailboxes: { connected: boolean }[];
  windowHours: number;
}): { label: string; figure: number; note: string }[] => {
  const down = mailboxes.filter((mailbox) => !mailbox.connected).length;
  return [
    {
      label: "Mailboxes attached",
      figure: totals.mailboxes,
      // A mailbox that is not read must not hide behind the number of those that are.
      note:
        down > 0
          ? `Connected and checked. ${down} more ${down === 1 ? "is" : "are"} not being checked.`
          : "Connected and checked.",
    },
    { label: "Total mails", figure: totals.received, note: `Received in the last ${windowHours} hours.` },
    { label: "Unread", figure: totals.unread, note: "Of them, not read yet in Gmail." },
  ];
};
