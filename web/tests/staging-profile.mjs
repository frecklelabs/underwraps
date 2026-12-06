import { expect } from "@playwright/test";
import {
  assertOwnerSecrecy, coordinateAsViewer, createList, moveUp, saveAccess, saveViewer, selected,
} from "./smoke-lists.mjs";

export const listChecks = Object.freeze([
  "list_create", "list_order", "list_share", "list_share_controls", "list_share_save",
  "list_share_viewer_access", "list_share_viewer_readonly", "viewer_coordination", "browser_owner_secrecy", "sharing_manager",
]);
export const sameDayFixtures = true;
export const coordinationBarrier = true;

function sharingRegion(page) {
  return page.getByRole("region", { name: "Who can see this" });
}

async function openSharing(page) {
  await page.getByRole("button", { name: "Sharing", exact: true }).click();
  return sharingRegion(page);
}

function accountAccess(sharing, accountId) {
  return sharing.getByRole("combobox", { name: /^Access for / })
    .and(sharing.locator(`select[name="${accountId}"]`));
}

export async function runListChecks({ owner, viewer, runId, fixtureDate, check, coordination }) {
  if (!/^[a-f0-9]{32}$/.test(runId)) throw new Error("invalid smoke run ID");
  if (!/^\d{4}-\d{2}-\d{2}$/.test(fixtureDate)) throw new Error("missing smoke fixture date");
  await check("fetcher_host_only_log", () => {});
  const name = `Smoke ${runId}`;
  const first = "Top smoke wish";
  const second = "Lower smoke wish";
  const surprise = `Hidden smoke gift ${runId}`;
  const index = (page) => page.goto(new URL("/", page.url()).href);
  const open = async (page, listName = name) => {
    await page.getByRole("link").filter({ has: page.getByText(listName, { exact: true }) }).click();
    await expect(selected(page).getByRole("heading", { name: listName, exact: true })).toBeVisible();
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
  const viewerId = await check("list_share", async () => {
    const sharing = sharingRegion(owner);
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
      await openSharing(owner);
      const control = accountAccess(sharing, viewerId);
      await expect(control).toBeVisible();
      return { control, viewerId };
    });
    await check("list_share_save", () => saveViewer(sharing, access.control));
    await check("list_share_viewer_access", async () => {
      await viewer.reload();
      await open(viewer);
    });
    await check("list_share_viewer_readonly", () => expect(selected(viewer).locator(".order-handle")).toHaveCount(0));
    return access.viewerId;
  });
  await check("viewer_coordination", () => {
    const coordinate = () => coordinateAsViewer(viewer, first, surprise);
    return coordination ? coordination({ run: runId, list, viewerAccount: viewerId }, coordinate) : coordinate();
  });
  await check("browser_owner_secrecy", async () => {
    await owner.reload();
    await assertOwnerSecrecy(owner, name, [first, second], surprise);
  });
  await check("sharing_manager", async () => {
    const managerList = `Sharing smoke ${runId}`;
    await index(owner);
    await createList(owner, managerList, fixtureDate);
    await open(owner, managerList);
    const ownerSharing = await openSharing(owner);
    await saveAccess(ownerSharing, accountAccess(ownerSharing, viewerId), "manager");

    await index(viewer);
    await open(viewer, managerList);
    const managerSharing = await openSharing(viewer);
    const ownAccess = accountAccess(managerSharing, viewerId);
    await expect(ownAccess).toHaveValue("manager");
    await ownAccess.selectOption("viewer");
    const save = managerSharing.getByRole("button", { name: "Save sharing", exact: true });
    await save.click();
    await expect(managerSharing.getByText("Sharing is read only.", { exact: true })).toBeVisible();

    await viewer.reload();
    await expect(selected(viewer).getByRole("heading", { name: managerList, exact: true })).toBeVisible();
    await expect((await openSharing(viewer)).getByText("Sharing is read only.", { exact: true })).toBeVisible();
    await expect(save).toHaveCount(0);
    await owner.reload();
    await expect(selected(owner).getByRole("heading", { name: managerList, exact: true })).toBeVisible();
    await expect(accountAccess(await openSharing(owner), viewerId)).toHaveValue("viewer");
    for (const page of [owner, viewer]) {
      await index(page);
      await open(page);
    }
  });
  return { list, first, surprise };
}
