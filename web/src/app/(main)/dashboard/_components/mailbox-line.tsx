import { activeMailbox, getMailboxes, type Mailbox } from "./mailbox";
import { getMe } from "./me";

/**
 * Says under a screen's heading whose work it shows: one mailbox, or all of them. A firm with one
 * mailbox has no such line. A staff member whom an administrator limited to chosen mailboxes is
 * told so: the screen holds less than the firm's work.
 */
export async function MailboxLine() {
  const [mailbox, mailboxes, me] = await Promise.all([activeMailbox(), getMailboxes(), getMe()]);

  let line = "";
  if (mailbox) {
    line = `Mailbox: ${mailbox.name}`;
  } else if (!me.allMailboxes && mailboxes.length === 0) {
    line = "No mailbox has been chosen for you yet, so there is no work to show. Ask an administrator of your firm.";
  } else if (mailboxes.length > 1) {
    line = me.allMailboxes ? "All mailboxes" : "All your mailboxes";
  }

  return line ? <p className="text-sm font-medium">{line}</p> : null;
}

/** The names of the firm's mailboxes by id, for a screen that shows every mailbox and names each line's. */
export const mailboxNames = (mailbox: Mailbox | null, mailboxes: Mailbox[]): Record<string, string> | undefined =>
  !mailbox && mailboxes.length > 1 ? Object.fromEntries(mailboxes.map(({ id, name }) => [id, name])) : undefined;
