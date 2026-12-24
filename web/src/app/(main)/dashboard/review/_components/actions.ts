"use server";

import { runAction } from "@/lib/api";

/** The decisions of `POST /v1/review-items/{id}/decision`. The API refuses one that does not fit the item's kind. */
export type Decision =
  | { action: "approve"; draft?: string }
  | { action: "reject" | "no_match" | "reviewed" }
  | { action: "match"; candidateId: string };

export async function decide(id: string, decision: Decision) {
  return runAction("POST", `/v1/review-items/${encodeURIComponent(id)}/decision`, decision);
}
