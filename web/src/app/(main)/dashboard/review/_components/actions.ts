"use server";

import { runAction } from "@/lib/api";

/** The decisions of `POST /v1/review-items/{id}/decision`. The API refuses one that does not fit the item's kind. */
export type Decision =
  | { action: "approve"; draft?: string }
  | { action: "reject" | "no_match" | "reviewed" }
  | { action: "match"; candidateId: string };

/**
 * What the person had on the screen goes with the decision. `seenMessageId` is the newest message of the conversation:
 * a message that arrived after it must be read before an answer goes out. `sends` is whether the screen said that
 * approving sends the email (the item's `approvalSends`): the API refuses an approval when the firm's setting has
 * changed since, so nobody sends an email they were not asked about.
 */
export async function decide(id: string, decision: Decision, seenMessageId?: string, sends?: boolean) {
  return runAction("POST", `/v1/review-items/${encodeURIComponent(id)}/decision`, {
    ...decision,
    seenMessageId,
    sends: decision.action === "approve" && sends === true ? true : undefined,
  });
}
