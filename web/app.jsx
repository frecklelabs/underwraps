import React, { useEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import "./style.css";
let csrf = "";
async function api(op, args = {}) {
  const r = await fetch("/api/" + op, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-CSRF-Token": csrf },
    body: JSON.stringify(args),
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

function App() {
  const [me, setMe] = useState(null),
    [ready, setReady] = useState(false),
    [error, setError] = useState(""),
    [lists, setLists] = useState([]),
    [view, setView] = useState(null),
    [deleted, setDeleted] = useState(false),
    [listPage, setListPage] = useState(0),
    [page, setPage] = useState(0),
    [busy, setBusy] = useState(false),
    [editing, setEditing] = useState(null),
    [request, setRequest] = useState(empty),
    [showForm, setShowForm] = useState(false),
    [users, setUsers] = useState(null),
    [people, setPeople] = useState([]),
    [sharing, setSharing] = useState(null);
  const body = view?.owner || view?.member;
  const owner = !!view?.owner;
  const canOrder = owner && !deleted && !body.List.Archived && body.Count > 1;
  const drag = useRef(null);
  const [drop, setDrop] = useState(null);
  const [orderMessage, setOrderMessage] = useState("");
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
  async function load(id = body?.List.ID, del = deleted, offset = page) {
    if (!id) return;
    const v = await api(del ? "deleted" : "detail", {
      list: id,
      offset,
      limit: 20,
    });
    setView(del ? { owner: v } : v);
    setSharing(await api("sharing", { list: id }));
    setPeople(await api("people"));
  }
  useEffect(() => {
    api("me")
      .then((v) => {
        csrf = v.CSRF;
        setMe(v.Account);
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
    setPage(offset);
    setOrderMessage(`Moved ${item.Name}.`);
  }
  function step(item, index, direction) {
    return run(async () => {
      const indexOnPage = index + direction;
      const after = direction > 0;
      if (body.Items[indexOnPage]) return move(item, body.Items[indexOnPage].ID, after);
      const adjacent = await api("detail", {
        list: body.List.ID,
        offset: page + indexOnPage,
        limit: 1,
      });
      const target = adjacent.owner?.Items[0];
      if (target) await move(item, target.ID, after, page + direction * 20);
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
      {error && <p role="alert">{error}</p>}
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
            <h1>{body.List.Name}</h1>
            <p className="meta">
              List by {ownerLabel(body.List.OwnerID, people, me)} · {body.List.Occasion}
              {body.List.Archived ? " · Read only" : ""} · {body.Count} items
            </p>
            {sharing && (
              <details className="sharing">
                <summary>Sharing</summary>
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
              </details>
            )}

            {owner && (
              <div className="row">
                <button
                  aria-pressed={!deleted}
                  onClick={() =>
                    run(async () => {
                      setDeleted(false);
                      setPage(0);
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
                      setPage(0);
                      await load(body.List.ID, true, 0);
                    })
                  }
                >
                  Deleted items
                </button>
              </div>
            )}
            {!body.List.Archived && !deleted && (
              <button
                onClick={() => {
                  setEditing(null);
                  setRequest(empty);
                  setShowForm(true);
                }}
              >
                {owner ? "Add item" : "Add surprise"}
              </button>
            )}
            {canOrder && <p className="order-help">Drag to reorder, or use Move up and Move down in an item’s details.</p>}
            <span role="status" className="order-status">{orderMessage}</span>
            {body.Items.map((i, index) => (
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
                    <h3>
                      <span>{i.Name}</span>
                      <span className="item-meta">
                        {[
                          i.Price,
                          i.Quantity > 1 ? `Quantity ${i.Quantity}` : "",
                          !owner && i.Surprise ? "Surprise" : "",
                          !owner && i.RemovedByOwner ? "Removed by owner" : "",
                          !owner && i.BuyerID ? `Bought by ${i.BuyerName}` : "",
                        ]
                          .filter(Boolean)
                          .map((label, index) => (
                            <React.Fragment key={index}>
                              {index > 0 && " · "}
                              <span>{label}</span>
                            </React.Fragment>
                          ))}
                      </span>
                    </h3>
                  </summary>
                  <div className="item-extra">
                    <p>Quantity {i.Quantity}</p>
                    {i.Note && <p className="note">{i.Note}</p>}
                    {safeLink(i.Link) && (
                      <a
                        target="_blank"
                        rel="noopener noreferrer"
                        href={safeLink(i.Link)}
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
                            {canOrder && <>
                              <button aria-label={"Move up: " + i.Name} disabled={page + index === 0}
                                onClick={() => step(i, index, -1)}>↑ Move up</button>
                              <button aria-label={"Move down: " + i.Name} disabled={page + index + 1 >= body.Count}
                                onClick={() => step(i, index, 1)}>↓ Move down</button>
                            </>}
                            <button
                              onClick={() => {
                                setEditing(i.ID);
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
                  </div>
                </details>
                {!body.List.Archived && !owner && (
                  <div className="item-action">
                    {!i.BuyerID && (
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
                    {i.BuyerID === me.User.ID && (
                      <button
                        onClick={() =>
                          run(() =>
                            mutate("release_claim", {
                              list: body.List.ID,
                              item: i.ID,
                            }),
                          )
                        }
                      >
                        Release claim
                      </button>
                    )}
                  </div>
                )}
              </article>
            ))}
            {(page > 0 || page + body.Items.length < body.Count) && (
              <div className="row">
                <button
                  disabled={page === 0}
                  onClick={() =>
                    run(async () => {
                      setPage(page - 20);
                      await load(body.List.ID, deleted, page - 20);
                    })
                  }
                >
                  Previous items
                </button>
                <button
                  disabled={page + body.Items.length >= body.Count}
                  onClick={() =>
                    run(async () => {
                      setPage(page + 20);
                      await load(body.List.ID, deleted, page + 20);
                    })
                  }
                >
                  More items
                </button>
              </div>
            )}
            {!body.List.Archived && !deleted && showForm && (
              <form
                aria-label="Item details"
                onSubmit={(e) => {
                  e.preventDefault();
                  run(async () => {
                    await mutate(
                      editing
                        ? "update_request"
                        : owner
                          ? "add_request"
                          : "add_surprise",
                      {
                        list: body.List.ID,
                        item: editing || undefined,
                        request,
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
                {[
                  "Name",
                  "Link",
                  "Price",
                  "Note",
                  "Image",
                  "Quantity",
                ].map((k) => (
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
