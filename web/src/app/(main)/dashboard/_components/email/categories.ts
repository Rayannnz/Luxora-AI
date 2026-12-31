// The four lists of the email dashboard: what each is called, where it lives and how it reads. No server
// code here, so Client Components can use it.
import type { Tone } from "../status-badges";

export type ContactKind = "priority" | "vip" | "lead";

/** "staff" is every waiting email in a mailbox of the firm. The other three go by who sent it. */
export type CategoryKey = "staff" | ContactKind;

export interface Category {
  key: CategoryKey;
  title: string;
  url: string;
  /** The colour that tells this list from the others. */
  tone: Tone;
  /** What the list holds, given the firm's response time in minutes. */
  describe: (minutes: number) => string;
  emptyTitle: string;
  empty: string;
}

export const CATEGORIES: Category[] = [
  {
    key: "staff",
    title: "Staff Responders",
    url: "/dashboard/staff-responders",
    tone: "info",
    describe: (minutes) => `Unread and unanswered emails in the firm's mailboxes after ${minutes} minutes.`,
    emptyTitle: "No current unanswered staff emails",
    empty: "No email is both unread and unanswered beyond the response window.",
  },
  {
    key: "priority",
    title: "Priority Contacts",
    url: "/dashboard/priority-contacts",
    tone: "warning",
    describe: (minutes) => `Unread priority-contact emails with no reply from the firm after ${minutes} minutes.`,
    emptyTitle: "No current priority-contact emails",
    empty: "No priority-contact email is both unread and unanswered beyond the response window.",
  },
  {
    key: "vip",
    title: "VIP Clients",
    url: "/dashboard/vip-clients",
    tone: "danger",
    describe: (minutes) => `Unread VIP emails with no reply from the firm after ${minutes} minutes.`,
    emptyTitle: "No current unanswered VIP emails",
    empty: "No VIP email is both unread and unanswered beyond the response window.",
  },
  {
    key: "lead",
    title: "New Client Leads",
    url: "/dashboard/new-client-leads",
    tone: "teal",
    describe: (minutes) => `Unread prospective-client inquiries with no reply from the firm after ${minutes} minutes.`,
    emptyTitle: "No current new-client leads",
    empty: "No new client lead is both unread and unanswered beyond the response window.",
  },
];

export const categoryOf = (key: CategoryKey): Category => {
  const found = CATEGORIES.find((category) => category.key === key);
  if (!found) throw new Error(`There is no email list "${key}".`);
  return found;
};

/**
 * The words of each list of contacts. A priority contact and a VIP client are taken from Clio (`fromClio` says so in
 * the window that adds one); a lead comes from an address that is typed in, such as the firm's website form.
 */
export const CONTACT_LISTS: Record<
  ContactKind,
  { title: string; one: string; add: string; about: string; fromClio?: string }
> = {
  priority: {
    title: "Priority contacts",
    one: "priority contact",
    add: "Add from Clio",
    about:
      "Every client in Clio that has an email address is on this list by itself. An email from one of these addresses is listed on this screen while it is unread and unanswered.",
    fromClio:
      "Clients are on the list already. Here you add another contact of Clio, such as a lender or an attorney. Only contacts with an email address in Clio are shown, and none that the list holds.",
  },
  vip: {
    title: "VIP clients",
    one: "VIP client",
    add: "Add from Clio",
    about:
      "Chosen by the firm from Clio's contacts. An email from one of these addresses is listed on this screen while it is unread and unanswered.",
    fromClio:
      "Choose who is a VIP client. Only contacts with an email address in Clio are shown, and none that the list holds.",
  },
  lead: {
    title: "Lead sources",
    one: "lead source",
    add: "Add lead source",
    about:
      "New client inquiries arrive from these addresses, such as the firm's website form. An email from one of them is listed on this screen while it is unread and unanswered.",
  },
};

/** The alerts of one list: all of them for the staff mailboxes, otherwise those whose sender is on the list. */
export const alertsOf = <T extends { kinds: ContactKind[] }>(key: CategoryKey, alerts: T[]): T[] =>
  key === "staff" ? alerts : alerts.filter((alert) => alert.kinds.includes(key));
