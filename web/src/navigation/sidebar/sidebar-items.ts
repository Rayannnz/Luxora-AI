import {
  Briefcase,
  ClipboardList,
  Gem,
  Inbox,
  Landmark,
  LayoutDashboard,
  ListTodo,
  type LucideIcon,
  MailCheck,
  MessagesSquare,
  Plug,
  Reply,
  RotateCcw,
  ScrollText,
  Settings,
  Star,
  UserPlus,
  Users,
} from "lucide-react";

export type NavBadge = "new" | "updated" | "soon";

export interface NavSubItem {
  id: string;
  title: string;
  url: string;
  icon?: LucideIcon;
  badge?: NavBadge;
  disabled?: boolean;
  newTab?: boolean;
}

interface NavItemBase {
  id: string;
  title: string;
  icon?: LucideIcon;
  badge?: NavBadge;
  disabled?: boolean;
  newTab?: boolean;
}

export interface NavMainLinkItem extends NavItemBase {
  url: string;
  subItems?: never;
}

export interface NavMainParentItem extends NavItemBase {
  subItems: NavSubItem[];
}

export type NavMainItem = NavMainLinkItem | NavMainParentItem;

export interface NavGroup {
  id: number;
  label?: string;
  /** Screens the API refuses to staff. */
  adminOnly?: boolean;
  items: NavMainItem[];
}

export const sidebarItems: NavGroup[] = [
  {
    id: 1,
    label: "Workspace",
    items: [
      { id: "overview", title: "Dashboard", url: "/dashboard/overview", icon: LayoutDashboard },
      { id: "matters", title: "Matters", url: "/dashboard/matters", icon: Briefcase },
      { id: "email-replies", title: "Email Replies", url: "/dashboard/email-replies", icon: MailCheck },
      { id: "tasks", title: "Tasks", url: "/dashboard/tasks", icon: ListTodo },
      { id: "bank-closing", title: "Bank Closing Status", url: "/dashboard/bank-closing", icon: Landmark },
    ],
  },
  {
    id: 3,
    label: "Email operations",
    items: [
      { id: "staff-responders", title: "Staff Responders", url: "/dashboard/staff-responders", icon: Reply },
      { id: "priority-contacts", title: "Priority Contacts", url: "/dashboard/priority-contacts", icon: Star },
      { id: "vip-clients", title: "VIP Clients", url: "/dashboard/vip-clients", icon: Gem },
      { id: "new-client-leads", title: "New Client Leads", url: "/dashboard/new-client-leads", icon: UserPlus },
    ],
  },
  {
    // What the system itself does with the follow-up tasks and the email it answers.
    id: 4,
    label: "Automation",
    items: [
      {
        id: "daily-report",
        title: "Daily report",
        url: "/dashboard/daily-report",
        icon: ClipboardList,
      },
      {
        id: "review",
        title: "Review",
        url: "/dashboard/review",
        icon: Inbox,
      },
      {
        id: "conversations",
        title: "Conversations",
        url: "/dashboard/conversations",
        icon: MessagesSquare,
      },
    ],
  },
  {
    id: 2,
    label: "Administration",
    adminOnly: true,
    items: [
      {
        id: "connections",
        title: "Connections",
        url: "/dashboard/connections",
        icon: Plug,
      },
      {
        id: "settings",
        title: "Settings",
        url: "/dashboard/settings",
        icon: Settings,
      },
      {
        id: "users",
        title: "Users",
        url: "/dashboard/users",
        icon: Users,
      },
      {
        id: "audit-log",
        title: "Audit log",
        url: "/dashboard/audit-log",
        icon: ScrollText,
      },
      {
        id: "failed-jobs",
        title: "Failed jobs",
        url: "/dashboard/failed-jobs",
        icon: RotateCcw,
      },
    ],
  },
];

/** What this person may open. Until the role is known, only what everyone may. The API decides what they really get. */
export const visibleItems = (role: string | undefined): NavGroup[] =>
  sidebarItems.filter((group) => !group.adminOnly || role === "administrator");
