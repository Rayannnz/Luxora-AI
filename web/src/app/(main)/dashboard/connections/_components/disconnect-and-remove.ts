import type { ActionResult } from "@/lib/api";

import { disconnect, removeMailbox } from "./actions";

/**
 * "Disconnect and delete data": the two existing actions, one after the other, and nothing of its own. It is not
 * a Server Action itself, because each of those reaches one endpoint and no more.
 *
 * A disconnect that is refused deletes nothing. A delete that is refused leaves the mailbox disconnected, with
 * its data and its Delete button, and the person is told exactly that.
 */
export async function disconnectAndRemove(id: string): Promise<ActionResult> {
  const disconnected = await disconnect(id);
  if (!disconnected.ok) return disconnected;
  const removed = await removeMailbox(id);
  if (removed.ok) return removed;
  return {
    ...removed,
    code: "disconnected_not_deleted",
    message: `The mailbox was disconnected, but it was not deleted and its data is kept. ${removed.message} You can delete it with the Delete button on its card.`,
  };
}
