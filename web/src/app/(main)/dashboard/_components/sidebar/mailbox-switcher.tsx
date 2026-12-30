"use client";

import { use, useTransition } from "react";

import Link from "next/link";

import { ChevronsUpDown, Inbox, Settings2 } from "lucide-react";

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { SidebarMenu, SidebarMenuButton, SidebarMenuItem, useSidebar } from "@/components/ui/sidebar";

import type { Mailbox } from "../mailbox";
import { selectMailbox } from "../mailbox-actions";
import type { Me } from "../me";

const STATES: Record<Mailbox["status"], string> = {
  connected: "Connected",
  needs_reconnecting: "Needs reconnecting",
  not_connected: "Not connected",
};

/** The address of a mailbox, or its state while it has none. */
const subtitle = (mailbox: Mailbox) => mailbox.account ?? STATES[mailbox.status];

/**
 * Chooses the mailbox whose follow-ups and review items the Work screens show. A firm with one
 * mailbox has nothing to choose, and sees no switcher.
 */
export function MailboxSwitcher({
  mailboxes,
  active,
  me,
}: {
  readonly mailboxes: Promise<Mailbox[]>;
  readonly active: Promise<string | null>;
  readonly me: Promise<Me | null>;
}) {
  const list = use(mailboxes);
  const activeId = use(active);
  const isAdministrator = use(me)?.role === "administrator";
  const { isMobile } = useSidebar();
  const [pending, startTransition] = useTransition();

  if (list.length < 2) return null;
  const current = list.find((mailbox) => mailbox.id === activeId);

  return (
    <SidebarMenu>
      <SidebarMenuItem>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <SidebarMenuButton
              size="lg"
              aria-label={`Mailbox: ${current?.name ?? "All mailboxes"}`}
              aria-busy={pending}
              className="bg-card data-[state=open]:bg-sidebar-accent data-[state=open]:text-sidebar-accent-foreground border shadow-xs"
            >
              <div className="bg-sidebar-primary text-sidebar-primary-foreground flex aspect-square size-8 items-center justify-center rounded-lg">
                <Inbox className="size-4" aria-hidden="true" />
              </div>
              <div className="grid flex-1 text-left text-sm leading-tight">
                <span className="truncate font-medium">{current?.name ?? "All mailboxes"}</span>
                <span className="text-muted-foreground truncate text-xs">
                  {current ? subtitle(current) : `${list.length} mailboxes`}
                </span>
              </div>
              <ChevronsUpDown className="ml-auto size-4" aria-hidden="true" />
            </SidebarMenuButton>
          </DropdownMenuTrigger>
          <DropdownMenuContent
            className="w-(--radix-dropdown-menu-trigger-width) min-w-60 rounded-lg"
            side={isMobile ? "bottom" : "right"}
            align="start"
            sideOffset={4}
          >
            <DropdownMenuLabel className="text-muted-foreground text-xs">
              Show the daily report and the review queue of
            </DropdownMenuLabel>
            <DropdownMenuRadioGroup
              value={current?.id ?? ""}
              onValueChange={(id) => startTransition(() => selectMailbox(id))}
            >
              <DropdownMenuRadioItem value="">All mailboxes</DropdownMenuRadioItem>
              {list.map((mailbox) => (
                <DropdownMenuRadioItem key={mailbox.id} value={mailbox.id}>
                  <div className="grid min-w-0 leading-tight">
                    <span className="truncate">{mailbox.name}</span>
                    <span className="text-muted-foreground truncate text-xs">{subtitle(mailbox)}</span>
                  </div>
                </DropdownMenuRadioItem>
              ))}
            </DropdownMenuRadioGroup>
            {isAdministrator && (
              <>
                <DropdownMenuSeparator />
                <DropdownMenuItem asChild>
                  <Link prefetch={false} href="/dashboard/connections">
                    <Settings2 aria-hidden="true" />
                    Manage mailboxes
                  </Link>
                </DropdownMenuItem>
              </>
            )}
          </DropdownMenuContent>
        </DropdownMenu>
      </SidebarMenuItem>
    </SidebarMenu>
  );
}
