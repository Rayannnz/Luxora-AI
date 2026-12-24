import { z } from "zod";

/** Where to send the browser, and what the API must get back with the answer. */
export const authorizationSchema = z.object({ url: z.url({ protocol: /^https?$/ }), flow: z.string().min(1) });

/** A new session. */
export const sessionSchema = z.object({
  token: z.string().min(1),
  to: z.string(),
  maxAgeSeconds: z.number().int().positive(),
});
