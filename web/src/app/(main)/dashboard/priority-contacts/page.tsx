import type { Metadata } from "next";

import { EmailCategoryPage } from "../_components/email/email-category-page";

export const metadata: Metadata = { title: "Priority Contacts" };

export default function Page() {
  return <EmailCategoryPage categoryKey="priority" />;
}
