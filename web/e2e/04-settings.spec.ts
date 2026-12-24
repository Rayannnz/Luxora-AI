import type { Page } from "@playwright/test";

import { auditRow, card, expect, firmDate, notice, test } from "./support";

// Changes the copy: every tab keeps something of what is saved here. The firm stays open and its AI stays the stand-in,
// so the monitor goes on working, but a test that needs the demo's own settings must run before this file.
// Many steps in one test: on a busy machine they need more than the usual half minute.
test.describe.configure({ timeout: 60_000 });

async function open(page: Page, tab: string) {
  await page.goto("/dashboard/settings");
  await page.getByRole("tab", { name: tab }).click();
  await expect(page.getByRole("tabpanel", { name: tab })).toBeVisible();
}

test.describe("AI provider", () => {
  const address = (page: Page) => page.getByRole("textbox", { name: "Endpoint address" });
  const key = (page: Page) => page.getByRole("textbox", { name: "Key", exact: true });
  const saveButton = (page: Page) => page.getByRole("button", { name: "Save AI settings" });

  test("choosing a provider fills in its standard address, and the list beside it offers the others", async ({
    page,
  }) => {
    await open(page, "AI provider");
    const saved = await address(page).inputValue();
    const standard = page.getByRole("combobox", { name: "Standard addresses" });

    // The address of the provider before never stays: a key or a list of models would be asked of the wrong place.
    await page.getByRole("radio", { name: /OpenRouter/ }).click();
    await expect(address(page)).toHaveValue("https://openrouter.ai/api/v1");
    await page.getByRole("radio", { name: /OpenAI API/ }).click();
    await expect(address(page)).toHaveValue("https://api.openai.com/v1");
    await page.getByRole("radio", { name: /AWS Bedrock/ }).click();
    await expect(address(page)).toHaveValue("https://bedrock-runtime.us-east-1.amazonaws.com/openai/v1");
    await expect(standard).toContainText("US East (N. Virginia)");

    await standard.click();
    await expect(page.getByRole("option")).toHaveText(["US East (N. Virginia)", "US East (Ohio)", "US West (Oregon)"]);
    await page.getByRole("option", { name: "US West (Oregon)" }).click();
    await expect(address(page)).toHaveValue("https://bedrock-runtime.us-west-2.amazonaws.com/openai/v1");

    // It stays a field: an address typed by hand is kept, and the list then names none of its own.
    await address(page).fill("https://ai.example/v1");
    await expect(standard).toContainText("Standard addresses");

    // The saved provider brings its saved address back, and nothing was saved meanwhile.
    await page.getByRole("radio", { name: /Local model/ }).click();
    await expect(address(page)).toHaveValue(saved);
    await page.reload();
    await expect(address(page)).toHaveValue(saved);
  });

  test("refuses values that cannot work and names each wrong field", async ({ page }) => {
    await open(page, "AI provider");
    await page.getByRole("textbox", { name: "Model name" }).fill(" ");
    await address(page).fill("standins:8080");
    await page.getByRole("spinbutton", { name: "Timeout (seconds)" }).fill("4");
    await page.getByRole("spinbutton", { name: "Context size (tokens)" }).fill("1000");
    await page.getByRole("spinbutton", { name: "AI jobs at once" }).fill("33");
    await saveButton(page).click();

    const form = page.getByRole("tabpanel");
    await expect(form.getByRole("alert")).toHaveText([
      "Enter an address that starts with http:// or https://.",
      "Enter the model name.",
      "Must be at least 5.",
      "Must be at least 1024.",
      "Must be at most 32.",
    ]);
    await page.getByRole("spinbutton", { name: "Context size (tokens)" }).fill("2048.5");
    await expect(form.getByRole("alert").filter({ hasText: "Use a whole number." })).toBeVisible();
    await page.getByRole("spinbutton", { name: "Context size (tokens)" }).fill("");
    await expect(form.getByRole("alert").filter({ hasText: "Enter the context size as a number." })).toBeVisible();
    await page.reload();
    await expect(page.getByRole("textbox", { name: "Model name" })).toHaveValue("stand-in");
    await expect(address(page)).toHaveValue("http://standins:8080/v1");
  });

  // The list and the check ask the stand-in, and save nothing. OpenRouter's own list is never opened here: a test
  // calls no real service.
  test("lists the provider's models by maker, fills in the chosen one and checks it before saving", async ({
    page,
  }) => {
    await open(page, "AI provider");
    const model = page.getByRole("textbox", { name: "Model name" });
    await page.getByRole("button", { name: "Choose a model" }).click();
    const list = page.getByRole("dialog");
    for (const maker of ["Local model (Ollama)", "Alder", "Northwind"]) {
      await expect(list.getByText(maker, { exact: true })).toBeVisible();
    }
    await expect(list.getByRole("option")).toHaveCount(3);
    // The stand-in has a fourth model, which cannot answer in a fixed form.
    await expect(list.getByRole("option", { name: /Free-form/ })).toHaveCount(0);
    await list.getByRole("combobox", { name: "Search the models" }).fill("larg");
    await expect(list.getByRole("option")).toHaveCount(1);
    await list.getByRole("option", { name: /Large/ }).click();
    await expect(list).toBeHidden();
    await expect(model).toHaveValue("northwind/large");

    await page.getByRole("button", { name: "Check model" }).click();
    await expect(notice(page, "The model answered. The key and model work.")).toBeVisible();
    await model.fill(" ");
    await page.getByRole("button", { name: "Check model" }).click();
    await expect(page.getByRole("alert").filter({ hasText: "Enter the model name." })).toBeVisible();

    // OpenRouter is a provider of its own, and a cloud provider: nothing is asked of it without a key.
    await page.getByRole("radio", { name: /OpenRouter/ }).click();
    await expect(page.getByText(/sent to OpenRouter and to the provider it chooses/)).toBeVisible();
    await model.fill("northwind/large");
    await page.getByRole("button", { name: "Check model" }).click();
    await expect(page.getByRole("alert").filter({ hasText: "A cloud provider needs a key." })).toBeVisible();

    await page.reload();
    await expect(model).toHaveValue("stand-in");
    await expect(page.getByRole("radio", { name: /Local model/ })).toBeChecked();
  });

  test("saves a limit without a question, and keeps it", async ({ page }) => {
    await open(page, "AI provider");
    await page.getByRole("spinbutton", { name: "Timeout (seconds)" }).fill("90");
    await saveButton(page).click();
    await expect(notice(page, "Saved AI settings: Local model (Ollama)")).toBeVisible();
    await page.reload();
    await expect(page.getByRole("spinbutton", { name: "Timeout (seconds)" })).toHaveValue("90");
  });

  test("runs the evaluation, and calls its result out of date once the address changes", async ({ page }) => {
    test.setTimeout(120_000);
    await open(page, "AI provider");
    const evaluation = card(page, "Evaluation");
    await expect(evaluation).toContainText("Not evaluated");
    await evaluation.getByRole("button", { name: "Run evaluation" }).click();
    // The screen follows the run by itself.
    await expect(evaluation).toContainText(/\d+ of \d+ cases passed/, { timeout: 90_000 });
    await expect(evaluation).toContainText("Local model (Ollama), stand-in");
    await page.reload();
    const result = (await evaluation.getByText(/\d+ of \d+ cases passed/).innerText()).replace(" cases", "");
    await expect(evaluation.getByText(result, { exact: true })).toBeVisible();

    // The address decides where the firm's data goes, so a change is asked about first.
    await address(page).fill("http://standins:8080/v1/second");
    await saveButton(page).click();
    const question = page.getByRole("alertdialog", { name: "Change the endpoint address?" });
    await expect(question).toContainText("Email and matter content will be sent to http://standins:8080/v1/second.");
    await question.getByRole("button", { name: "Cancel" }).click();
    await page.reload();
    await expect(address(page)).toHaveValue("http://standins:8080/v1");
    await expect(evaluation.getByText("Out of date")).toHaveCount(0);

    await address(page).fill("http://standins:8080/v1/second");
    await saveButton(page).click();
    await question.getByRole("button", { name: "Change address" }).click();
    await expect(notice(page, "Saved AI settings: Local model (Ollama)")).toBeVisible();
    await page.reload();
    await expect(address(page)).toHaveValue("http://standins:8080/v1/second");
    await expect(evaluation.getByText("Out of date")).toBeVisible();
    await expect(evaluation).toContainText("Not evaluated since the provider was changed.");
    await expect(await auditRow(page, "AI settings saved. The endpoint changed.")).toContainText("Alex Morgan");
  });

  // The key goes to an address under .example, which no computer has, so nothing can be sent anywhere.
  test("asks for a cloud provider's key, never shows it again and does not take it to a new address", async ({
    page,
  }) => {
    await open(page, "AI provider");
    const local = await address(page).inputValue();
    await page.getByRole("radio", { name: /AWS Bedrock/ }).click();
    await address(page).fill("https://ai.bedrock.example/v1");
    await saveButton(page).click();
    await expect(page.getByRole("alert").filter({ hasText: "A cloud provider needs a key." })).toBeVisible();

    await key(page).fill("invented-key-20261224");
    await saveButton(page).click();
    const question = page.getByRole("alertdialog", { name: "Change the AI provider to AWS Bedrock?" });
    await expect(question).toContainText("Email and matter content will be sent to https://ai.bedrock.example/v1.");
    await question.getByRole("button", { name: "Change provider" }).click();
    await expect(notice(page, "Saved AI settings: AWS Bedrock")).toBeVisible();

    try {
      const answer = await page.reload();
      expect(await answer?.text()).not.toContain("invented-key");
      await expect(page.getByRole("radio", { name: /AWS Bedrock/ })).toBeChecked();
      await expect(key(page)).toHaveValue("");
      await expect(key(page)).toHaveAttribute("placeholder", "Leave empty to keep the saved key");

      await address(page).fill("https://other.bedrock.example/v1");
      await expect(page.getByText(/Type the key again/)).toBeVisible();
      await saveButton(page).click();
      await expect(page.getByRole("alert").filter({ hasText: "A cloud provider needs a key." })).toBeVisible();
    } finally {
      await page.reload();
      await page.getByRole("radio", { name: /Local model/ }).click();
      await address(page).fill(local);
      await saveButton(page).click();
      await page.getByRole("button", { name: "Change provider" }).click();
      await expect(notice(page, "Saved AI settings: Local model (Ollama)")).toBeVisible();
    }
    // Choosing a provider is on record (PRD FR-14), and the key is not.
    await expect(await auditRow(page, "Provider changed from local to bedrock.")).toContainText("Alex Morgan");
    await expect(await auditRow(page, "invented-key")).toHaveCount(0);
  });
});

test.describe("Business hours", () => {
  test("refuses a day that ends before it begins and a week without a day", async ({ page }) => {
    await open(page, "Business hours");
    const panel = page.getByRole("tabpanel");
    await panel.getByLabel("Opens at").fill("18:00");
    await panel.getByLabel("Closes at").fill("09:00");
    for (const day of await panel.getByRole("checkbox").all()) await day.uncheck();
    await panel.getByRole("button", { name: "Save business hours" }).click();
    await expect(panel.getByRole("alert")).toHaveText([
      "The closing time must be after the opening time.",
      "Choose at least one day.",
    ]);
    await open(page, "Business hours");
    await expect(panel.getByLabel("Closes at")).toHaveValue("23:59");
    await expect(panel.getByRole("checkbox", { checked: true })).toHaveCount(7);
  });

  test("keeps the hours, the days and the timezone that are saved", async ({ page }) => {
    // A day off that is not near today, so the firm stays open while the tests run.
    const dayOff = new Date(firmDate(3)).toLocaleDateString("en-US", { weekday: "long", timeZone: "UTC" });
    await open(page, "Business hours");
    const panel = page.getByRole("tabpanel");
    const timezone = panel.getByRole("combobox", { name: "Timezone" });
    const save = panel.getByRole("button", { name: "Save business hours" });
    await panel.getByLabel("Closes at").fill("23:58");
    await panel.getByRole("checkbox", { name: dayOff }).uncheck();
    await timezone.selectOption("America/Chicago");
    await save.click();
    await expect(notice(page, "Saved business hours")).toBeVisible();

    await open(page, "Business hours");
    await expect(panel.getByLabel("Opens at")).toHaveValue("00:00");
    await expect(panel.getByLabel("Closes at")).toHaveValue("23:58");
    await expect(panel.getByRole("checkbox", { name: dayOff })).not.toBeChecked();
    await expect(panel.getByRole("checkbox", { checked: true })).toHaveCount(6);
    await expect(timezone).toHaveValue("America/Chicago");
    await expect(await auditRow(page, "Business hours set to 00:00 to 23:58")).toContainText("America/Chicago");

    await open(page, "Business hours");
    await timezone.selectOption("America/New_York");
    await save.click();
    await expect(notice(page, "Saved business hours")).toBeVisible();
  });
});

test("Email format keeps the sign-off and the footer, and refuses to be without a sign-off", async ({ page }) => {
  await open(page, "Email format");
  const panel = page.getByRole("tabpanel");
  const signOff = panel.getByRole("textbox", { name: "Sign-off line" });
  const footer = panel.getByRole("textbox", { name: "Footer and confidentiality notice" });
  const rule = panel.getByRole("textbox", { name: "Follow-up task name contains" });
  const save = panel.getByRole("button", { name: "Save email format" });
  await signOff.fill("");
  await rule.fill(" ");
  await save.click();
  await expect(panel.getByRole("alert")).toHaveText([
    "Enter the sign-off line.",
    "Enter the text that a follow-up task name contains.",
  ]);

  const notes = "Confidential.\nOffice hours: <b>9 to 7</b> & by appointment.";
  await signOff.fill("Sample Law Closing Team");
  await footer.fill(notes);
  await rule.fill("Follow up");
  await save.click();
  await expect(notice(page, "Saved the email format")).toBeVisible();
  await open(page, "Email format");
  await expect(signOff).toHaveValue("Sample Law Closing Team");
  await expect(footer).toHaveValue(notes);
  await expect(rule).toHaveValue("Follow up");
});

test.describe("Clio and Gmail", () => {
  test("refuses one Clio field for two uses, no attorney role and a check more often than each minute", async ({
    page,
  }) => {
    await open(page, "Clio and Gmail");
    const panel = page.getByRole("tabpanel");
    // One field cannot mean both: "Yes" in it would make every dead matter a bank closing.
    await panel.getByRole("textbox", { name: "Bank closing field" }).fill("dead");
    await panel.getByRole("button", { name: "Remove Seller Attorney" }).click();
    await panel.getByRole("button", { name: "Remove Buyer Attorney" }).click();
    await panel.getByRole("spinbutton", { name: "Check Gmail every (seconds)" }).fill("59");
    await panel.getByRole("button", { name: "Save Clio settings" }).click();
    await expect(panel.getByRole("alert")).toHaveText([
      "Another setting above already uses this field.",
      "Add at least one role.",
      "Must be at least 60.",
    ]);
    await open(page, "Clio and Gmail");
    await expect(panel.getByRole("textbox", { name: "Bank closing field" })).toHaveValue("BANK CLOSING");
    await expect(panel.getByRole("listitem")).toHaveText(["Seller Attorney", "Buyer Attorney"]);
  });

  test("keeps a field name, the roles and the interval", async ({ page }) => {
    await open(page, "Clio and Gmail");
    const panel = page.getByRole("tabpanel");
    const newRole = panel.getByRole("textbox", { name: "Roles of the other side's attorney" });
    await panel.getByRole("textbox", { name: "Title company field" }).fill("TITLE AGENCY");
    await panel.getByRole("textbox", { name: "Lender attorney field" }).fill("");
    await panel.getByRole("spinbutton", { name: "Check Gmail every (seconds)" }).fill("120");
    await newRole.fill("Co-op Attorney");
    await newRole.press("Enter");
    // Capital letters do not matter, so this one is in the list already.
    await newRole.fill("seller attorney");
    await panel.getByRole("button", { name: "Add role" }).click();
    // Typed but not added: it is meant to be saved too.
    await newRole.fill("Estate Attorney");
    await panel.getByRole("button", { name: "Save Clio settings" }).click();
    await expect(notice(page, "Saved the Clio settings")).toBeVisible();

    await open(page, "Clio and Gmail");
    await expect(panel.getByRole("textbox", { name: "Title company field" })).toHaveValue("TITLE AGENCY");
    await expect(panel.getByRole("textbox", { name: "Lender attorney field" })).toHaveValue("");
    await expect(panel.getByRole("spinbutton", { name: "Check Gmail every (seconds)" })).toHaveValue("120");
    await expect(panel.getByRole("listitem")).toHaveText([
      "Seller Attorney",
      "Buyer Attorney",
      "Co-op Attorney",
      "Estate Attorney",
    ]);
    // The mailbox's card follows the interval.
    await page.goto("/dashboard/connections");
    await expect(card(page, "Closings mailbox")).toContainText(/Checked every (120 seconds|2 minutes)/);
  });
});

test.describe("Automatic sending", () => {
  const reminders = (page: Page) => page.getByRole("switch", { name: "Send reminders" });
  const answers = (page: Page) => page.getByRole("switch", { name: "Send answers" });

  test("is off, and saying no to the question leaves it off", async ({ page }) => {
    await open(page, "Automatic sending");
    await expect(reminders(page)).not.toBeChecked();
    await expect(answers(page)).not.toBeChecked();

    await reminders(page).click();
    const question = page.getByRole("alertdialog", { name: "Send reminders automatically?" });
    await expect(question).toContainText("without a person reading them first");
    await expect(question).toContainText("do not know public holidays");
    await expect(question).toContainText("A draft that is already waiting in Gmail stays a draft.");
    await question.getByRole("button", { name: "Cancel" }).click();
    await expect(question).toBeHidden();
    await expect(reminders(page)).not.toBeChecked();

    // The same with the keyboard: the safe answer has the focus, and it goes back to the switch.
    await answers(page).focus();
    await page.keyboard.press("Space");
    const second = page.getByRole("alertdialog", { name: "Send answers automatically?" });
    await expect(second).toContainText("without a person reading them first");
    await expect(second).toContainText("do not know public holidays");
    await expect(second).toContainText(
      "looks automatic, is more than two days old, has attachments, was not addressed to the firm, or mentions payments or bank details",
    );
    await expect(second.getByRole("button", { name: "Cancel" })).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(second).toBeHidden();
    await expect(answers(page)).toBeFocused();

    await open(page, "Automatic sending");
    await expect(reminders(page)).not.toBeChecked();
    await expect(answers(page)).not.toBeChecked();
    await expect(await auditRow(page, "settings.sending_changed")).toHaveCount(0);
  });

  test("each switch asks before it goes on, is kept, and goes off without a question", async ({ page }) => {
    await open(page, "Automatic sending");
    await answers(page).click();
    await page
      .getByRole("alertdialog", { name: "Send answers automatically?" })
      .getByRole("button", { name: "Switch on" })
      .click();
    await expect(notice(page, "Send answers: switched on")).toBeVisible();
    await expect(answers(page)).toBeChecked();
    // Only the switch that was asked about went on.
    await open(page, "Automatic sending");
    await expect(answers(page)).toBeChecked();
    await expect(reminders(page)).not.toBeChecked();

    // With the keyboard, which keeps its place while the change is saved.
    await reminders(page).focus();
    await page.keyboard.press("Space");
    await page.getByRole("button", { name: "Switch on" }).focus();
    await page.keyboard.press("Enter");
    await expect(notice(page, "Send reminders: switched on")).toBeVisible();
    await expect(reminders(page)).toBeChecked();
    await expect(reminders(page)).toBeFocused();

    await reminders(page).click();
    await expect(notice(page, "Send reminders: switched off")).toBeVisible();
    await expect(page.getByRole("alertdialog")).toHaveCount(0);
    await expect(reminders(page)).not.toBeChecked();
    await answers(page).click();
    await expect(notice(page, "Send answers: switched off")).toBeVisible();
    await open(page, "Automatic sending");
    await expect(reminders(page)).not.toBeChecked();
    await expect(answers(page)).not.toBeChecked();

    // Who switched what, each time.
    const log = await auditRow(page, "Automatic sending set:");
    await expect(log).toHaveCount(4);
    await expect(log.filter({ hasText: "Alex Morgan" })).toHaveCount(4);
    await expect(log.filter({ hasText: "settings.sending_changed" })).toHaveCount(4);
    await expect(log.filter({ hasText: "reminders on, answers on." })).toHaveCount(1);
    await expect(log.filter({ hasText: "reminders off, answers off." })).toHaveCount(1);
  });
});

test("Instructions: a new version is saved but not used until it is made active", async ({ page }) => {
  await open(page, "Instructions");
  const versions = page.getByRole("tabpanel").getByRole("listitem");
  const active = versions.filter({ has: page.getByText("Active", { exact: true }) });
  const text = page.getByRole("textbox", { name: "Instructions text" });
  const save = page.getByRole("button", { name: "Save as new version" });
  await expect(versions).toHaveCount(3);
  await expect(active).toContainText("v4");
  // An unchanged or empty text is not a new version.
  await expect(save).toBeDisabled();
  await text.fill("  ");
  await expect(save).toBeDisabled();
  const invented = "Write one short sentence. Name the document that is missing.";
  await text.fill(invented);
  await save.click();
  await expect(notice(page, "Saved the instructions as a new version")).toBeVisible();

  await open(page, "Instructions");
  await expect(versions).toHaveCount(4);
  await expect(versions.first()).toContainText(/v5.*Alex Morgan/);
  await expect(active).toContainText("v4");
  await versions.first().getByText("Show the text").click();
  await expect(versions.first().getByText(invented)).toBeVisible();

  await versions.first().getByRole("button", { name: "Make active" }).click();
  const question = page.getByRole("alertdialog", { name: "Make v5 the active instructions?" });
  await question.getByRole("button", { name: "Make active" }).click();
  await expect(notice(page, "Made v5 the active instructions")).toBeVisible();
  await open(page, "Instructions");
  await expect(active).toHaveCount(1);
  await expect(active).toContainText("v5");
  await expect(text).toHaveValue(invented);
  await expect(await auditRow(page, "v5 replaced v4 as the active version.")).toContainText("Alex Morgan");
});
