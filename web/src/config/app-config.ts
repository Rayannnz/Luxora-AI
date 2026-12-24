import packageJson from "../../package.json";

const currentYear = new Date().getFullYear();

export const APP_CONFIG = {
  name: "Luxora AI",
  version: packageJson.version,
  copyright: `© ${currentYear}, Luxora AI.`,
  meta: {
    title: "Luxora AI",
    description: "Follow-up reminders and email drafts for law firms, prepared from Gmail and Clio.",
  },
};
