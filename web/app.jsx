import React, { useEffect, useLayoutEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import "./style.css";
let csrf = "";
async function api(op, args = {}, signal) {
  const r = await fetch("/api/" + op, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-CSRF-Token": csrf },
    body: JSON.stringify(args),
    signal,
  });
  const v = await r.json();
  if (!r.ok) throw Error(v.error);
  return v;
}
const empty = {
  Name: "",
  Link: "",
  Price: "",
  Note: "",
  Image: "",
  Quantity: 1,
};
const mostWantedCount = 3;
const giftFilters = [["", "All"], ["available", "Still available"], ["bought", "Bought"]];
function safeLink(value) {
  try {
    const u = new URL(value);
    return ["https:", "http:"].includes(u.protocol) &&
      !u.username &&
      !u.password
      ? u.href
      : null;
  } catch {
    return null;
  }
}
const params = new URLSearchParams(location.search);
const listID = params.get("list");
const adminScreen = !listID && params.get("screen") === "admin";
const archive = params.get("archive") === "1";
const home = archive ? "/?archive=1" : "/";
const signInReturnKey = "signInListReturn";
const listURL = (id, archived) => `/?list=${id}${archived ? "&archive=1" : ""}`;

function ProductImagePicker({ list, hasImage, onImage }) {
  const pending = useRef(null);
  const fileInput = useRef(null);
  const [busy, setBusy] = useState(false);
  const [imageURL, setImageURL] = useState("");
  const [status, setStatus] = useState("");
  useLayoutEffect(() => () => pending.current?.abort(), []);
  async function replace(message, load, fallback) {
    if (pending.current) return;
    const controller = new AbortController();
    pending.current = controller;
    const input = fileInput.current;
    input.setCustomValidity("Wait for the image to finish processing.");
    setBusy(true);
    setStatus(message);
    try {
      const result = await load(controller.signal);
      if (!controller.signal.aborted) {
        onImage(result);
        setImageURL("");
        setStatus("");
      }
    } catch (error) {
      if (!controller.signal.aborted) setStatus(error.message || fallback);
    } finally {
      input.setCustomValidity("");
      pending.current = null;
      if (!controller.signal.aborted) setBusy(false);
    }
  }
  function upload(event) {
    const input = event.currentTarget;
    const file = input.files[0];
    input.value = "";
    if (!file) return;
    if (file.size > 1024 * 1024) {
      setStatus("Choose a JPEG or PNG up to 1 MiB.");
      return;
    }
    replace("Uploading image…", async (signal) => {
      const response = await fetch(`/api/product_image_upload/${list}`, {
        method: "POST",
        headers: { "Content-Type": "application/octet-stream", "X-CSRF-Token": csrf },
        body: file,
        signal,
      });
      const result = await response.json().catch(() => ({}));
      if (!response.ok || !result.image_token) throw Error(result.error || "Could not upload the image.");
      return result;
    }, "Could not upload the image.");
  }
  function copyImage() {
    const url = imageURL.trim();
    if (!safeLink(url)) {
      setStatus("Enter a public JPEG or PNG image link.");
      return;
    }
    replace("Copying image…", (signal) => api("product_image_url", { list, url }, signal), "Could not copy the image.");
  }
  return <div>
    {hasImage && <p>Replace image by uploading a file or using an image URL.</p>}
    <label>Upload image<input ref={fileInput} type="file" accept="image/jpeg,image/png" onChange={upload} /></label>
    <small>JPEG or PNG, up to 1 MiB.</small>
    <label>Image URL<input type="text" inputMode="url" value={imageURL} maxLength={2048} disabled={busy}
      onChange={(event) => setImageURL(event.target.value)} onKeyDown={(event) => {
        if (event.key !== "Enter") return;
        event.preventDefault();
        if (imageURL.trim()) copyImage();
      }} /></label>
    <button type="button" disabled={busy || !imageURL.trim()} onClick={copyImage}>Use image URL</button>
    {status && <p role="status">{status}</p>}
  </div>;
}

function personLabel(person, people, me) {
  if (person.ID === me.User.ID) return `${person.Name} (you)`;
  const sameName = people.filter((other) => other.Name === person.Name);
  return sameName.length > 1
    ? `${person.Name} (account ${person.ID})`
    : person.Name;
}

function ownerLabel(id, people, me) {
  const person = id === me.User.ID ? me.User : people.find((p) => p.ID === id);
  return person ? personLabel(person, people, me) : "Shared list";
}

function ProductLinkSheet({ list, onDetails, onClose }) {
  const dialog = useRef(null);
  const pending = useRef(null);
  const [link, setLink] = useState("");
  const [working, setWorking] = useState(false);
  useLayoutEffect(() => {
    dialog.current.showModal();
    return () => pending.current?.abort();
  }, []);
  async function fill() {
    if (pending.current || !safeLink(link)) return;
    const controller = new AbortController();
    pending.current = controller;
    setWorking(true);
    try {
      const result = await api("product_preview", { list, url: link }, controller.signal);
      if (controller.signal.aborted) return;
      onDetails({
        ...empty,
        Link: result.link || link,
        Name: result.name || "",
        Price: result.price || "",
        imageToken: result.image_token || "",
        imagePreview: result.image_preview || "",
      }, result.name || result.price || result.image_token
        ? "Check the details before saving. You can fill in anything missing."
        : "No details found. You can still fill them in manually.");
    } catch (error) {
      if (!controller.signal.aborted) {
        onDetails({ ...empty, Link: link }, error.message || "Could not preview this link. Fill in the details manually.");
      }
    }
  }
  return <dialog className="sharing" ref={dialog} aria-label="Add item from a link" onClose={onClose}>
    <form onSubmit={(event) => { event.preventDefault(); fill(); }}>
      <h3>Add item</h3>
      <label>Product link
        <input type="url" value={link} disabled={working} onChange={(event) => setLink(event.target.value)} />
      </label>
      <small>Use a public product link, not a private or shared link.</small>
      <div className="row">
        <button disabled={working || !safeLink(link)}>{working ? "Looking up link…" : "Add"}</button>
        <button type="button" onClick={() => {
          pending.current?.abort();
          onDetails({ ...empty, Link: safeLink(link) ? link : "" });
        }}>Add manually</button>
        <button type="button" onClick={() => dialog.current.close()}>Cancel</button>
      </div>
    </form>
  </dialog>;
}

function App() {
  const [me, setMe] = useState(null),
    [productPreview, setProductPreview] = useState(false),
    [ready, setReady] = useState(false),
    [error, setError] = useState(""),
    [lists, setLists] = useState([]),
    [view, setView] = useState(null),
    [filter, setFilter] = useState(""),
    [deleted, setDeleted] = useState(false),
    [listPage, setListPage] = useState(0),
    [page, setPage] = useState(0),
    [busy, setBusy] = useState(false),
    [editing, setEditing] = useState(null),
    [request, setRequest] = useState(empty),
    [imagePickerVersion, setImagePickerVersion] = useState(0),
    [showLinkSheet, setShowLinkSheet] = useState(false),
    [previewFeedback, setPreviewFeedback] = useState(""),
    [showForm, setShowForm] = useState(false),
    [users, setUsers] = useState(null),
    [people, setPeople] = useState([]),
    [sharing, setSharing] = useState(null),
    [sharingOpen, setSharingOpen] = useState(false);
  const body = view?.owner || view?.member;
  const owner = !!view?.owner;
  const itemCount = owner ? body?.Count : body?.MatchingCount;
  const canOrder = owner && !deleted && !body.List.Archived && body.Count > 1;
  const sharingDialog = useRef(null);
  const drag = useRef(null);
  const orderFocus = useRef(null);
  const [drop, setDrop] = useState(null);
  const [orderMessage, setOrderMessage] = useState("");
  useLayoutEffect(() => {
    if (busy || !orderFocus.current) return;
    const { id, direction } = orderFocus.current;
    orderFocus.current = null;
    const row = document.querySelector(`[data-order-item="${CSS.escape(String(id))}"]`);
    const actions = row?.querySelector(".order-actions");
    const preferred = actions?.querySelector(`[data-order-direction="${direction}"]:enabled`);
    (preferred ?? actions?.querySelector("button:enabled"))?.focus();
  }, [busy]);
  async function run(fn) {
    setBusy(true);
    setError("");
    try {
      await fn();
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy(false);
    }
  }
  async function loadLists(arch = archive, offset = listPage) {
    setLists(await api("lists", { archived: arch, offset, limit: 20 }));
  }
  async function load(id = body?.List.ID, del = deleted, offset = page, giftFilter = filter) {
    if (!id) return;
    const v = await api(del ? "deleted" : "detail", {
      list: id,
      offset,
      limit: 20,
      ...(giftFilter ? { filter: giftFilter } : {}),
    });
    if (offset > 0 && v.member && offset >= v.member.MatchingCount) {
      const lastPage = Math.floor(Math.max(0, v.member.MatchingCount - 1) / 20) * 20;
      await load(id, del, lastPage, giftFilter);
      return;
    }
    setView(del ? { owner: v } : v);
    setPage(offset);
    setFilter(giftFilter);
    setSharing(await api("sharing", { list: id }));
    setPeople(await api("people"));
  }
  useEffect(() => {
    api("me")
      .then((v) => {
        csrf = v.CSRF;
        setMe(v.Account);
        setProductPreview(v.ProductPreview === true);
        const pendingReturn = sessionStorage.getItem(signInReturnKey);
        sessionStorage.removeItem(signInReturnKey);
        const target = /^\/\?list=(\d+)(&archive=1)?$/.exec(pendingReturn || "");
        if (!location.search && target) {
          location.replace(listURL(target[1], !!target[2]));
          return;
        }
        if (listID) return load(listID, false, 0);
        if (!adminScreen) {
          return Promise.all([loadLists(), api("people").then(setPeople)]);
        }
      })
      .catch((e) => {
        if (e.message !== "sign in required") setError(e.message);
      })
      .finally(() => setReady(true));
  }, []);
  async function mutate(op, args) {
    await api(op, args);
    await load();
  }
  async function move(item, target, after, offset = page) {
    setOrderMessage("");
    await api("move_request", { list: body.List.ID, item: item.ID, target, after });
    await load(body.List.ID, false, offset);
    setOrderMessage(`Moved ${item.Name}.`);
  }
  function step(item, index, direction) {
    return run(async () => {
      const indexOnPage = index + direction;
      const after = direction > 0;
      let target = body.Items[indexOnPage];
      let offset = page;
      if (!target) {
        const adjacent = await api("detail", {
          list: body.List.ID,
          offset: page + indexOnPage,
          limit: 1,
        });
        target = adjacent.owner?.Items[0];
        offset += direction * 20;
      }
      if (!target) return;
      await move(item, target.ID, after, offset);
      orderFocus.current = { id: item.ID, direction };
    });
  }
  function dropAt(active) {
    const row = document.elementFromPoint(active.x, active.y)?.closest("[data-order-item]");
    const target = row?.dataset.orderItem;
    if (!target || target === active.item.ID) return null;
    const bounds = row.getBoundingClientRect();
    return { target, after: active.y >= bounds.top + bounds.height / 2 };
  }
  function startDrag(event, item) {
    if (!event.isPrimary || event.button !== 0 || drag.current) return;
    event.currentTarget.setPointerCapture(event.pointerId);
    drag.current = { item, pointer: event.pointerId, x: event.clientX, y: event.clientY, startX: event.clientX, startY: event.clientY };
  }
  function trackDrag(event) {
    const active = drag.current;
    if (!active || active.pointer !== event.pointerId) return;
    active.x = event.clientX;
    active.y = event.clientY;
    if (active.moving || Math.hypot(active.x - active.startX, active.y - active.startY) < 6) return;
    active.moving = true;
    function frame() {
      if (drag.current !== active) return;
      if (active.y < 56) window.scrollBy(0, -10);
      else if (active.y > window.innerHeight - 56) window.scrollBy(0, 10);
      const next = dropAt(active);
      setDrop((previous) => previous?.target === next?.target && previous?.after === next?.after ? previous : next);
      requestAnimationFrame(frame);
    }
    frame();
  }
  function endDrag(event, commit) {
    const active = drag.current;
    if (!active || active.pointer !== event.pointerId) return;
    drag.current = null;
    setDrop(null);
    if (!commit || !active.moving) return;
    const destination = dropAt({ ...active, x: event.clientX, y: event.clientY });
    if (destination) run(() => move(active.item, destination.target, destination.after));
  }
  if (!ready)
    return (
      <main>
        <p>Opening your lists…</p>
      </main>
    );
  if (!me)
    return (
      <main>
        <h1>Under Wraps</h1>
        <p>Wish lists for every occasion.</p>
        {error && <p role="alert">{error}</p>}
        <a
          className="button"
          href="/auth/login"
          onClick={() => {
            if (listID && /^\d+$/.test(listID))
              sessionStorage.setItem(signInReturnKey, listURL(listID, archive));
            else sessionStorage.removeItem(signInReturnKey);
          }}
        >
          Sign in
        </a>
      </main>
    );
  const groups = new Map();
  if (body) {
    body.Items.forEach((item, index) => {
      const rank = owner ? (deleted ? 0 : page + index + 1) : item.Rank;
      const group = deleted ? "Deleted requests"
        : item.RemovedByOwner ? "Removed by owner"
        : item.Surprise ? "Surprises"
        : rank <= mostWantedCount ? "Most wanted" : "Also on the list";
      if (!groups.has(group)) groups.set(group, []);
      groups.get(group).push({ item, index, rank });
    });
  }
  return (
    <main className={body ? "list-page" : undefined}>
      {!listID && (
        <header>
          <h1>Under Wraps</h1>
          <span>{me.User.Name}</span>
          {me.Admin && !adminScreen && (
            <a className="control" href="/?screen=admin">
              Administration
            </a>
          )}
          <button
            onClick={() =>
              run(async () => {
                await api("logout");
                location.assign("/");
              })
            }
          >
            Sign out
          </button>
        </header>
      )}
      {(listID || adminScreen) && (
        <a className="control back" href={home}>
          ← {archive ? "Archived lists" : "Wish lists"}
        </a>
      )}
      {error && !sharingOpen && <p role="alert">{error}</p>}
      <fieldset disabled={busy}>
        {!listID && !adminScreen && (
          <>
            <nav aria-label="List status">
              <a
                className="control"
                href="/"
                aria-current={!archive ? "page" : undefined}
              >
                Upcoming
              </a>
              <a
                className="control"
                href="/?archive=1"
                aria-current={archive ? "page" : undefined}
              >
                Archive
              </a>
            </nav>
            <section aria-label="Lists">
              <h2>{archive ? "Archived lists" : "Wish lists"}</h2>
              {lists.length === 0 && <p>No lists here yet.</p>}
              {lists.map((s) => (
                <a
                  className="control list"
                  key={s.List.ID}
                  href={listURL(s.List.ID, archive)}
                >
                  <strong>{s.List.Name}</strong>
                  <span>
                    {s.List.Occasion} · {s.Count} items · {ownerLabel(s.List.OwnerID, people, me)}
                  </span>
                </a>
              ))}
              <div className="row">
                <button
                  disabled={listPage === 0}
                  onClick={() =>
                    run(async () => {
                      setListPage(listPage - 20);
                      await loadLists(archive, listPage - 20);
                    })
                  }
                >
                  Previous lists
                </button>
                <button
                  disabled={lists.length < 20}
                  onClick={() =>
                    run(async () => {
                      setListPage(listPage + 20);
                      await loadLists(archive, listPage + 20);
                    })
                  }
                >
                  More lists
                </button>
              </div>
            </section>
            {!archive && (
              <details>
                <summary>Create a list</summary>
                <form
                  onSubmit={(e) => {
                    e.preventDefault();
                    const f = new FormData(e.currentTarget);
                    const form = e.currentTarget;
                    run(async () => {
                      await api("create_list", {
                        name: f.get("name"),
                        date: f.get("date"),
                      });
                      form.reset();
                      await loadLists();
                    });
                  }}
                >
                  <label>
                    List name
                    <input name="name" required maxLength="200" />
                  </label>
                  <label>
                    Occasion date
                    <input name="date" type="date" required />
                  </label>
                  <button>Create list</button>
                </form>
              </details>
            )}
          </>
        )}
        {body && (
          <section className="selected-list" aria-label="Selected list">
            <header className="list-heading">
              <div>
                <h1>{body.List.Name}</h1>
                <p className="meta">
                  {owner ? "Your list" : `${ownerLabel(body.List.OwnerID, people, me)}’s list`}
                  {" · "}{body.List.Occasion}{" · "}
                  {owner ? `${body.Count} items` : `${body.BoughtCount} of ${body.Count} bought`}
                  {body.List.Archived && " · Read only"}
                </p>
              </div>
              {sharing && <button onClick={() => {
                setError("");
                sharingDialog.current.showModal();
                setSharingOpen(true);
              }}>Sharing</button>}
            </header>
            {sharing && (
              <dialog className="sharing" ref={sharingDialog} aria-label="Sharing" onClose={() => {
                setSharingOpen(false);
                setError("");
              }}>
                <button onClick={() => sharingDialog.current.close()}>Close sharing</button>
                {error && sharingOpen && <p role="alert">{error}</p>}
                <section aria-label="Who can see this">
                  <h3>Who can see this</h3>
                  <p>
                    The owner always sees their requests. Viewers and sharing
                    managers can coordinate gifts.
                  </p>
                  {sharing.CanEdit ? (
                    <form
                      key={JSON.stringify(sharing.Access)}
                      onSubmit={(e) => {
                        e.preventDefault();
                        const f = new FormData(e.currentTarget);
                        const access = people
                          .filter((p) => f.get(p.ID))
                          .map((p) => ({ user: p.ID, role: f.get(p.ID) }));
                        run(async () => {
                          await api("set_sharing", {
                            list: body.List.ID,
                            access,
                          });
                          const retainsAccess =
                            owner || access.some((a) => a.user === me.User.ID);
                          if (retainsAccess)
                            setSharing(
                              await api("sharing", { list: body.List.ID }),
                            );
                          else location.replace(home);
                        });
                      }}
                    >
                      {people.some(
                        (p, idx) =>
                          people.findIndex((other) => other.Name === p.Name) !==
                          idx,
                      ) && (
                        <p>
                          Accounts with the same name have account numbers. An
                          administrator can give them distinct display names.
                        </p>
                      )}
                      {people
                        .filter((p) => p.ID !== body.List.OwnerID)
                        .map((p) => (
                          <label key={p.ID}>
                            {personLabel(p, people, me)}
                            <select
                              name={p.ID}
                              aria-label={
                                "Access for " + personLabel(p, people, me)
                              }
                              defaultValue={
                                sharing.Access.find((a) => a.UserID === p.ID)
                                  ?.Role || ""
                              }
                            >
                              <option value="">No access</option>
                              <option value="viewer">Viewer</option>
                              <option value="manager">Sharing manager</option>
                            </select>
                          </label>
                        ))}
                      <button>Save sharing</button>
                    </form>
                  ) : (
                    <>
                      <p>
                        {owner &&
                        !body.List.Archived &&
                        !sharing.HasEnabledManager
                          ? "Only a sharing manager can share this list, and none is set."
                          : "Sharing is read only."}
                      </p>
                      <ul>
                        {sharing.Access.map((a) => (
                          <li key={a.UserID}>
                            {personLabel(
                              people.find((p) => p.ID === a.UserID) || {
                                ID: a.UserID,
                                Name: "Account",
                              },
                              people,
                              me,
                            )}{" "}
                            ·{" "}
                            {a.Role === "manager"
                              ? "Sharing manager"
                              : "Viewer"}
                          </li>
                        ))}
                      </ul>
                    </>
                  )}
                </section>
              </dialog>
            )}

            {owner && (
              <div className="row">
                <button
                  aria-pressed={!deleted}
                  onClick={() =>
                    run(async () => {
                      setDeleted(false);
                      await load(body.List.ID, false, 0);
                    })
                  }
                >
                  Requested items
                </button>
                <button
                  aria-pressed={deleted}
                  onClick={() =>
                    run(async () => {
                      setDeleted(true);
                      await load(body.List.ID, true, 0);
                    })
                  }
                >
                  Deleted items
                </button>
              </div>
            )}
            {owner ? (!deleted && <p className="order-help">Only you see this order. Gift givers see it top to bottom.</p>) : (
              <div className="row gift-filters" role="group" aria-label="Filter gifts">
                {giftFilters.map(([value, label]) => (
                  <button key={value} aria-pressed={filter === value}
                    onClick={() => run(() => load(body.List.ID, false, 0, value))}>{label}</button>
                ))}
              </div>
            )}
            {!owner && itemCount === 0 && <p>Nothing here with this filter.</p>}
            <span role="status" className="order-status">{orderMessage}</span>
            {["Most wanted", "Also on the list", "Removed by owner", "Surprises", "Deleted requests"].map((group) => groups.has(group) && (
              <section key={group} className="rank-group" aria-label={group}>
                <h2>{group}</h2>
                {groups.get(group).map(({ item: i, index, rank }) => {
                  const bought = !owner && !!i.BuyerID;
                  const boughtByYou = bought && i.BuyerID === me.User.ID;
                  const productLink = safeLink(i.Link);
                  const meta = [i.Quantity > 1 ? `Wants ${i.Quantity}` : "", i.Note].filter(Boolean).join(" · ");
                  return (
                    <article key={i.ID} aria-label={i.Name} data-order-item={canOrder ? i.ID : undefined}
                      className={drop?.target === i.ID ? (drop.after ? "drop-after" : "drop-before") : undefined}>
                      {canOrder && (
                        <span className="order-handle" aria-hidden="true"
                          onPointerDown={(event) => startDrag(event, i)}
                          onPointerMove={trackDrag}
                          onPointerUp={(event) => endDrag(event, true)}
                          onPointerCancel={(event) => endDrag(event, false)}
                          onLostPointerCapture={(event) => endDrag(event, false)}>⠿</span>
                      )}
                      <details className="item-details">
                        <summary>
                          {!!rank && <span className={`item-rank${rank <= mostWantedCount ? " top-rank" : ""}`}>
                            <span aria-hidden="true">{rank}</span>
                            <span className="order-status">{rank} of {owner ? body.Count : body.RankedCount}</span>
                          </span>}
                          <span className="item-copy">
                            <span className="item-title">
                              {bought ? <s>{i.Name}</s> : <span>{i.Name}</span>}
                              {productLink && <a className="item-link" href={productLink} target="_blank" rel="noopener noreferrer"
                                aria-label={`Open product link for ${i.Name}`} onClick={(event) => event.stopPropagation()}>↗</a>}
                            </span>
                            {(meta || (!owner && i.RemovedByOwner)) && <span className="item-meta">
                              {[meta, !owner && i.RemovedByOwner && "Removed by owner"].filter(Boolean).join(" · ")}
                            </span>}
                          </span>
                        </summary>
                        <div className="item-extra">
                          {i.Quantity > 1 && <p>Wants {i.Quantity}</p>}
                          {i.Price && <p>{i.Price}</p>}
                          {i.Note && <p className="note">{i.Note}</p>}
                          {!deleted && view.product_images?.[i.ID] && <img
                            src={`/product-images/${body.List.ID}/${i.ID}`} alt="Product" width="160" loading="lazy" />}
                          {productLink && (
                            <a
                              target="_blank"
                              rel="noopener noreferrer"
                              href={productLink}
                            >
                              Product link
                            </a>
                          )}
                          {safeLink(i.Image) && (
                            <a
                              target="_blank"
                              rel="noopener noreferrer"
                              href={safeLink(i.Image)}
                            >
                              Image link
                            </a>
                          )}
                          {!body.List.Archived && owner && (
                            <div className="row">
                              {deleted ? (
                                <button
                                  onClick={() =>
                                    run(() =>
                                      mutate("restore_request", {
                                        list: body.List.ID,
                                        item: i.ID,
                                      }),
                                    )
                                  }
                                >
                                  Restore
                                </button>
                              ) : (
                                <>
                                  <button
                                    onClick={() => {
                                      setEditing(i.ID);
                                      setPreviewFeedback("");
                                      setRequest(pick(i));
                                      setShowForm(true);
                                    }}
                                  >
                                    Edit
                                  </button>
                                  <button
                                    onClick={() =>
                                      run(() =>
                                        mutate("delete_request", {
                                          list: body.List.ID,
                                          item: i.ID,
                                        }),
                                      )
                                    }
                                  >
                                    Delete
                                  </button>
                                </>
                              )}
                            </div>
                          )}
                          {!body.List.Archived &&
                            !owner &&
                            i.Surprise &&
                            !i.RemovedByOwner &&
                            i.CreatorID === me.User.ID && (
                              <button
                                onClick={() =>
                                  run(() =>
                                    mutate("delete_surprise", {
                                      list: body.List.ID,
                                      item: i.ID,
                                    }),
                                  )
                                }
                              >
                                Delete surprise
                              </button>
                            )}
                          {!body.List.Archived && boughtByYou && (
                            <button onClick={() => run(() => mutate("release_claim", {
                              list: body.List.ID, item: i.ID,
                            }))}>Release claim</button>
                          )}
                        </div>
                      </details>
                      {canOrder && <div className="item-action order-actions">
                        <button aria-label={"Move up: " + i.Name} data-order-direction={-1} disabled={page + index === 0}
                          onClick={() => step(i, index, -1)}>↑</button>
                        <button aria-label={"Move down: " + i.Name} data-order-direction={1} disabled={page + index + 1 >= body.Count}
                          onClick={() => step(i, index, 1)}>↓</button>
                      </div>}
                      {!owner && (bought || !body.List.Archived) && (
                        <div className="item-action">
                          {bought ? (
                            <span className={`bought-pill${boughtByYou ? " bought-by-you" : ""}`}>
                              {boughtByYou ? "Bought by you" : `Bought by ${i.BuyerName}`}
                            </span>
                          ) : (
                            <button
                              onClick={() =>
                                run(() =>
                                  mutate("claim", {
                                    list: body.List.ID,
                                    item: i.ID,
                                  }),
                                )
                              }
                            >
                              Mark bought
                            </button>
                          )}
                        </div>
                      )}
                    </article>
                  );
                })}
              </section>
            ))}
            {(page > 0 || page + body.Items.length < itemCount) && (
              <div className="row">
                <button
                  disabled={page === 0}
                  onClick={() =>
                    run(async () => {
                      await load(body.List.ID, deleted, page - 20);
                    })
                  }
                >
                  Previous items
                </button>
                <button
                  disabled={page + body.Items.length >= itemCount}
                  onClick={() =>
                    run(async () => {
                      await load(body.List.ID, deleted, page + 20);
                    })
                  }
                >
                  More items
                </button>
              </div>
            )}
            {!body.List.Archived && !deleted && (
              <button onClick={() => {
                setEditing(null);
                setRequest(empty);
                setPreviewFeedback("");
                setShowForm(!(owner && productPreview));
                setShowLinkSheet(owner && productPreview);
              }}>{owner ? "Add item" : "Add a surprise"}</button>
            )}
            {owner && !body.List.Archived && !deleted && showLinkSheet && (
              <ProductLinkSheet key={body.List.ID} list={body.List.ID}
                onClose={() => setShowLinkSheet(false)}
                onDetails={(draft, feedback = "") => {
                  setRequest(draft);
                  setPreviewFeedback(feedback);
                  setShowLinkSheet(false);
                  setShowForm(true);
                }} />
            )}
            {!body.List.Archived && !deleted && showForm && (
              <form
                aria-label="Item details"
                onSubmit={(e) => {
                  e.preventDefault();
                  run(async () => {
                    const { imageToken, imagePreview, replacementImage, ...fields } = request;
                    await mutate(
                      editing
                        ? "update_request"
                        : owner
                          ? "add_request"
                          : "add_surprise",
                      {
                        list: body.List.ID,
                        item: editing || undefined,
                        request: fields,
                        image_token: owner && !editing && !fields.Image ? imageToken || undefined : undefined,
                      },
                    );
                    setShowForm(false);
                    setEditing(null);
                    setRequest(empty);
                  });
                }}
              >
                <h3>
                  {editing ? "Edit item" : owner ? "New item" : "New surprise"}
                </h3>
                {previewFeedback && <p role="status">{previewFeedback}</p>}
                {request.imageToken && (
                  <div>
                    {request.imagePreview && <img className="draft-product-image"
                      src={`/product-images/${body.List.ID}/draft-${request.imagePreview}`} alt="Product image preview" />}
                    <button type="button" onClick={() => {
                      setImagePickerVersion((version) => version + 1);
                      setRequest((draft) => ({ ...draft, imageToken: "", imagePreview: "", replacementImage: false }));
                    }}>
                      Remove image
                    </button>
                  </div>
                )}
                {owner && !editing && productPreview && <ProductImagePicker key={imagePickerVersion} list={body.List.ID}
                  hasImage={Boolean(request.imageToken)}
                  onImage={(result) => setRequest((draft) => ({ ...draft, Image: "", imageToken: result.image_token,
                    imagePreview: result.image_preview, replacementImage: true }))} />}
                {[
                  "Name",
                  "Link",
                  "Price",
                  "Note",
                  "Image",
                  "Quantity",
                ].filter((k) => k !== "Image" || !owner || editing || !productPreview).map((k) => (
                  <label key={k}>
                    {k}
                    {k === "Note" ? (
                      <textarea
                        value={request[k]}
                        onChange={(e) =>
                          setRequest({ ...request, [k]: e.target.value })
                        }
                      />
                    ) : (
                      <input
                        autoFocus={k === "Name"}
                        required={k === "Name" || k === "Quantity"}
                        type={
                          k === "Quantity"
                            ? "number"
                            : ["Link", "Image"].includes(k)
                              ? "url"
                              : "text"
                        }
                        min={k === "Quantity" ? 1 : undefined}
                        value={request[k]}
                        onChange={(e) =>
                          setRequest({
                            ...request,
                            [k]: k === "Quantity"
                              ? Number(e.target.value)
                              : e.target.value,
                            ...((k === "Image" || (k === "Link" && !request.replacementImage)) ? { imageToken: "", imagePreview: "", replacementImage: false } : {}),
                          })
                        }
                      />
                    )}
                  </label>
                ))}
                <button>Save item</button>
                <button type="button" onClick={() => setShowForm(false)}>
                  Cancel
                </button>
              </form>
            )}
            {owner && !body.List.Archived && (
              <details>
                <summary>Edit list</summary>
                <form
                  key={body.List.ID}
                  onSubmit={(e) => {
                    e.preventDefault();
                    const f = new FormData(e.currentTarget);
                    run(async () => {
                      await api("update_list", {
                        list: body.List.ID,
                        name: f.get("name"),
                        date: f.get("date"),
                      });
                      await load();
                    });
                  }}
                >
                  <label>
                    List name
                    <input name="name" defaultValue={body.List.Name} required />
                  </label>
                  <label>
                    Occasion date
                    <input
                      name="date"
                      type="date"
                      defaultValue={body.List.Occasion}
                      required
                    />
                  </label>
                  <button>Save list</button>
                </form>
              </details>
            )}
          </section>
        )}
        {adminScreen && !me.Admin && <p role="alert">Access denied.</p>}
        {adminScreen && me.Admin && (
          <section>
            <h2>Administration</h2>
            <p>
              Default sharing managers apply to new lists and existing active
              lists that nobody can share. Administration grants no list access.
            </p>
            <button
              onClick={() =>
                run(async () => {
                  setUsers(await api("users"));
                  setPeople(await api("people"));
                })
              }
            >
              Load accounts
            </button>
            {users?.map((u) => (
              <form
                key={`${u.ID}:${u.Name}`}
                aria-label={"Settings for " + u.Name}
                onSubmit={(e) => {
                  e.preventDefault();
                  const form = e.currentTarget;
                  const f = new FormData(form);
                  const name = f.get("name");
                  run(async () => {
                    await api("set_user", {
                      user: u.ID,
                      name: name === u.Name ? undefined : name,
                      follow_provider_name: f.has("follow_provider_name"),
                      disabled: f.has("disabled"),
                      can_share_own: f.has("can_share_own"),
                      default_managers: f.getAll("managers"),
                    });
                    form.elements.follow_provider_name.checked = false;
                    setUsers(await api("users"));
                  });
                }}
              >
                <label>
                  Display name
                  <input name="name" defaultValue={u.Name} required />
                </label>
                <label className="check">
                  <input name="follow_provider_name" type="checkbox" />
                  Use provider name from the next sign-in (leave Display name unchanged)
                </label>
                <label className="check">
                  <input
                    name="disabled"
                    type="checkbox"
                    defaultChecked={u.Disabled}
                  />
                  Disabled
                </label>
                <label className="check">
                  <input
                    name="can_share_own"
                    type="checkbox"
                    defaultChecked={u.CanShareOwn}
                  />
                  Can share own lists
                </label>
                <fieldset>
                  <legend>Default sharing managers for {u.Name}</legend>
                  <p>Active lists nobody can share: {u.OrphanedListCount}</p>
                  {people
                    .filter((p) => p.ID !== u.ID && p.ID !== me.User.ID)
                    .map((p) => (
                      <label className="check" key={p.ID}>
                        <input
                          type="checkbox"
                          name="managers"
                          value={p.ID}
                          defaultChecked={u.DefaultManagers.includes(p.ID)}
                        />
                        {personLabel(p, people, me)}
                      </label>
                    ))}
                </fieldset>
                <button>Save settings for {u.Name}</button>
              </form>
            ))}
          </section>
        )}
      </fieldset>
    </main>
  );
}
function pick(i) {
  return Object.fromEntries(Object.keys(empty).map((k) => [k, i[k]]));
}
createRoot(document.getElementById("root")).render(<App />);
