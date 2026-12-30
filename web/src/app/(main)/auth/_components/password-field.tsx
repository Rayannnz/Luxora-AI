"use client";

import { useState } from "react";

import { Eye, EyeOff } from "lucide-react";

import { FloatingField } from "./floating-field";

/** The password field of the sign-in page, with the design's eye to show what was typed. */
export function PasswordField() {
  const [shown, setShown] = useState(false);
  const Icon = shown ? Eye : EyeOff;

  return (
    <FloatingField
      id="password"
      name="password"
      label="Password"
      type={shown ? "text" : "password"}
      autoComplete="current-password"
      required
      className="pr-13"
    >
      <button
        type="button"
        onClick={() => setShown(!shown)}
        aria-label={shown ? "Hide the password" : "Show the password"}
        className="text-muted-foreground hover:text-foreground focus-visible:ring-ring/50 absolute top-1/2 right-4 -translate-y-1/2 rounded-sm outline-none focus-visible:ring-3"
      >
        <Icon className="size-6" aria-hidden="true" />
      </button>
    </FloatingField>
  );
}
