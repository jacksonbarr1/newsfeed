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
  const markRead = (li) => { if (li && !li.classList.contains("read")) { li.classList.add("read"); bump(-1); } };

  $$(".item a.title, .item a.disc").forEach((a) =>
    a.addEventListener("click", () => markRead(a.closest(".item"))));

  async function toggleDismiss(form) {
    const li = form.closest(".item");
    const restoring = form.action.endsWith("/restore");
    const r = await fetch(form.action, { method: "POST", headers: { "X-Requested-With": "fetch" } });
    if (!r.ok) { form.submit(); return; }
    const btn = $("button", form);
    if (restoring) {
      li.classList.remove("read"); bump(1);
      form.action = form.action.replace(/\/restore$/, "/dismiss"); btn.textContent = "×"; btn.title = "dismiss (x)";
    } else {
      markRead(li);
      form.action = form.action.replace(/\/dismiss$/, "/restore"); btn.textContent = "↺"; btn.title = "restore";
    }
  }
  $$(".item form.act").forEach((f) => f.addEventListener("submit", (e) => { e.preventDefault(); toggleDismiss(f); }));

  const items = $$(".item");
  let sel = -1;
  const select = (i) => {
    if (!items.length) return;
    sel = Math.max(0, Math.min(items.length - 1, i));
    items.forEach((el, n) => el.classList.toggle("sel", n === sel));
    items[sel].scrollIntoView({ block: "nearest" });
  };
  document.addEventListener("keydown", (e) => {
    if (e.ctrlKey || e.metaKey || e.altKey || /INPUT|TEXTAREA|SELECT/.test(document.activeElement.tagName)) return;
    const cur = items[sel];
    switch (e.key) {
      case "j": select(sel + 1); break;
      case "k": select(sel - 1); break;
      case "o": case "Enter": if (cur) $("a.title", cur).click(); break;
      case "c": if (cur && $("a.disc", cur)) $("a.disc", cur).click(); break;
      case "x": if (cur) { toggleDismiss($("form.act", cur)); select(sel + 1); } break;
      default: return;
    }
    e.preventDefault();
  });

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
