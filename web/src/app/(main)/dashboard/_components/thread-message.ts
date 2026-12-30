import { z } from "zod";

import { sentBySchema } from "./sent-by";
import { timestampSchema } from "./shared-schemas";

/** One email of a conversation, as the API reads it from Gmail for a screen. */
export const threadMessageSchema = z.object({
  id: z.string(),
  from: z.string(),
  to: z.string(),
  /** Who got a copy. Empty when nobody did. */
  cc: z.string(),
  sentAt: timestampSchema,
  /** Email text is untrusted input. It is only ever shown as plain text. */
  body: z.string(),
  fromFirm: z.boolean(),
  /** The address of the firm's mailbox the message was read from. */
  mailbox: z.string(),
  /** Null for mail that arrived: only the firm's own sent mail has a proven sender. */
  sentBy: sentBySchema.nullable(),
});

export type ThreadMessage = z.infer<typeof threadMessageSchema>;
