"use strict";
(() => {
  // ---------- small helpers ----------
  const $ = (s, el = document) => el.querySelector(s);
  const $$ = (s, el = document) => Array.from(el.querySelectorAll(s));

  document.addEventListener("click", (e) => {
    const b = e.target.closest("[data-confirm]");
    if (b && !confirm(b.dataset.confirm)) e.preventDefault();
  });
  $$('input[name="back"]').forEach((i) => { if (!i.value) i.value = location.pathname; });

  // ---------- reading ----------
  const unreadEl = $("#unread");
  const bump = (d) => { if (unreadEl) unreadEl.textContent = Math.max(0, (+unreadEl.textContent || 0) + d); };
  // The item menu (⋯) offers "Mark read" or "Mark unread"; keep it in step with the item's state.
  const setRead = (li, read) => {
    if (!li || li.classList.contains("read") === read) return;
    li.classList.toggle("read", read); bump(read ? -1 : 1);
    const f = $("form[data-toggle-read]", li);
    if (f) { f.action = "/items/" + li.dataset.id + (read ? "/unread" : "/read"); $("button", f).textContent = read ? "Mark unread" : "Mark read"; }
  };
  const closeMenus = (except) => $$(".item details.menu[open]").forEach((d) => { if (d !== except) d.open = false; });

  $$(".item a.title, .item a.disc").forEach((a) =>
    a.addEventListener("click", () => setRead(a.closest(".item"), true)));

  async function toggleRead(li) {
    const form = li && $("form[data-toggle-read]", li);
    if (!form) return;
    const read = !form.action.endsWith("/unread");
    const r = await fetch(form.action, { method: "POST", headers: { "X-Requested-With": "fetch" } }).catch(() => null);
    if (!r || !r.ok) { form.submit(); return; }
    setRead(li, read);
    closeMenus();
  }
  $$(".item form[data-toggle-read]").forEach((f) =>
    f.addEventListener("submit", (e) => { e.preventDefault(); toggleRead(f.closest(".item")); }));
  $$(".item details.menu").forEach((d) => d.addEventListener("toggle", () => { if (d.open) closeMenus(d); }));
  document.addEventListener("click", (e) => { if (!e.target.closest("details.menu")) closeMenus(); });

  const items = $$(".item");
  let sel = -1;
  const select = (i) => {
    if (!items.length) return;
    sel = Math.max(0, Math.min(items.length - 1, i));
    items.forEach((el, n) => el.classList.toggle("sel", n === sel));
    items[sel].scrollIntoView({ block: "nearest" });
  };
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape") { closeMenus(); return; }
    if (e.ctrlKey || e.metaKey || e.altKey || /INPUT|TEXTAREA|SELECT/.test(document.activeElement.tagName)) return;
    const cur = items[sel];
    switch (e.key) {
      case "j": select(sel + 1); break;
      case "k": select(sel - 1); break;
      case "o": case "Enter": if (cur) $("a.title", cur).click(); break;
      case "c": if (cur && $("a.disc", cur)) $("a.disc", cur).click(); break;
      case "x": if (cur) { toggleRead(cur); select(sel + 1); } break;
      case "m": if (cur) { const d = $("details.menu", cur); d.open = !d.open; if (d.open) $(".pop button", d).focus(); } break;
      default: return;
    }
    e.preventDefault();
  });

  // ---------- settings: section slots preview ----------
  // Same rule as the server (edition.Targets): each slot goes to the section with the
  // largest share / (2 * slots + 1); share 0 never gets a target.
  const secTable = $("#sections");
  if (secTable) {
    const capInput = $('input[name="edition_cap"]');
    const preview = () => {
      const rows = $$("tbody tr", secTable).filter((tr) => $(".name", tr).value.trim() !== "");
      const shares = rows.map((tr) => Math.max(0, parseFloat($(".share", tr).value) || 0));
      const seats = shares.map(() => 0);
      const cap = parseInt(capInput && capInput.value, 10) || +secTable.dataset.cap || 0;
      for (let n = 0; n < cap; n++) {
        let best = -1, bestP = 0;
        shares.forEach((s, i) => { if (s > 0) { const p = s / (2 * seats[i] + 1); if (best < 0 || p > bestP) { best = i; bestP = p; } } });
        if (best < 0) break;
        seats[best]++;
      }
      $$("tbody tr", secTable).forEach((tr) => { $(".target", tr).textContent = ""; });
      rows.forEach((tr, i) => { $(".target", tr).textContent = seats[i]; });
      const capNote = $("#sec-cap");
      if (capNote) capNote.textContent = cap;
    };
    secTable.addEventListener("input", preview);
    if (capInput) capInput.addEventListener("input", preview);
    preview();
  }

  // ---------- passkeys ----------
  const b64uToBuf = (s) => {
    s = s.replace(/-/g, "+").replace(/_/g, "/");
    const bin = atob(s + "===".slice((s.length + 3) % 4));
    return Uint8Array.from(bin, (c) => c.charCodeAt(0)).buffer;
  };
  const bufToB64u = (buf) => {
    let s = ""; for (const c of new Uint8Array(buf)) s += String.fromCharCode(c);
    return btoa(s).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  };
  const status = (msg) => { const el = $("#auth-status"); if (el) { el.hidden = !msg; el.textContent = msg || ""; } };
  async function post(url, body) {
    const r = await fetch(url, { method: "POST", headers: { "Content-Type": "application/json" }, body: body ? JSON.stringify(body) : "{}" });
    const j = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(j.error || ("HTTP " + r.status));
    return j;
  }
  const noPasskeys = () => !window.PublicKeyCredential && (status("This browser does not support passkeys."), true);

  const loginBtn = $("#passkey-login");
  if (loginBtn) loginBtn.addEventListener("click", async () => {
    if (noPasskeys()) return;
    status("");
    try {
      const opts = (await post("/auth/login/begin")).publicKey;
      opts.challenge = b64uToBuf(opts.challenge);
      (opts.allowCredentials || []).forEach((c) => { c.id = b64uToBuf(c.id); });
      const a = await navigator.credentials.get({ publicKey: opts });
      const res = await post("/auth/login/finish", {
        id: a.id, rawId: bufToB64u(a.rawId), type: a.type,
        clientExtensionResults: a.getClientExtensionResults(),
        response: {
          clientDataJSON: bufToB64u(a.response.clientDataJSON),
          authenticatorData: bufToB64u(a.response.authenticatorData),
          signature: bufToB64u(a.response.signature),
          userHandle: a.response.userHandle ? bufToB64u(a.response.userHandle) : null,
        },
      });
      location.href = res.next || "/";
    } catch (err) { status(err.name === "NotAllowedError" ? "Cancelled or timed out." : err.message); }
  });

  const regForm = $("#register-form");
  if (regForm) regForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    if (noPasskeys()) return;
    status("");
    try {
      const opts = (await post("/auth/register/begin")).publicKey;
      opts.challenge = b64uToBuf(opts.challenge);
      opts.user.id = b64uToBuf(opts.user.id);
      (opts.excludeCredentials || []).forEach((c) => { c.id = b64uToBuf(c.id); });
      const c = await navigator.credentials.create({ publicKey: opts });
      const name = ($("#passkey-name") || {}).value || "";
      const res = await post("/auth/register/finish?name=" + encodeURIComponent(name), {
        id: c.id, rawId: bufToB64u(c.rawId), type: c.type,
        clientExtensionResults: c.getClientExtensionResults(),
        authenticatorAttachment: c.authenticatorAttachment || undefined,
        response: {
          clientDataJSON: bufToB64u(c.response.clientDataJSON),
          attestationObject: bufToB64u(c.response.attestationObject),
          transports: c.response.getTransports ? c.response.getTransports() : [],
        },
      });
      if (res.recoveryCodes && res.recoveryCodes.length) {
        regForm.hidden = true;
        $("#code-list").textContent = res.recoveryCodes.join("\n");
        $("#codes").hidden = false;
      } else {
        location.href = location.pathname.startsWith("/admin") ? "/admin/security?ok=saved" : "/";
      }
    } catch (err) {
      status(err.name === "InvalidStateError" ? "This device already has a passkey for newsfeed."
        : err.name === "NotAllowedError" ? "Cancelled or timed out." : err.message);
    }
  });
})();
