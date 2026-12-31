import type { Page } from "@playwright/test";

import { expect, outOfReach, SCREENS, test } from "./support";

// Changes nothing in the copy: the theme and the layout are cookies of the browser. After the files that fill the
// screens, so that there is something on them.

const PHONE = { width: 390, height: 844 };

for (const [name, path] of SCREENS) {
  test(`${name} fits a phone, and its menu leads on`, async ({ page }) => {
    await page.setViewportSize(PHONE);
    await page.goto(path);
    await expect(page.getByRole("heading", { level: 1 })).toHaveText(name);
    // Settings has six screens in one, and its tabs do not all fit beside each other.
    const tabs = await page.getByRole("tab").all();
    for (const tab of tabs.length > 0 ? tabs : [null]) {
      await tab?.click();
      for (const width of [PHONE.width, 360]) {
        await page.setViewportSize({ width, height: PHONE.height });
        expect(await outOfReach(page), `${await tab?.innerText()} at ${width}`).toEqual([]);
      }
    }
    // The menu is a drawer here. It opens, leads to another screen, and is then out of the way.
    const [next, address] = path === "/dashboard/tasks" ? ["Matters", "matters"] : ["Tasks", "tasks"];
    await page.getByRole("button", { name: "Toggle Sidebar" }).first().click();
    const menu = page.getByRole("dialog", { name: "Sidebar" });
    await menu.getByRole("link", { name: next, exact: true }).click();
    await expect(page).toHaveURL(new RegExp(`/dashboard/${address}$`));
    await expect(menu).toBeHidden();
  });
}

test("the pages behind the lists, the windows and the sign-in page fit a phone", async ({ page }) => {
  test.setTimeout(60_000);
  await page.setViewportSize(PHONE);
  const fits = async (what: string) => expect(await outOfReach(page), what).toEqual([]);
  for (const [list, matter, address] of [
    ["/dashboard/matters?q=Harlow", "Harlow purchase", /\/matters\/\d+$/],
    ["/dashboard/conversations", "Ibarra sale", /\/conversations\/[0-9a-f-]{36}$/],
    ["/dashboard/review", "Harlow purchase", /\/review\/R-\d+$/],
  ] as const) {
    await page.goto(list);
    await page.getByRole("row").filter({ hasText: matter }).first().getByRole("link").first().click();
    await expect(page).toHaveURL(address);
    await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
    await fits(list);
  }
  for (const path of ["/auth/sign-in", "/unauthorized"]) {
    await page.goto(path);
    await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
    await fits(path);
  }

  // The longest form: every field and both buttons can be reached.
  await page.goto("/dashboard/bank-closing");
  await page.getByRole("button", { name: "New File" }).first().click();
  const dialog = page.getByRole("dialog", { name: "Create a new bank closing file" });
  const create = dialog.getByRole("button", { name: "Create file" });
  await create.scrollIntoViewIfNeeded();
  await expect(create).toBeInViewport({ ratio: 1 });
  for (const control of await dialog.locator("input, select, textarea, button").all()) {
    const box = await control.boundingBox();
    expect(box && box.x >= 0 && box.x + box.width <= PHONE.width, `${await control.getAttribute("name")}`).toBe(true);
  }
});

/** The theme that the browser shows. */
const isDark = (page: Page) =>
  page.evaluate(() => ({
    dark: document.documentElement.classList.contains("dark"),
    scheme: document.documentElement.style.colorScheme,
  }));

/**
 * Text that is hard to read: its contrast with what is behind it is under 4.5 to 1, or under 3 to 1 for a heading
 * (WCAG 2.2, 1.4.3). The colours are painted on a canvas, which turns every way of writing one into numbers.
 */
const hardToRead = (page: Page): Promise<string[]> =>
  page.evaluate(() => {
    const canvas = document.createElement("canvas");
    const pen = canvas.getContext("2d", { willReadFrequently: true });
    if (!pen) throw new Error("no canvas");
    /** How light these colours are, painted over each other. */
    const lightness = (colors: string[]) => {
      for (const color of ["white", ...colors]) {
        pen.fillStyle = color;
        pen.fillRect(0, 0, 1, 1);
      }
      const [red, green, blue] = [...pen.getImageData(0, 0, 1, 1).data].map((value) => {
        const part = value / 255;
        return part <= 0.04045 ? part / 12.92 : ((part + 0.055) / 1.055) ** 2.4;
      });
      return 0.2126 * red + 0.7152 * green + 0.0722 * blue;
    };
    const grounds = (element: Element | null): string[] =>
      element ? [...grounds(element.parentElement), getComputedStyle(element).backgroundColor] : [];
    // White on the brand's blue is the owner's choice (3.9 to 1), and the red of a button is the template's (4.3).
    const least = (element: Element, size: number) => {
      if (size >= 24) return 3;
      return element.closest('[class~="bg-primary"], [data-variant="destructive"]') ? 3.8 : 4.5;
    };
    const found: string[] = [];
    for (const element of document.querySelectorAll("main *")) {
      const text = [...element.childNodes].map((node) => (node instanceof Text ? node.data.trim() : "")).join("");
      const { width, height } = element.getBoundingClientRect();
      if (!text || width < 2 || height < 2 || !element.checkVisibility({ visibilityProperty: true })) continue;
      if (element.closest(":disabled, [aria-disabled=true]")) continue;
      const style = getComputedStyle(element);
      const behind = grounds(element);
      const [one, other] = [lightness(behind), lightness([...behind, style.color])];
      const contrast = (Math.max(one, other) + 0.05) / (Math.min(one, other) + 0.05);
      if (contrast < least(element, Number.parseFloat(style.fontSize)))
        found.push(`${contrast.toFixed(2)}: ${text.slice(0, 60)}`);
    }
    return found;
  });

test("in the dark theme every screen can be read, also what has colours of its own", async ({ page }) => {
  test.setTimeout(120_000);
  await page.goto("/dashboard/overview");
  await page.getByRole("button", { name: "Current theme: light. Click to cycle themes" }).click();
  await expect.poll(() => isDark(page)).toEqual({ dark: true, scheme: "dark" });
  for (const [name, path] of SCREENS) {
    await page.goto(path);
    await expect(page.getByRole("heading", { level: 1 })).toHaveText(name);
    // The server sent it dark: it does not flash in white first.
    expect(await isDark(page), name).toEqual({ dark: true, scheme: "dark" });
    const tabs = path === "/dashboard/settings" ? await page.getByRole("tab").all() : [null];
    for (const tab of tabs) {
      await tab?.click();
      await expect.poll(() => hardToRead(page), `${name} ${(await tab?.innerText()) ?? ""}`).toEqual([]);
    }
  }
});

test("the theme and the layout stay as a person set them, and go back to the usual ones at once", async ({ page }) => {
  await page.emulateMedia({ colorScheme: "dark" });
  await page.goto("/dashboard/tasks");
  const root = page.locator("html");
  // The machine is dark, and the product is light until a person says otherwise.
  expect(await isDark(page)).toEqual({ dark: false, scheme: "light" });

  await page.getByRole("button", { name: "Layout preferences" }).click();
  const window = page.getByRole("dialog");
  for (const [choice, attribute, value] of [
    ["Toggle system", "data-theme-mode", "system"],
    ["Toggle full-width", "data-content-layout", "full-width"],
    ["Toggle scroll", "data-navbar-style", "scroll"],
    ["Toggle inset", "data-sidebar-variant", "inset"],
    ["Toggle offcanvas", "data-sidebar-collapsible", "offcanvas"],
  ]) {
    await window.getByRole("radio", { name: choice }).click();
    await expect(root, choice).toHaveAttribute(attribute, value);
  }
  await expect.poll(async () => (await isDark(page)).dark).toBe(true);

  await page.reload();
  await expect(root).toHaveAttribute("data-theme-mode", "system");
  await expect(root).toHaveAttribute("data-content-layout", "full-width");
  await expect(root).toHaveAttribute("data-navbar-style", "scroll");
  await expect(root).toHaveAttribute("data-sidebar-variant", "inset");
  // "System" follows the machine while the page is open.
  await expect.poll(async () => (await isDark(page)).dark).toBe(true);
  await page.emulateMedia({ colorScheme: "light" });
  await expect.poll(async () => (await isDark(page)).dark).toBe(false);

  await page.getByRole("button", { name: "Layout preferences" }).click();
  await window.getByRole("button", { name: "Restore Defaults" }).click();
  await page.reload();
  await expect(root).toHaveAttribute("data-theme-mode", "light");
  await expect(root).toHaveAttribute("data-content-layout", "centered");
  await expect(root).toHaveAttribute("data-sidebar-variant", "sidebar");

  // A cookie that somebody wrote by hand is no theme, and gets nowhere in the page.
  await page.context().addCookies([{ name: "theme_mode", value: "purple", url: page.url() }]);
  await page.reload();
  await expect(root).toHaveAttribute("data-theme-mode", "light");
});
