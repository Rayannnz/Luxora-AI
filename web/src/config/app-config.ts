import packageJson from "../../package.json";

const currentYear = new Date().getFullYear();

export const APP_CONFIG = {
  name: "Lexora AI",
  version: packageJson.version,
  copyright: `© ${currentYear}, Lexora AI.`,
  meta: {
    title: "Lexora AI",
    description: "Follow-up reminders and email drafts for law firms, prepared from Gmail and Clio.",
  },
};
