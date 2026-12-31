import { api, eventually, expect, notice, patient, SCREENS, test } from "./support";

// Stops the API of the copy for about a minute and starts it again. Nothing in the copy is changed: that is what this
// file shows. The worker goes on meanwhile.

const FAILED = "This page could not be loaded";

test("while the server is away every screen says so, an action is not lost in silence, and then all goes on", async ({
  page,
  context,
  consoleErrors,
}) => {
  // Each screen takes the web app some seconds: the name of a stopped container is looked up for a while.
  test.setTimeout(400_000);
  const settings = patient(await context.newPage());
  await settings.goto("/dashboard/settings");
  await settings.getByRole("tab", { name: "Email format" }).click();
  const signOff = settings.getByRole("textbox", { name: "Sign-off line" });
  const saved = await signOff.inputValue();
  await signOff.fill("Typed while the server was away");
  const users = patient(await context.newPage());
  await users.goto("/dashboard/users");
  const role = users.getByRole("combobox", { name: "Role of Morgan Diaz" });
  await expect(role).toHaveValue("staff");

  api("stop");
  try {
    for (const [name, path] of SCREENS) {
      await page.goto(path);
      await expect(page.getByRole("heading", { level: 1 }), name).toHaveText(FAILED);
      // Nothing that could be read as "there is no work", and no address of the server.
      await expect(page.getByRole("main")).not.toContainText(
        /None waiting|Nothing needs review|No failed jobs|None today|no matter like|no bank closing files|api:8080/i,
      );
    }
    await settings.getByRole("button", { name: "Save email format" }).click();
    await expect(notice(settings, "The server could not be reached. Try again in a moment.")).toBeVisible();
    await expect(signOff).toHaveValue("Typed while the server was away");
    await role.selectOption("Administrator");
    await expect(notice(users, "The server could not be reached. Try again in a moment.")).toBeVisible();
    await expect(role).toHaveValue("staff");
  } finally {
    api("start");
  }

  // The button of the page itself, without a reload.
  await expect(async () => {
    const again = page.getByRole("button", { name: "Try again" });
    if (await again.isVisible()) await again.click();
    await expect(page.getByRole("cell", { name: "No failed jobs." })).toBeVisible({ timeout: 2_000 });
  }).toPass({ timeout: 90_000, intervals: [2_000] });
  await expect(page.getByText(FAILED)).toHaveCount(0);

  // Nothing of what was refused was done.
  await settings.reload();
  await settings.getByRole("tab", { name: "Email format" }).click();
  await expect(signOff).toHaveValue(saved);
  await eventually(users, "/dashboard/users", 10_000, () => expect(role).toHaveValue("staff", { timeout: 2_000 }));

  // What the browser wrote down is the failed pages (React's 441: "rendering on the server failed"), and nothing else.
  const others = consoleErrors.splice(0).filter((error) => !/500|React error #441|ERR_/.test(error));
  expect(others).toEqual([]);
});
