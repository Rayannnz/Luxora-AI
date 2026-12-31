import type { Metadata } from "next";

import { EmailCategoryPage } from "../_components/email/email-category-page";

export const metadata: Metadata = { title: "New Client Leads" };

export default function Page() {
  return <EmailCategoryPage categoryKey="lead" />;
}
