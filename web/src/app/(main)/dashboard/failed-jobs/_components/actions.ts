"use server";

import { runAction } from "@/lib/api";

export async function replayJob(id: string) {
  return runAction("POST", `/v1/failed-jobs/${encodeURIComponent(id)}/replay`);
}
