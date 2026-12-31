import type { Metadata } from "next";

import { EmailCategoryPage } from "../_components/email/email-category-page";

export const metadata: Metadata = { title: "VIP Clients" };

export default function Page() {
  return <EmailCategoryPage categoryKey="vip" />;
}
