import { test, expect } from "@playwright/test";
import { execFile, spawn } from "node:child_process";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";
import {
  assertArchivedOwner, assertOwnerSecrecy, coordinateAsViewer, createList,
  expandItem, moveUp, selected, setViewer,
} from "./smoke-lists.mjs";
import { coordinationBarrier, listChecks, runListChecks } from "./staging-profile.mjs";
const exec = promisify(execFile);
let fixture, url, fixtureDir;
test.beforeEach(async ({}, info) => {
  test.setTimeout(120000);
  const legacyOrder = info.title.startsWith("Migrated");
  let command = "go";
  let args = ["test", "./internal/server", "-run", "^TestBrowserFixture$", "-v", "-count=1"];
  if (legacyOrder) {
    fixtureDir = await mkdtemp(join(tmpdir(), "underwraps-browser-"));
    command = join(fixtureDir, "fixture.test");
    await exec("go", ["test", "-c", "-o", command, "./internal/server"], { cwd: ".." });
    args = ["-test.run", "^TestBrowserFixture$", "-test.v"];
  }
  fixture = spawn(command, args, {
    cwd: "..",
    env: { ...process.env, UW_BROWSER_FIXTURE: "1", UW_BROWSER_LEGACY_ORDER: legacyOrder ? "1" : "0" },
    detached: true,
  });
  url = await new Promise((resolve, reject) => {
    let out = "";
    let seeding = false;
    const timer = setTimeout(
      () => reject(Error("fixture startup timed out: " + out)),
      90000,
    );
    fixture.stdout.on("data", (chunk) => {
      out += chunk;
      const legacy = out.match(/FIXTURE_LEGACY=(https:\/\/\S+) ([^\n]+)\n/);
      if (legacy && !seeding) {
        seeding = true;
        exec("go", ["test", "./internal/data", "-run", "^TestOrderMigration$", "-count=1"], {
          cwd: "..",
          env: { ...process.env, UW_TEST_LEGACY_ISSUER: legacy[1], UW_TEST_LEGACY_COPY: legacy[2] },
        }).then(() => fixture.stdin.end("ready\n"), reject);
      }
      const m = out.match(/FIXTURE_URL=(https:\/\/\S+)/);
      if (m) {
        clearTimeout(timer);
        resolve(m[1]);
      }
    });
    fixture.stderr.on("data", (c) => (out += c));
    fixture.on("exit", (code) => {
      clearTimeout(timer);
      reject(Error("fixture exited " + code + ": " + out));
    });
  });
});
test.afterEach(async () => {
  if (fixture?.pid) {
    try {
      process.kill(-fixture.pid, "SIGTERM");
    } catch {}
  }
  if (fixtureDir) await rm(fixtureDir, { recursive: true, force: true });
  fixtureDir = undefined;
});
async function login(page, name) {
  await page.goto(url);
  await page.getByRole("link", { name: "Sign in", exact: true }).click();
  await page.getByRole("link", { name, exact: true }).click();
  await expect(
    page.getByRole("heading", { name: "Wish lists", exact: true }),
  ).toBeVisible();
}
test("Staging list profile checks viewer and manager access when names collide", async ({ browser }) => {
  const ownerContext = await browser.newContext({ ignoreHTTPSErrors: true });
  const viewerContext = await browser.newContext({ ignoreHTTPSErrors: true });
  const otherContext = await browser.newContext({ ignoreHTTPSErrors: true });
  try {
    const owner = await ownerContext.newPage();
    const viewer = await viewerContext.newPage();
    const other = await otherContext.newPage();
    await login(owner, "Third");
    await login(viewer, "Second");
    await login(other, "Owner");
    await expect(owner.getByRole("link", { name: "Administration", exact: true })).toHaveCount(0);
    const admin = await otherContext.newPage();
    await admin.goto(url);
    await admin.getByRole("link", { name: "Administration", exact: true }).click();
    await admin.getByRole("button", { name: "Load accounts", exact: true }).click();
    const ownerSettings = admin.getByRole("form", { name: "Settings for Third" });
    const canShare = ownerSettings.getByLabel("Can share own lists", { exact: true });
    await expect(canShare).not.toBeChecked();
    await canShare.check();
    const [saved] = await Promise.all([
      admin.waitForResponse((response) => new URL(response.url()).pathname === "/api/set_user"),
      ownerSettings.getByRole("button", { name: "Save settings for Third", exact: true }).click(),
    ]);
    expect(saved.ok()).toBe(true);
    const otherSettings = admin.getByRole("form", { name: "Settings for Owner" });
    await otherSettings.getByLabel("Display name", { exact: true }).fill("Second");
    await otherSettings.getByRole("button", { name: "Save settings for Owner", exact: true }).click();
    await expect(admin.getByRole("form", { name: "Settings for Second" })).toHaveCount(2);
    await admin.close();
    const invoked = [];
    const barriers = [];
    const runId = "0123456789abcdef0123456789abcdef";
    const accountId = async (page) => {
      const endpoint = new URL("/api/me", page.url());
      const response = await page.request.post(endpoint.href, { headers: { Origin: endpoint.origin }, data: {} });
      expect(response.ok()).toBe(true);
      return (await response.json()).Account.User.ID;
    };
    const viewerAccount = await accountId(viewer);
    expect(viewerAccount).toMatch(/^[1-9][0-9]*$/);
    expect(viewerAccount).not.toBe(await accountId(other));
    expect(coordinationBarrier).toBe(true);
    const date = new Date();
    date.setUTCDate(date.getUTCDate() + 1);
    const fixtureDate = date.toISOString().slice(0, 10);
    for (const actor of [owner, viewer]) {
      await actor.getByText("Create a list", { exact: true }).click();
      const name = actor.getByLabel("List name", { exact: true });
      const submit = actor.getByRole("button", { name: "Create list", exact: true });
      const lists = actor.getByRole("region", { name: "Lists", exact: true });
      for (let index = 0; index < 20; index++) {
        await name.fill(`Earlier list ${index}`);
        await actor.getByLabel("Occasion date", { exact: true }).fill(fixtureDate);
        await submit.click();
        await expect(lists.getByRole("link")).toHaveCount(index + 1);
        await expect(submit).toBeEnabled();
      }
      await actor.getByText("Create a list", { exact: true }).click();
      await expect(lists.getByRole("button", { name: "More lists" })).toBeEnabled();
    }
    const result = await runListChecks({
      owner, viewer, runId,
      fixtureDate,
      check: async (name, run) => {
        invoked.push(name);
        return run();
      },
      coordination: async (binding, coordinate) => {
        barriers.push(binding);
        expect(invoked.slice(-4)).toEqual([
          "list_share_save", "list_share_viewer_access", "list_share_viewer_readonly", "viewer_coordination",
        ]);
        expect(binding).toEqual({ run: runId, list: new URL(owner.url()).searchParams.get("list"), viewerAccount });
        expect(new URL(viewer.url()).searchParams.get("list")).toBe(binding.list);
        const wish = viewer.getByRole("article", { name: "Top smoke wish", exact: true });
        const surprise = viewer.getByRole("article", { name: `Hidden smoke gift ${runId}`, exact: true });
        await expect(wish.getByRole("button", { name: "Mark bought", exact: true })).toBeVisible();
        await expect(surprise).toHaveCount(0);
        await coordinate();
        await expect(wish.getByText("Bought by you", { exact: true })).toBeVisible();
        await expect(surprise).toBeVisible();
      },
    });
    expect(invoked).toEqual(["fetcher_host_only_log", ...listChecks]);
    expect(barriers).toEqual([{ run: runId, list: result.list, viewerAccount }]);
    expect(new URL(viewer.url()).searchParams.get("list")).toBe(result.list);
    await other.reload();
    await expect(other.getByRole("heading", { name: "Wish lists", exact: true })).toBeVisible();
    await expect(other.getByText("Smoke 0123456789abcdef0123456789abcdef", { exact: true })).toHaveCount(0);
    await expect(other.getByText("Sharing smoke 0123456789abcdef0123456789abcdef", { exact: true })).toHaveCount(0);
  } finally {
    await ownerContext.close();
    await viewerContext.close();
    await otherContext.close();
  }
});
async function add(page, name, price = "$12", quantity = 1) {
  await page.getByRole("button", { name: "Add item", exact: true }).click();
  const form = page.getByRole("form", { name: "Item details" });
  await form.getByLabel("Name", { exact: true }).fill(name);
  await expect(form.getByLabel("Priority", { exact: true })).toHaveCount(0);
  await form
    .getByLabel("Link", { exact: true })
    .fill("https://shop.example.invalid/item");
  await form.getByLabel("Price", { exact: true }).fill(price);
  await form.getByLabel("Quantity", { exact: true }).fill(String(quantity));
  await form.getByLabel("Note", { exact: true }).fill("Manual fixture fields");
  await form
    .getByLabel("Image", { exact: true })
    .fill("https://images.example.invalid/item.png");
  await form.getByRole("button", { name: "Save item", exact: true }).click();
  await expect(form).toHaveCount(0);
}
test("Migrated requests retain order and only the owner can drag them", async ({ browser }) => {
  const ownerContext = await browser.newContext({ ignoreHTTPSErrors: true, hasTouch: true, viewport: { width: 390, height: 844 } });
  const viewerContext = await browser.newContext({ ignoreHTTPSErrors: true });
  try {
    const owner = await ownerContext.newPage();
    const viewer = await viewerContext.newPage();
    await login(owner, "Owner");
    await open(owner, "Legacy ordering");
    const rows = selected(owner).getByRole("article");
    const expectOrder = async (names) => {
      await expect.poll(() => rows.evaluateAll((elements) => elements.map((element) => element.getAttribute("aria-label")))).toEqual(names);
    };
    await expectOrder(["Top wish", "First in tie", "Second in tie", "Last wish"]);
    await expect(selected(owner)).not.toContainText(/Bought by|Hidden wish|Priority/);
    const handle = await rows.nth(2).locator(".order-handle").boundingBox();
    const first = await rows.first().boundingBox();
    await owner.mouse.move(handle.x + 24, handle.y + 24);
    await owner.mouse.down();
    await owner.mouse.move(first.x + 90, first.y + 8, { steps: 8 });
    await owner.mouse.up();
    await expectOrder(["Second in tie", "Top wish", "First in tie", "Last wish"]);

    const firstHandle = await rows.first().locator(".order-handle").boundingBox();
    const secondRow = await rows.nth(1).boundingBox();
    const touch = await ownerContext.newCDPSession(owner);
    await touch.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x: firstHandle.x + 24, y: firstHandle.y + 24 }] });
    await touch.send("Input.dispatchTouchEvent", { type: "touchMove", touchPoints: [{ x: secondRow.x + 90, y: secondRow.y + secondRow.height - 5 }] });
    await touch.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    await expectOrder(["Top wish", "Second in tie", "First in tie", "Last wish"]);
    await owner.reload();
    await expectOrder(["Top wish", "Second in tie", "First in tie", "Last wish"]);

    await login(viewer, "Second");
    await open(viewer, "Legacy ordering");
    await expect(selected(viewer).locator(".order-handle")).toHaveCount(0);
    await expect(selected(viewer).getByRole("article").first()).toHaveAttribute("aria-label", "Top wish");
    await expect(selected(viewer)).toContainText("Bought by you");
    await expect(selected(viewer)).toContainText("Hidden wish");
    await expect(selected(owner)).not.toContainText(/Bought by|Hidden wish|Priority/);
  } finally {
    await ownerContext.close();
    await viewerContext.close();
  }
});
async function open(page, name) {
  if (!new URL(page.url()).searchParams.has("list")) {
    await page
      .getByRole("link")
      .filter({ has: page.getByText(name, { exact: true }) })
      .click();
  }
  await expect(
    selected(page).getByRole("heading", { name, exact: true }),
  ).toBeVisible();
}
async function openSharing(page) {
  await page.getByText("Sharing", { exact: true }).click();
  await expect(
    page.getByRole("region", { name: "Who can see this" }),
  ).toBeVisible();
}
test("Link-first add is explicit, owner-only and leaves the form editable", async ({ browser }) => {
  const contexts = await Promise.all([0, 1].map(() => browser.newContext({ ignoreHTTPSErrors: true })));
  try {
    const [owner, manager] = await Promise.all(contexts.map((context) => context.newPage()));
    let enabled = false;
    for (const page of [owner, manager]) {
      await page.route("**/api/me", async (route) => {
        const response = await route.fetch();
        if (!response.ok()) return route.fulfill({ response });
        const account = await response.json();
        await route.fulfill({ response, json: { ...account, ProductPreview: enabled } });
      });
    }
    const listName = "Preview fixture";
    await login(owner, "Owner");
    await owner.getByText("Create a list", { exact: true }).click();
    await owner.getByLabel("List name", { exact: true }).fill(listName);
    const date = new Date();
    date.setUTCDate(date.getUTCDate() + 2);
    await owner.getByLabel("Occasion date", { exact: true }).fill(date.toISOString().slice(0, 10));
    await owner.getByRole("button", { name: "Create list", exact: true }).click();
    await open(owner, listName);
    const sheet = owner.getByRole("dialog", { name: "Add item from a link" });
    const form = owner.getByRole("form", { name: "Item details" });
    const fill = sheet.getByRole("button", { name: "Add", exact: true });
    const productLink = sheet.getByLabel("Product link");
    const example = "https://shop.example.invalid/item";
    const tracked = `${example}?variant=blue&utm_source=fixture#details`;
    const clean = `${example}?variant=blue#details`;
    const addItem = owner.getByRole("button", { name: "Add item", exact: true });
    await addItem.click();
    await expect(form).toBeVisible();
    await expect(sheet).toHaveCount(0);
    enabled = true;
    await owner.reload();
    await addItem.click();
    const link = form.getByLabel("Link", { exact: true });
    const name = form.getByLabel("Name", { exact: true });
    const price = form.getByLabel("Price", { exact: true });
    await expect(fill).toBeDisabled();
    await expect(form).toHaveCount(0);
    let calls = 0;
    await owner.route("**/api/product_preview", async (route) => {
      calls++;
      if (calls <= 3) {
        expect(route.request().postDataJSON()).toEqual({
          list: new URL(owner.url()).searchParams.get("list"),
          url: calls === 1 ? tracked : example,
        });
        await route.fulfill({ json: { link: calls === 1 ? clean : example, name: "Supplier title", price: "USD 12", image_token: "fixture-token", image_preview: "fixture-preview" } });
      } else {
        await route.fulfill({ status: 502, json: { error: "Could not preview this link." } });
      }
    });
    await productLink.fill(example);
    await sheet.getByRole("button", { name: "Add manually" }).click();
    await expect(link).toHaveValue(example);
    expect(calls).toBe(0);
    await form.getByRole("button", { name: "Cancel" }).click();
    await addItem.click();
    await productLink.fill(tracked);
    await fill.click();
    await expect(link).toHaveValue(clean);
    await expect(price).toHaveValue("USD 12");
    await expect(name).toHaveValue("Supplier title");
    await name.fill("My title");
    const image = form.getByRole("img", { name: "Product image preview" });
    await expect(image).toHaveAttribute("src", /^\/product-images\/\d+\/draft-fixture-preview$/);
    await expect(form.getByText("Replace image by uploading a file or using an image URL.")).toBeVisible();
    await expect(form.getByLabel("Image URL", { exact: true })).toBeVisible();
    await expect(form.getByRole("checkbox")).toHaveCount(0);
    await expect(selected(owner).getByRole("article")).toHaveCount(0);
    await owner.route("**/api/product_image_upload/*", async (route) => {
      expect(route.request().headers()["content-type"]).toBe("application/octet-stream");
      expect(route.request().headers()["x-csrf-token"]).toBeTruthy();
      await route.fulfill({ json: { image_token: "fixture-upload", image_preview: "fixture-upload-preview" } });
    }, { times: 1 });
    await form.getByLabel("Upload image", { exact: true }).setInputFiles({
      name: "fixture.png", mimeType: "image/png", buffer: Buffer.from("mocked by fixture"),
    });
    await expect(image).toHaveAttribute("src", /^\/product-images\/\d+\/draft-fixture-upload-preview$/);
    const imageURL = form.getByLabel("Image URL", { exact: true });
    const useImageURL = form.getByRole("button", { name: "Use image URL" });
    const replacement = "https://images.example.invalid/photo.png";
    await owner.route("**/api/product_image_url", async (route) => {
      expect(route.request().headers()["x-csrf-token"]).toBeTruthy();
      expect(route.request().postDataJSON()).toEqual({ list: expect.stringMatching(/^\d+$/), url: replacement });
      await route.fulfill({ status: 502, json: { error: "Could not copy this image." } });
    }, { times: 1 });
    await imageURL.fill(replacement);
    await useImageURL.click();
    await expect(form.getByText("Could not copy this image.")).toBeVisible();
    await expect(image).toHaveAttribute("src", /^\/product-images\/\d+\/draft-fixture-upload-preview$/);
    await owner.route("**/api/product_image_url", (route) =>
      route.fulfill({ json: { image_token: "fixture-copy", image_preview: "fixture-copy-preview" } }), { times: 1 });
    await imageURL.press("Enter");
    await expect(image).toHaveAttribute("src", /^\/product-images\/\d+\/draft-fixture-copy-preview$/);
    await expect(imageURL).toHaveValue("");
    await link.fill("https://shop.example.invalid/other");
    await expect(image).toHaveCount(1);
    await link.fill(clean);
    const save = form.getByRole("button", { name: "Save item", exact: true });
    async function saveAndReadSubmission(itemName) {
      const [submission] = await Promise.all([
        owner.waitForRequest("**/api/add_request"),
        save.click(),
      ]);
      await expect(selected(owner).getByRole("article", { name: itemName, exact: true })).toBeVisible();
      return submission.postDataJSON();
    }
    let imageSubmission;
    await owner.route("**/api/add_request", async (route) => {
      const payload = route.request().postDataJSON();
      imageSubmission = payload.image_token;
      delete payload.image_token;
      await route.continue({ postData: JSON.stringify(payload) });
    }, { times: 1 });
    const previewSubmission = await saveAndReadSubmission("My title");
    expect(previewSubmission.request.Link).toBe(clean);
    expect(imageSubmission).toBe("fixture-copy");

    await addItem.click();
    await productLink.fill(example);
    await fill.click();
    const imageCopyURL = "**/api/product_image_url";
    const delayedCopy = Promise.withResolvers();
    await owner.route(imageCopyURL, async (route) => {
      await delayedCopy.promise;
      if (!route.request().failure()) {
        await route.fulfill({ json: { image_token: "late-copy", image_preview: "late-preview" } });
      }
    }, { times: 1 });
    try {
      await imageURL.fill(replacement);
      const [copy] = await Promise.all([owner.waitForRequest(imageCopyURL), useImageURL.click()]);
      await expect(form.getByText("Copying image…")).toBeVisible();
      const [failure] = await Promise.all([
        owner.waitForEvent("requestfailed", { predicate: (failed) => failed === copy, timeout: 5000 }),
        form.getByRole("button", { name: "Remove image" }).click(),
      ]);
      expect(failure.failure().errorText).toBe("net::ERR_ABORTED");
    } finally {
      delayedCopy.resolve();
    }
    await expect(image).toHaveCount(0);
    await name.fill("No image");
    const removed = await saveAndReadSubmission("No image");
    expect(removed).not.toHaveProperty("image_token");
    expect(removed.request.Image).toBe("");

    await addItem.click();
    await productLink.fill(example);
    await fill.click();
    await link.fill("https://shop.example.invalid/other");
    await expect(image).toHaveCount(0);
    await form.getByRole("button", { name: "Cancel" }).click();

    await addItem.click();
    await productLink.fill("https://shop.example.invalid/other");
    await fill.click();
    await expect(form.getByRole("status")).toHaveText("Could not preview this link.");
    await expect(link).toHaveValue("https://shop.example.invalid/other");
    await name.fill("Edited link");
    const manual = await saveAndReadSubmission("Edited link");
    expect(manual).not.toHaveProperty("image_token");
    expect(manual.request.Link).toBe("https://shop.example.invalid/other");
    expect(calls).toBe(4);
    await login(manager, "Second");
    await open(manager, listName);
    await manager.getByRole("button", { name: "Add a surprise", exact: true }).click();
    await expect(manager.getByRole("dialog", { name: "Add item from a link" })).toHaveCount(0);
    await expect(manager.getByLabel("Upload image", { exact: true })).toHaveCount(0);
  } finally {
    await Promise.all(contexts.map((context) => context.close()));
  }
});
for (const dismissal of ["Cancel", "Escape"]) {
  test(`${dismissal} discards a delayed product preview`, async ({ page }) => {
    await page.route("**/api/me", async (route) => {
      const response = await route.fetch();
      if (!response.ok()) return route.fulfill({ response });
      const account = await response.json();
      await route.fulfill({ response, json: { ...account, ProductPreview: true } });
    });
    await login(page, "Owner");
    const listName = "Delayed preview fixture";
    await page.getByText("Create a list", { exact: true }).click();
    await page.getByLabel("List name", { exact: true }).fill(listName);
    const date = new Date();
    date.setUTCDate(date.getUTCDate() + 2);
    await page.getByLabel("Occasion date", { exact: true }).fill(date.toISOString().slice(0, 10));
    await page.getByRole("button", { name: "Create list", exact: true }).click();
    await open(page, listName);

    const preview = Promise.withResolvers();
    await page.route("**/api/product_preview", (route) => preview.resolve(route), { times: 1 });
    const sheet = page.getByRole("dialog", { name: "Add item from a link", includeHidden: true });
    const form = page.getByRole("form", { name: "Item details" });
    await page.getByRole("button", { name: "Add item", exact: true }).click();
    await sheet.getByLabel("Product link").fill("https://shop.example.invalid/item");
    await sheet.getByRole("button", { name: "Add", exact: true }).click();
    const route = await preview.promise;
    await expect(sheet.getByRole("button", { name: "Looking up link…" })).toBeDisabled();
    await expect(form).toHaveCount(0);

    const failed = page.waitForEvent("requestfailed", { predicate: (request) => request === route.request() });
    if (dismissal === "Cancel") {
      await sheet.getByRole("button", { name: "Cancel", exact: true }).click();
    } else {
      await page.keyboard.press("Escape");
    }
    await expect(sheet).toHaveCount(0);
    await route.fulfill({ json: { name: "Late product", price: "USD 12" } });
    expect((await failed).failure().errorText).toBe("net::ERR_ABORTED");
    await expect(form).toHaveCount(0);
  });
}

test("long unbroken content wraps in both phone caller views", async ({
  browser,
}) => {
  const contexts = await Promise.all(
    [0, 1].map(() =>
      browser.newContext({
        ignoreHTTPSErrors: true,
        viewport: { width: 390, height: 844 },
      }),
    ),
  );
  try {
    const [owner, member] = await Promise.all(contexts.map((c) => c.newPage()));
    await login(owner, "Owner");
    const listName = "L".repeat(200);
    const itemName = "W".repeat(300);
    const price = "9".repeat(100);
    const date = new Date();
    date.setUTCDate(date.getUTCDate() + 2);
    await owner.getByText("Create a list", { exact: true }).click();
    const form = owner.locator("details").filter({
      has: owner.getByText("Create a list", { exact: true }),
    });
    await form.getByLabel("List name", { exact: true }).fill(listName);
    await form
      .getByLabel("Occasion date", { exact: true })
      .fill(date.toISOString().slice(0, 10));
    await form
      .getByRole("button", { name: "Create list", exact: true })
      .click();
    await open(owner, listName);
    await add(owner, itemName, price);
    await expect(
      owner.getByRole("article", { name: itemName, exact: true }),
    ).toContainText(price);
    await member.goto(owner.url());
    await member.getByRole("link", { name: "Sign in", exact: true }).click();
    await member.getByRole("link", { name: "Second", exact: true }).click();
    await expect(member).toHaveURL(owner.url());
    for (const page of [owner, member]) {
      await page.reload();
      await expect(page.getByText(listName, { exact: true })).toBeVisible();
      await expect
        .poll(() =>
          page.evaluate(
            () => document.documentElement.scrollWidth <= innerWidth,
          ),
        )
        .toBe(true);
      await open(page, listName);
      const item = page.getByRole("article", { name: itemName, exact: true });
      await expect(item.getByText(itemName, { exact: true })).toBeVisible();
      await expect(item).toContainText(price);
      await expect(item.locator(".item-meta")).toHaveText("Manual fixture fields");
      await expect(item.locator(".item-extra").getByText("Manual fixture fields")).toBeHidden();
      await expandItem(page, itemName);
      await expect(item.locator(".item-extra").getByText("Manual fixture fields")).toBeVisible();
      await expect
        .poll(() =>
          page.evaluate(
            () => document.documentElement.scrollWidth <= innerWidth,
          ),
        )
        .toBe(true);
      for (const control of await item.getByRole("button").all()) {
        const box = await control.boundingBox();
        expect(box.x).toBeGreaterThanOrEqual(0);
        expect(box.x + box.width).toBeLessThanOrEqual(390);
      }
    }
  } finally {
    await Promise.all(contexts.map((c) => c.close()));
  }
});

test("ranks gifts in one column and filters without renumbering at both widths", async ({ page, browser }) => {
  await login(page, "Owner");
  await page.getByText("Create a list", { exact: true }).click();
  await page.getByLabel("List name", { exact: true }).fill("Birthday");
  const future = new Date();
  future.setUTCDate(future.getUTCDate() + 2);
  await page
    .getByLabel("Occasion date", { exact: true })
    .fill(future.toISOString().slice(0, 10));
  await page.getByRole("button", { name: "Create list", exact: true }).click();
  await open(page, "Birthday");
  await expect(page).toHaveURL(/\?list=\d+$/);
  const deepLink = page.url();
  const names = ["Headphones", "Bike helmet", "Building set", "Art markers", "Hoodie"];
  for (const [index, name] of names.entries()) {
    await add(page, name, "$12", index === 2 ? 2 : 1);
    if (index === 2) {
      await expect(selected(page).getByRole("region", { name: "Most wanted" }).getByRole("article")).toHaveCount(3);
      await expect(selected(page).getByRole("region", { name: "Also on the list" })).toHaveCount(0);
    }
  }

  await page.goto(deepLink);
  await expect(
    page.getByRole("region", { name: "Lists", exact: true }),
  ).toHaveCount(0);
  const memberContext = await browser.newContext({ ignoreHTTPSErrors: true });
  try {
    const member = await memberContext.newPage();
    await login(member, "Second");
    await member.goto(deepLink);
    const hoodie = selected(member).getByRole("article", { name: "Hoodie" });
    for (const width of [390, 1440]) {
      for (const view of [page, member]) {
        await view.setViewportSize({ width, height: 900 });
        const list = selected(view);
        const rows = list.getByRole("article");
        await expect(rows).toHaveCount(5);
        for (const [index, name] of names.entries()) {
          await expect(rows.nth(index)).toHaveAttribute("aria-label", name);
        }
        const boxes = await Promise.all((await rows.all()).map((row) => row.boundingBox()));
        for (const [index, box] of boxes.entries()) {
          expect(box.x).toBe(boxes[0].x);
          if (index > 0) expect(box.y).toBeGreaterThan(boxes[index - 1].y);
        }
        expect((await list.boundingBox()).width).toBeLessThanOrEqual(720);
        await expect(list.getByRole("region", { name: "Most wanted" }).getByRole("article")).toHaveCount(3);
        await expect(list.getByRole("region", { name: "Also on the list" }).getByRole("article")).toHaveCount(2);
        await expect(list.getByRole("article", { name: "Building set" }).locator(".item-meta"))
          .toHaveText("Wants 2 · Manual fixture fields");
      }
      const filters = member.getByRole("group", { name: "Filter gifts" });
      await filters.getByRole("button", { name: "Bought", exact: true }).click();
      await expect(member.getByText("Nothing here with this filter.")).toBeVisible();
      await filters.getByRole("button", { name: "Still available" }).click();
      await expect(hoodie.locator(".order-status")).toHaveText("5 of 5");
      await hoodie.getByRole("button", { name: "Mark bought" }).click();
      await expect(hoodie).toHaveCount(0);
      await filters.getByRole("button", { name: "Bought", exact: true }).click();
      await expect(filters.getByRole("button", { name: "Bought", exact: true })).toHaveAttribute("aria-pressed", "true");
      await expect(selected(member).getByRole("article")).toHaveCount(1);
      await expect(hoodie.locator(".order-status")).toHaveText("5 of 5");
      await expect(hoodie.locator("s")).toHaveText("Hoodie");
      await expect(hoodie.getByText("Bought by you")).toBeVisible();
      await expect(selected(member)).toContainText("1 of 5 bought");
      await page.reload();
      await expect(selected(page)).toContainText("Your list");
      await expect(selected(page)).not.toContainText(/bought|surprise/i);
      await expect(selected(page).locator(".gift-filters, .bought-pill, s")).toHaveCount(0);
      await expandItem(member, "Hoodie");
      await hoodie.getByRole("button", { name: "Release claim" }).click();
      await expect(hoodie).toHaveCount(0);
      await filters.getByRole("button", { name: "All", exact: true }).click();
      await expect(hoodie.locator(".order-status")).toHaveText("5 of 5");
    }

    const markers = selected(page).getByRole("article", { name: "Art markers" });
    const moveUp = markers.getByRole("button", { name: "Move up: Art markers" });
    const moveDown = markers.getByRole("button", { name: "Move down: Art markers" });
    await expect(markers.locator(".order-status")).toHaveText("4 of 5");
    await moveUp.focus();
    await page.keyboard.press("Enter");
    await expect(markers.locator(".order-status")).toHaveText("3 of 5");
    await expect(selected(page).getByRole("region", { name: "Most wanted" }).getByRole("article", { name: "Art markers" })).toBeVisible();
    await expect(moveUp).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(markers.locator(".order-status")).toHaveText("2 of 5");
    await expect(moveUp).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(markers.locator(".order-status")).toHaveText("1 of 5");
    await expect(moveUp).toBeDisabled();
    await expect(moveDown).toBeFocused();

    for (let index = 6; index <= 21; index++) await add(page, `Wish ${index}`);
    const boundaryItem = selected(page).getByRole("article", { name: "Wish 20", exact: true });
    await expect(boundaryItem.locator(".order-status")).toHaveText("20 of 21");
    await boundaryItem.getByRole("button", { name: "Move down: Wish 20" }).focus();
    await page.keyboard.press("Enter");
    await expect(boundaryItem.locator(".order-status")).toHaveText("21 of 21");
    await expect(boundaryItem.getByRole("button", { name: "Move up: Wish 20" })).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(boundaryItem.locator(".order-status")).toHaveText("20 of 21");
    await expect(boundaryItem.getByRole("button", { name: "Move up: Wish 20" })).toBeFocused();
  } finally {
    await memberContext.close();
  }
});

test("phone owner and second person preserve secrecy through coordination and archive", async ({
  browser,
}) => {
  const a = await browser.newContext({
      ignoreHTTPSErrors: true,
      viewport: { width: 390, height: 844 },
    }),
    b = await browser.newContext({
      ignoreHTTPSErrors: true,
      viewport: { width: 390, height: 844 },
    });
  const owner = await a.newPage(),
    second = await b.newPage();
  let remoteRequests = [];
  owner.on("request", (r) => {
    if (
      r.url().includes("shop.example.invalid") ||
      r.url().includes("images.example.invalid")
    )
      remoteRequests.push(r.url());
  });
  await login(owner, "Owner");
  const future = new Date();
  future.setUTCDate(future.getUTCDate() + 2);
  const date = future.toISOString().slice(0, 10);
  for (const name of ["Fixture celebration", "Another occasion"]) {
    await createList(owner, name, date);
  }
  await open(owner, "Fixture celebration");
  const deepLink = owner.url();
  await expect(selected(owner)).toContainText("Your list");
  await expect(
    owner.getByRole("region", { name: "Lists", exact: true }),
  ).toHaveCount(0);
  await expect(owner.getByText("Create a list", { exact: true })).toHaveCount(
    0,
  );
  await owner.goBack();
  await expect(
    owner.getByRole("heading", { name: "Wish lists", exact: true }),
  ).toBeVisible();
  await owner.goForward();
  await expect(owner).toHaveURL(deepLink);
  await open(owner, "Fixture celebration");
  await add(owner, "Lower wish");
  await add(owner, "Top wish");
  await moveUp(owner, "Top wish");
  await login(second, "Second");
  await expect(
    second.getByRole("link").filter({ hasText: "Fixture celebration" }),
  ).toContainText("· Owner");
  await second.goto(deepLink);
  await expect(selected(second)).toContainText("Owner’s list");
  await expect(
    second.getByRole("region", { name: "Who can see this" }),
  ).toBeHidden();
  await expect(selected(second).getByRole("article").first()).toHaveAttribute(
    "aria-label",
    "Top wish",
  );
  await coordinateAsViewer(second, "Top wish", "HIDDEN PRESENT");
  let ownerBodies = [];
  owner.on("response", async (r) => {
    if (r.url().includes("/api/")) {
      try {
        ownerBodies.push(await r.text());
      } catch {}
    }
  });
  await owner.reload();
  await assertOwnerSecrecy(owner, "Fixture celebration", ["Top wish", "Lower wish"], "HIDDEN PRESENT");
  // A claimed and an unclaimed request expose identical owner controls and deleted-item fields.
  for (const name of ["Top wish", "Lower wish"]) {
    await expandItem(owner, name);
    await owner
      .getByRole("article", { name, exact: true })
      .getByRole("button", { name: "Delete", exact: true })
      .click();
    await expect(owner.getByRole("article", { name, exact: true })).toHaveCount(
      0,
    );
  }
  // Check the member projection while both requests are still deleted.
  await second.reload();
  await open(second, "Fixture celebration");
  const removed = second.getByRole("article", {
    name: "Top wish",
    exact: true,
  });
  await expect(removed).toContainText("Removed by owner");
  await expect(removed).toContainText("Bought by you");
  await expect(
    second.getByRole("article", { name: "Lower wish", exact: true }),
  ).toHaveCount(0);
  await expect(selected(second).getByRole("article")).toHaveCount(2);
  await owner
    .getByRole("button", { name: "Deleted items", exact: true })
    .click();
  await expect(selected(owner).getByRole("article")).toHaveCount(2);
  for (const name of ["Top wish", "Lower wish"]) {
    await expandItem(owner, name);
    await owner
      .getByRole("article", { name, exact: true })
      .getByRole("button", { name: "Restore", exact: true })
      .click();
    await expect(owner.getByRole("article", { name, exact: true })).toHaveCount(
      0,
    );
  }
  await owner
    .getByRole("button", { name: "Requested items", exact: true })
    .click();
  await expect(selected(owner).getByRole("article")).toHaveCount(2);
  await second.reload();
  await open(second, "Fixture celebration");
  await expect(
    second.getByText("Bought by you", { exact: true }),
  ).toBeVisible();
  await expect(
    second.getByRole("article", { name: "HIDDEN PRESENT" }),
  ).toBeVisible();
  await expect(selected(second)).not.toContainText("Removed by owner");
  await expect(
    second.getByRole("article", { name: "Lower wish", exact: true }),
  ).toBeVisible();
  await expect(selected(second).getByRole("article")).toHaveCount(3);
  await owner.request.post(url + "/fixture/advance");
  await owner.getByRole("link", { name: "Wish lists" }).click();
  await owner.getByRole("link", { name: "Archive", exact: true }).click();
  await open(owner, "Fixture celebration");
  await assertArchivedOwner(owner, "Fixture celebration");
  await expect(selected(owner).getByRole("article")).toHaveCount(2);
  const archivedLink = owner.url();
  await b.clearCookies();
  await second.goto(archivedLink);
  await second.getByRole("link", { name: "Sign in", exact: true }).click();
  await second.getByRole("link", { name: "Second", exact: true }).click();
  await expect(second).toHaveURL(archivedLink);
  await open(second, "Fixture celebration");
  await expect(selected(second)).toContainText("Read only");
  await expect(
    second.getByRole("article", { name: "HIDDEN PRESENT" }),
  ).toBeVisible();
  await expect(
    second.getByText("Bought by you", { exact: true }),
  ).toBeVisible();
  await expect(
    selected(second).getByRole("button", { name: "Mark bought", exact: true }),
  ).toHaveCount(0);
  await second.getByRole("link", { name: "Archived lists" }).click();
  await expect(second).toHaveURL(`${url}/?archive=1`);
  await expect(
    second.getByRole("heading", { name: "Archived lists" }),
  ).toBeVisible();
  await expect(owner.locator("body")).not.toContainText("HIDDEN PRESENT");
  await expect(owner.locator("body")).not.toContainText("Bought by");
  expect(ownerBodies.length).toBeGreaterThan(0);
  for (const body of ownerBodies) {
    expect(body).not.toMatch(/Buyer|Surprise|Creator|HIDDEN PRESENT/);
  }
  expect(remoteRequests).toEqual([]);
  expect(
    await owner.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  ).toBe(true);
  await a.close();
  await b.close();
});

test.afterEach(async ({ browser }, info) => {
  if (info.status !== info.expectedStatus) {
    let n = 0;
    for (const c of browser.contexts()) {
      for (const p of c.pages()) {
        await p
          .screenshot({ path: info.outputPath(`failure-${n++}.png`) })
          .catch(() => {});
      }
    }
  }
});

test("default managers recover a list created before setup", async ({
  browser,
}) => {
  const contexts = await Promise.all(
    [0, 1, 2].map(() => browser.newContext({ ignoreHTTPSErrors: true })),
  );
  try {
    const [owner, manager, admin] = await Promise.all(
      contexts.map((c) => c.newPage()),
    );
    await login(owner, "Third");
    await login(manager, "Second");
    await login(admin, "Owner");
    await owner.getByText("Create a list", { exact: true }).click();
    const create = owner
      .locator("details")
      .filter({ has: owner.getByText("Create a list", { exact: true }) });
    await create
      .getByLabel("List name", { exact: true })
      .fill("Private celebration");
    const date = new Date();
    date.setUTCDate(date.getUTCDate() + 2);
    await create
      .getByLabel("Occasion date", { exact: true })
      .fill(date.toISOString().slice(0, 10));
    await create
      .getByRole("button", { name: "Create list", exact: true })
      .click();
    await open(owner, "Private celebration");
    await openSharing(owner);
    const ownerSharing = owner.getByRole("region", {
      name: "Who can see this",
      exact: true,
    });
    await expect(ownerSharing).toContainText(
      "Only a sharing manager can share this list, and none is set.",
    );
    await expect(manager.getByText("No lists here yet.")).toBeVisible();
    await admin
      .getByRole("link", { name: "Administration", exact: true })
      .click();
    await expect(
      admin.getByRole("region", { name: "Lists", exact: true }),
    ).toHaveCount(0);
    await admin
      .getByRole("button", { name: "Load accounts", exact: true })
      .click();
    const settings = admin.getByRole("form", {
      name: "Settings for Third",
      exact: true,
    });
    await expect(settings).toContainText("Active lists nobody can share: 1");
    await expect(
      settings.getByRole("checkbox", { name: "Owner", exact: true }),
    ).toHaveCount(0);
    await settings
      .getByRole("checkbox", { name: "Second", exact: true })
      .check();
    await settings
      .getByRole("button", { name: "Save settings for Third", exact: true })
      .click();
    await expect(settings).toContainText("Active lists nobody can share: 0");
    await expect(
      admin.getByText("Private celebration", { exact: true }),
    ).toHaveCount(0);
    await owner.reload();
    await open(owner, "Private celebration");
    await openSharing(owner);
    await expect(ownerSharing).toContainText("Sharing is read only.");
    await expect(ownerSharing).toContainText("Second · Sharing manager");
    await expect(
      ownerSharing.getByRole("button", { name: "Save sharing" }),
    ).toHaveCount(0);
    await manager.reload();
    await open(manager, "Private celebration");
    await openSharing(manager);
    await setViewer(manager, "Owner");
    await admin.getByRole("link", { name: "Wish lists" }).click();
    await open(admin, "Private celebration");
    await openSharing(admin);
    await expect(
      admin.getByRole("region", { name: "Who can see this" }),
    ).toContainText("Sharing is read only.");
    await manager
      .getByLabel("Access for Owner", { exact: true })
      .selectOption("");
    await manager
      .getByRole("button", { name: "Save sharing", exact: true })
      .click();
    await expect(
      manager.getByRole("button", { name: "Save sharing", exact: true }),
    ).toBeEnabled();
    await admin.reload();
    await expect(admin.getByRole("alert")).toHaveText("not found");
    await expect(selected(admin)).toHaveCount(0);
    await expect(
      admin.getByText("Private celebration", { exact: true }),
    ).toHaveCount(0);
    await manager
      .getByLabel("Access for Second (you)", { exact: true })
      .selectOption("");
    await manager
      .getByRole("button", { name: "Save sharing", exact: true })
      .click();
    await expect(manager.getByRole("alert")).toHaveText("invalid input");
    await owner.reload();
    await open(owner, "Private celebration");
    await openSharing(owner);
    await expect(
      owner.getByRole("region", { name: "Who can see this" }),
    ).not.toContainText("Owner · Viewer");

    await admin.getByRole("link", { name: "Wish lists" }).click();
    await admin.getByRole("link", { name: "Administration" }).click();
    await admin.getByRole("button", { name: "Load accounts" }).click();
    const ownSettings = admin.getByRole("form", {
      name: "Settings for Owner",
      exact: true,
    });
    await ownSettings
      .getByRole("textbox", { name: "Display name", exact: true })
      .fill("Second");
    await ownSettings
      .getByRole("button", { name: "Save settings for Owner" })
      .click();
    await expect(
      admin.getByRole("form", { name: "Settings for Second", exact: true }),
    ).toHaveCount(2);
    const listOwnerSettings = admin.getByRole("form", {
      name: "Settings for Third",
      exact: true,
    });
    await listOwnerSettings
      .getByRole("textbox", { name: "Display name", exact: true })
      .fill("Second");
    await listOwnerSettings
      .getByRole("button", { name: "Save settings for Third" })
      .click();
    await expect(
      admin.getByRole("form", { name: "Settings for Second", exact: true }),
    ).toHaveCount(3);
    await manager.getByRole("button", { name: "Close sharing", exact: true }).click();
    await manager.getByRole("link", { name: "Wish lists" }).click();
    const card = manager
      .getByRole("link")
      .filter({ hasText: "Private celebration" });
    await expect(card).toHaveText(/· Second \(account \d+\)$/);
    const ownerLabel = (await card.textContent()).match(
      /Second \(account \d+\)$/,
    )[0];
    await open(manager, "Private celebration");
    await expect(selected(manager)).toContainText(`${ownerLabel}’s list`);
    await openSharing(manager);
    await expect(
      manager.getByLabel("Access for Second (you)", { exact: true }),
    ).toHaveValue("manager");
    const otherAccount = manager.getByLabel(
      /^Access for Second \(account \d+\)$/,
    );
    await expect(otherAccount).toHaveValue("");
    await expect(otherAccount).not.toHaveAccessibleName(
      `Access for ${ownerLabel}`,
    );
  } finally {
    await Promise.all(contexts.map((c) => c.close()));
  }
});
