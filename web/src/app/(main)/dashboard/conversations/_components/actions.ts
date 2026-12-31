"use server";

import { type ActionResult, runAction } from "@/lib/api";

import { type NewThreadValues, newThreadFormSchema } from "./new-thread-form";

const DECISIONS = ["reviewed", "keep_separate", "reopen"];

/** What a person decided about all conversations of a matter: reviewed, separate on purpose, or open again. */
export async function decideConversations(matterId: string, action: "reviewed" | "keep_separate" | "reopen") {
  // A browser sent this.
  if (!DECISIONS.includes(action)) return refused();
  return runAction("POST", `/v1/conversations/${encodeURIComponent(matterId)}/decision`, { action });
}

/**
 * Takes conversations off the matter for good: a person says that they are not this matter's. A matter that then has
 * fewer than two has no page any more: its page leads back to the list.
 */
export async function takeOffMatter(matterId: string, conversations: string[]): Promise<ActionResult> {
  if (!Array.isArray(conversations) || conversations.some((id) => typeof id !== "string")) return refused();
  return runAction("POST", `/v1/conversations/${encodeURIComponent(matterId)}/decision`, {
    action: "not_related",
    conversations,
  });
}

/** Has the firm's AI write what these conversations of the matter say. The answer comes later, on the page. */
export async function askForContext(matterId: string, conversations: string[]): Promise<ActionResult> {
  if (!Array.isArray(conversations) || conversations.some((id) => typeof id !== "string")) return refused();
  return runAction("POST", `/v1/conversations/${encodeURIComponent(matterId)}/context`, { conversations });
}

/**
 * Asks for one new conversation with people of the chosen conversations. The system creates its email as a draft
 * in Gmail and sends nothing: a person sends the draft from Gmail. `files` holds the files to attach, under "files".
 */
export async function startNewThread(
  matterId: string,
  conversations: string[],
  values: NewThreadValues,
  files?: FormData,
): Promise<ActionResult> {
  // A browser sent these.
  const parsed = newThreadFormSchema.safeParse(values);
  if (!parsed.success || !Array.isArray(conversations) || conversations.some((id) => typeof id !== "string")) {
    return refused();
  }
  const request = { conversations, cc: [], ...parsed.data };
  const attached = files instanceof FormData ? files.getAll("files").filter((file) => file instanceof File) : [];
  const form = new FormData();
  form.append("request", JSON.stringify(request));
  for (const file of attached) form.append("files", file);
  return runAction(
    "POST",
    `/v1/conversations/${encodeURIComponent(matterId)}/new-thread`,
    attached.length > 0 ? form : request,
  );
}

const refused = (): ActionResult => ({
  ok: false,
  code: "invalid",
  message: "Some fields need to be corrected.",
  fields: {},
});
