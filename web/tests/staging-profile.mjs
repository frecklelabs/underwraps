import { expect } from "@playwright/test";
import {
  assertOwnerSecrecy, coordinateAsViewer, createList, moveUp, saveViewer, selected,
} from "./smoke-lists.mjs";

export const listChecks = Object.freeze([
  "list_create", "list_order", "list_share", "list_share_controls", "list_share_save",
  "list_share_viewer_access", "list_share_viewer_readonly", "viewer_coordination", "browser_owner_secrecy",
]);
export const sameDayFixtures = true;

export async function runListChecks({ owner, viewer, runId, fixtureDate, check }) {
  if (!/^[a-f0-9]{32}$/.test(runId)) throw new Error("invalid smoke run ID");
  if (!/^\d{4}-\d{2}-\d{2}$/.test(fixtureDate)) throw new Error("missing smoke fixture date");
  const name = `Smoke ${runId}`;
  const first = "Top smoke wish";
  const second = "Lower smoke wish";
  const surprise = `Hidden smoke gift ${runId}`;
  const open = async (page) => {
    await page.getByRole("link").filter({ has: page.getByText(name, { exact: true }) }).click();
    await expect(selected(page).getByRole("heading", { name, exact: true })).toBeVisible();
  };

  const list = await check("list_create", async () => {
    await createList(owner, name, fixtureDate);
    await open(owner);
    const listId = new URL(owner.url()).searchParams.get("list");
    expect(listId).toMatch(/^[1-9][0-9]{0,18}$/);
    return listId;
  });
  await check("list_order", async () => {
    for (const wish of [second, first]) {
      await owner.getByRole("button", { name: "Add item", exact: true }).click();
      const manual = owner.getByRole("dialog", { name: "Add item from a link" })
        .getByRole("button", { name: "Add manually", exact: true });
      if (await manual.isVisible()) await manual.click();
      const form = owner.getByRole("form", { name: "Item details" });
      await form.getByLabel("Name", { exact: true }).fill(wish);
      await form.getByRole("button", { name: "Save item", exact: true }).click();
      await expect(form).toHaveCount(0);
    }
    await moveUp(owner, first);
    await owner.reload();
    await assertOwnerSecrecy(owner, name, [first, second], surprise);
  });
  await check("list_share", async () => {
    const sharing = owner.getByRole("region", { name: "Who can see this" });
    const access = await check("list_share_controls", async () => {
      const viewerId = await viewer.evaluate(async () => {
        const response = await fetch("/api/me", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: "{}",
        });
        if (!response.ok) throw new Error("viewer account unavailable");
        return (await response.json()).Account?.User?.ID;
      });
      if (typeof viewerId !== "string" || !/^[1-9][0-9]{0,18}$/.test(viewerId)) {
        throw new Error("invalid viewer account ID");
      }
      await owner.getByRole("button", { name: "Sharing", exact: true }).click();
      const control = sharing.getByRole("combobox", { name: /^Access for / })
        .and(sharing.locator(`select[name="${viewerId}"]`));
      await expect(control).toBeVisible();
      return control;
    });
    await check("list_share_save", () => saveViewer(sharing, access));
    await check("list_share_viewer_access", async () => {
      await viewer.reload();
      await open(viewer);
    });
    await check("list_share_viewer_readonly", () => expect(selected(viewer).locator(".order-handle")).toHaveCount(0));
  });
  await check("viewer_coordination", () => coordinateAsViewer(viewer, first, surprise));
  await check("browser_owner_secrecy", async () => {
    await owner.reload();
    await assertOwnerSecrecy(owner, name, [first, second], surprise);
  });
  return { list, first, surprise };
}
