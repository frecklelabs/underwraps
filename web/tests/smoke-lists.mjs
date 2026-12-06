import { expect } from "@playwright/test";

export function selected(page) {
  return page.getByRole("region", { name: "Selected list", exact: true });
}

export async function createList(page, name, date) {
  await submitList(page, name, date);
  await expect(page.getByRole("link").filter({ has: page.getByText(name, { exact: true }) })).toBeVisible();
}

export async function submitList(page, name, date) {
  const toggle = page.getByText("Create a list", { exact: true });
  await toggle.click();
  const form = page.locator("details").filter({ has: toggle });
  await form.getByLabel("List name", { exact: true }).fill(name);
  await form.getByLabel("Occasion date", { exact: true }).fill(date);
  const [response] = await Promise.all([
    page.waitForResponse((candidate) => candidate.url() === new URL("/api/create_list", page.url()).href &&
      candidate.request().method() === "POST"),
    form.getByRole("button", { name: "Create list", exact: true }).click(),
  ]);
  expect(response.status()).toBe(200);
  const list = await response.json();
  if (typeof list?.ID !== "string" || !/^[1-9][0-9]{0,18}$/.test(list.ID) ||
      list.Name !== name || list.Occasion !== date) throw new Error("invalid created list");
  await toggle.click();
  return list.ID;
}

export async function expandItem(page, name) {
  await page.getByRole("article", { name, exact: true })
    .locator("summary .item-title > :first-child").click();
}

export async function moveUp(page, name) {
  await expandItem(page, name);
  await page.getByRole("button", { name: `Move up: ${name}`, exact: true }).press("Enter");
  await expect(selected(page).getByRole("article").first()).toHaveAttribute("aria-label", name);
}

export async function coordinateAsViewer(page, requestName, surpriseName) {
  await page.getByRole("article", { name: requestName, exact: true })
    .getByRole("button", { name: "Mark bought", exact: true }).click();
  await expect(page.getByText("Bought by you", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Add a surprise", exact: true }).click();
  const surprise = page.getByRole("form", { name: "Item details" });
  await surprise.getByLabel("Name", { exact: true }).fill(surpriseName);
  await surprise.getByRole("button", { name: "Save item", exact: true }).click();
  await expect(page.getByRole("article", { name: surpriseName, exact: true })).toBeVisible();
  await expect(page.getByRole("region", { name: "Surprises" }).locator(".item-rank")).toHaveCount(0);
}

export async function assertOwnerSecrecy(page, listName, requestNames, surpriseName) {
  const list = selected(page);
  await expect(list.getByRole("heading", { name: listName, exact: true })).toBeVisible();
  const articles = list.getByRole("article");
  await expect(articles).toHaveCount(requestNames.length);
  for (const [index, name] of requestNames.entries()) {
    await expect(articles.nth(index)).toHaveAttribute("aria-label", name);
  }
  await expect(list).not.toContainText(surpriseName);
  await expect(list).not.toContainText("Bought");
}

export async function setViewer(page, name) {
  const sharing = page.getByRole("region", { name: "Who can see this" });
  await saveViewer(sharing, sharing.getByLabel(`Access for ${name}`, { exact: true }));
}

export async function saveViewer(sharing, access) {
  await saveAccess(sharing, access, "viewer");
}

export async function saveAccess(sharing, access, role) {
  await expect(sharing).toBeVisible();
  await access.selectOption(role);
  const save = sharing.getByRole("button", { name: "Save sharing", exact: true });
  const previousSave = await save.elementHandle();
  await save.click();
  await sharing.page().waitForFunction((button) => !button.isConnected, previousSave, { timeout: 5000 });
  await expect(access).toHaveValue(role);
}

export async function assertArchivedOwner(page, listName) {
  const list = selected(page);
  await expect(list.getByRole("heading", { name: listName, exact: true })).toBeVisible();
  await expect(list).toContainText("Read only");
  await expect(list.getByRole("button", { name: "Add item", exact: true })).toHaveCount(0);
  await expect(list.getByRole("button", { name: "Delete", exact: true })).toHaveCount(0);
  expect(new URL(page.url()).searchParams.get("archive")).toBe("1");
}
