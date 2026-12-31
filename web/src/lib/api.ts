// biome-ignore lint/correctness/noUndeclaredDependencies: Next.js provides this module itself.
import "server-only";

import { refresh } from "next/cache";
import { cookies, headers as requestHeaders } from "next/headers";
import { redirect } from "next/navigation";
import { connection } from "next/server";

import { z } from "zod";

import { confirmPath, PATH_HEADER, SESSION_COOKIE, signInPath } from "./session";

// Every request to the Go API goes through this file, and it only runs on the server.
// The API's endpoints, bodies and error shape are listed in `backend/internal/api/routes.go`.

const UNREACHABLE = "The server could not be reached. Try again in a moment.";
const NO_ANSWER = "The server took too long to answer. Check whether the change was made before you try again.";
const UNEXPECTED = "The server gave an answer that could not be read. Try again in a moment.";

const errorBodySchema = z.object({
  error: z.object({
    code: z.string(),
    message: z.string().min(1),
    fields: z.record(z.string(), z.string()).optional(),
  }),
});

/**
 * A request the API refused or never answered. `message` is written for the person using the app.
 * `status` is 0 when there was no answer at all.
 */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly fields: Record<string, string>;

  constructor(status: number, code: string, message: string, fields: Record<string, string> = {}, cause?: string) {
    // The cause is for the server log. It must never hold the API's address or a value from an answer.
    super(message, { cause });
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.fields = fields;
  }
}

/** What a Server Action tells the browser. An ApiError cannot cross over, so its useful parts are copied. */
export type ActionResult = { ok: true } | { ok: false; code: string; message: string; fields: Record<string, string> };

type ActionMethod = "POST" | "PUT" | "DELETE";

async function request(method: "GET" | ActionMethod, path: string, body?: unknown): Promise<Response> {
  // An id of ".." would climb out of its endpoint, because URLs are normalised before they are sent.
  if (path.split("/").some((part) => part === "." || part === "..")) {
    throw new ApiError(404, "not_found", "This record does not exist.");
  }

  const headers = new Headers({ Accept: "application/json" });
  // A form carries files. `fetch` writes its type itself, and the API takes a form only with this header.
  const form = body instanceof FormData;
  if (form) headers.set("X-Lexora-Files", "1");
  else if (body !== undefined) headers.set("Content-Type", "application/json");
  // SIGN-IN: the session of the current request is added here, and nowhere else.
  const token = (await cookies()).get(SESSION_COOKIE)?.value;
  // The API gives out base64url. A damaged cookie counts as none: as a header it could throw, on the way in too.
  if (token && /^[\w-]+$/.test(token)) headers.set("Authorization", `Bearer ${token}`);

  let response: Response;
  try {
    response = await fetch(`${process.env.LUXORA_API_URL || "http://localhost:8080"}${path}`, {
      method,
      headers,
      body: form ? body : JSON.stringify(body), // of undefined it makes undefined: no body
      cache: "no-store",
      signal: AbortSignal.timeout(method === "GET" ? 10_000 : 30_000),
    });
  } catch (error) {
    if (error instanceof Error && error.name === "TimeoutError") {
      throw new ApiError(0, "no_answer", method === "GET" ? UNREACHABLE : NO_ANSWER);
    }
    throw new ApiError(0, "unreachable", UNREACHABLE);
  }

  if (response.ok) return response;

  const answer = errorBodySchema.safeParse(await response.json().catch(() => null));
  if (!answer.success) throw new ApiError(response.status, "unexpected_answer", UNEXPECTED);
  const { code, message, fields } = answer.data.error;
  throw new ApiError(response.status, code, message, fields);
}

/** GETs a path and checks the answer against a schema. Keys the schema does not know are dropped. */
export async function apiGet<T>(path: string, schema: z.ZodType<T>): Promise<T> {
  // Wait for a real visitor: `next build` must not call the API.
  await connection();

  let response: Response;
  try {
    response = await request("GET", path);
  } catch (error) {
    if (error instanceof ApiError && error.code === "administrators_only") redirect("/unauthorized");
    if (error instanceof ApiError && error.code === "confirm_firm") {
      redirect(confirmPath((await requestHeaders()).get(PATH_HEADER)));
    }
    // The session is over, or was ended by someone else.
    if (error instanceof ApiError && error.code === "not_signed_in") {
      redirect(signInPath((await requestHeaders()).get(PATH_HEADER)));
    }
    throw error;
  }

  return parse(response, schema);
}

async function parse<T>(response: Response, schema: z.ZodType<T>): Promise<T> {
  const answer = schema.safeParse(await response.json().catch(() => null));
  if (!answer.success) {
    throw new ApiError(response.status, "unexpected_answer", UNEXPECTED, {}, z.prettifyError(answer.error));
  }
  return answer.data;
}

/** POSTs one of the few requests that are answered with JSON. Throws an ApiError when the API refuses it. */
export async function apiAsk<T>(path: string, body: unknown, schema: z.ZodType<T>): Promise<T> {
  return parse(await request("POST", path, body), schema);
}

/** Sends an action. Throws an ApiError when the API refuses it. */
export async function apiSend(method: ActionMethod, path: string, body?: unknown): Promise<void> {
  await request(method, path, body);
}

/**
 * Sends an action from a Server Action, refreshes the screen, and reports how it went.
 * This is not a Server Action itself: the browser may only trigger the paths that the screens name.
 */
export async function runAction(method: ActionMethod, path: string, body?: unknown): Promise<ActionResult> {
  try {
    await apiSend(method, path, body);
  } catch (error) {
    if (!(error instanceof ApiError)) throw error;
    // The record is gone or was changed by someone else, so what the screen shows is out of date.
    if (error.status === 404 || error.status === 409) refresh();
    return { ok: false, code: error.code, message: error.message, fields: error.fields };
  }
  refresh();
  return { ok: true };
}
