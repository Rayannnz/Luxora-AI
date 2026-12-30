import type { ReactNode } from "react";

import Image from "next/image";

import { AppLogo } from "@/components/app-logo";
import { APP_CONFIG } from "@/config/app-config";

import picture from "./sign-in-picture.jpg";

/** The size of the design's buttons, for the pages that stand in this shell. */
export const AUTH_BUTTON = "h-[54px] w-full text-lg font-semibold tracking-[-0.01em]";

/** The two columns of the Figma sign-in design: the way in on the left, its picture on the right. */
export function AuthShell({ children }: { children: ReactNode }) {
  return (
    <main className="bg-background grid min-h-dvh lg:grid-cols-[591fr_849fr]">
      <div className="flex flex-col p-8">
        <div className="flex items-center gap-3">
          <AppLogo className="size-8" />
          <span className="text-2xl font-semibold tracking-[-0.04em]">{APP_CONFIG.name}</span>
        </div>
        <div className="mx-auto flex w-full max-w-[399px] flex-1 flex-col justify-center gap-8 py-8">{children}</div>
      </div>
      <div className="relative hidden lg:block">
        <div className="absolute inset-3 overflow-hidden rounded-3xl">
          <Image src={picture} alt="" fill preload sizes="59vw" className="object-cover" />
        </div>
      </div>
    </main>
  );
}

/** The page's one heading and the line under it. */
export function AuthHeading({ title, children }: { title: ReactNode; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-3">
      <h1 className="text-[40px] leading-[1.1] font-bold tracking-[-0.04em] wrap-anywhere">{title}</h1>
      <p className="text-muted-foreground text-lg leading-normal wrap-anywhere">{children}</p>
    </div>
  );
}
