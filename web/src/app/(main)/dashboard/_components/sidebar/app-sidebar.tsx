"use client";

import { type MouseEvent, Suspense, use } from "react";

import Link from "next/link";

import { useShallow } from "zustand/react/shallow";

import { AppLogo } from "@/components/app-logo";
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  useSidebar,
} from "@/components/ui/sidebar";
import { Skeleton } from "@/components/ui/skeleton";
import { APP_CONFIG } from "@/config/app-config";
import { visibleItems } from "@/navigation/sidebar/sidebar-items";
import { usePreferencesStore } from "@/stores/preferences/preferences-provider";

import type { Mailbox } from "../mailbox";
import type { Me } from "../me";
import { MailboxSwitcher } from "./mailbox-switcher";
import { NavMain } from "./nav-main";
import { NavUser } from "./nav-user";

function RoleNav({ me }: { me: Promise<Me | null> }) {
  return <NavMain items={visibleItems(use(me)?.role)} />;
}

export function AppSidebar({
  me,
  mailboxes,
  mailbox,
  ...props
}: React.ComponentProps<typeof Sidebar> & {
  me: Promise<Me | null>;
  mailboxes: Promise<Mailbox[]>;
  /** The id of the mailbox chosen in the switcher, or null for all mailboxes. */
  mailbox: Promise<string | null>;
}) {
  const { sidebarVariant, sidebarCollapsible, isSynced } = usePreferencesStore(
    useShallow((s) => ({
      sidebarVariant: s.values.sidebar_variant,
      sidebarCollapsible: s.values.sidebar_collapsible,
      isSynced: s.isSynced,
    })),
  );

  // On a phone the menu lies over the page: it closes when one of its links is followed.
  const { setOpenMobile } = useSidebar();
  const closeOnLink = ({ target }: MouseEvent) => {
    if (target instanceof Element && target.closest("a")) setOpenMobile(false);
  };

  const variant = isSynced ? sidebarVariant : props.variant;
  const collapsible = isSynced ? sidebarCollapsible : props.collapsible;

  return (
    <Sidebar {...props} variant={variant} collapsible={collapsible}>
      <SidebarHeader onClick={closeOnLink}>
        <SidebarMenu>
          <SidebarMenuItem>
            <SidebarMenuButton asChild>
              <Link prefetch={false} href="/dashboard">
                <AppLogo />
                <span className="text-base font-semibold">{APP_CONFIG.name}</span>
              </Link>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
        <Suspense fallback={null}>
          <MailboxSwitcher mailboxes={mailboxes} active={mailbox} me={me} />
        </Suspense>
      </SidebarHeader>
      <SidebarContent onClick={closeOnLink}>
        <Suspense fallback={<NavMain items={visibleItems(undefined)} />}>
          <RoleNav me={me} />
        </Suspense>
      </SidebarContent>
      <SidebarFooter className="border-sidebar-border border-t">
        <Suspense fallback={<Skeleton className="h-12 w-full" />}>
          <NavUser me={me} />
        </Suspense>
      </SidebarFooter>
    </Sidebar>
  );
}
