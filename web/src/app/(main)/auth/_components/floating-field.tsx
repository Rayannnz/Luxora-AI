import type { ComponentProps, ReactNode } from "react";

import { cn } from "cn";

import { Input } from "@/components/ui/input";

/**
 * A field of the Figma sign-in design. Its label rests inside the field, and sits on the border while the field
 * is in use or filled. The blank placeholder is what lets CSS tell an empty field from a filled one.
 */
export function FloatingField({
  label,
  id,
  className,
  children,
  ...props
}: ComponentProps<typeof Input> & { label: string; id: string; children?: ReactNode }) {
  return (
    <div className="relative">
      <Input
        id={id}
        placeholder=" "
        className={cn(
          "peer bg-background focus-visible:border-primary focus-visible:ring-primary dark:bg-background h-[59px] px-4 text-lg focus-visible:ring-[0.5px] md:text-lg",
          className,
        )}
        {...props}
      />
      <label
        htmlFor={id}
        className="bg-background text-muted-foreground peer-focus:text-primary pointer-events-none absolute top-1/2 left-3 -translate-y-1/2 px-1 text-lg transition-all peer-focus:top-0 peer-focus:text-sm peer-focus:font-medium peer-[:not(:placeholder-shown)]:top-0 peer-[:not(:placeholder-shown)]:text-sm peer-[:not(:placeholder-shown)]:font-medium"
      >
        {label}
      </label>
      {children}
    </div>
  );
}
