"use strict";
const $ = (id) => document.getElementById(id);
const el = (tag, text, cls) => { const e = document.createElement(tag); if (text !== undefined) e.textContent = text; if (cls) e.className = cls; return e; };
const j = async (url, opt) => { const r = await fetch(url, opt); const b = await r.json(); if (!r.ok) throw new Error(b.error || r.status); return b; };

async function loadTenders() {
  const body = $("tenders").tBodies[0];
  try {
    const rows = await j("/api/tenders");
    body.replaceChildren();
    $("msg").textContent = rows.length ? "" : "No tenders yet.";
    for (const t of rows) {
      const tr = el("tr");
      tr.append(el("td", t.tenderID), el("td", t.title), el("td", t.status), el("td", t.peMSP));
      const td = el("td"); td.append(el("span", String(t.flagCount), "badge" + (t.flagCount ? "" : " zero")));
      tr.append(td);
      tr.addEventListener("click", () => detail(t.tenderID));
      body.append(tr);
    }
  } catch (e) { $("msg").textContent = "Error: " + e.message; }
}

async function detail(id) {
  const sec = $("detail"); sec.hidden = false;
  $("dtitle").textContent = id;
  try {
    const [t, seal, bids, flags] = await Promise.all([
      j("/api/tenders/" + encodeURIComponent(id)),
      j("/api/tenders/" + encodeURIComponent(id) + "/seal").catch(() => null),
      j("/api/tenders/" + encodeURIComponent(id) + "/bids"),
      j("/api/tenders/" + encodeURIComponent(id) + "/flags"),
    ]);
    const meta = $("dmeta"); meta.replaceChildren();
    const add = (k, v) => { meta.append(el("dt", k), el("dd", String(v))); };
    add("Status", t.status); add("Method", t.method); add("Seal root", seal ? seal.root : "not sealed yet");
    const b = $("bids"); b.replaceChildren();
    if (Array.isArray(bids)) {
      const ul = el("ul"); for (const x of bids) ul.append(el("li", `${x.bidderID} ${x.status} ${x.price || ""} ${x.commitment}`)); b.append(ul);
    } else {
      b.append(el("p", `${bids.count} bid(s) committed; identities and prices appear after opening.`));
      const ul = el("ul"); for (const c of bids.commitments || []) ul.append(el("li", c)); b.append(ul);
    }
    const f = $("flags"); f.replaceChildren();
    if (!flags.length) f.append(el("li", "No flags."));
    for (const x of flags) f.append(el("li", `${x.code} (${x.subject}): ${x.detail}`));
  } catch (e) { $("dtitle").textContent = id + " - error: " + e.message; }
}

$("vform").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const out = $("vres"), tid = $("vt").value.trim(), c = $("vc").value.trim();
  try {
    const proof = await j("/api/tenders/" + encodeURIComponent(tid) + "/proof?commitment=" + encodeURIComponent(c));
    const r = await j("/api/verify", { method: "POST", body: JSON.stringify({ tenderID: tid, commitment: c, proof }) });
    out.textContent = r.included ? "Included in the sealed bid set" : "NOT included";
    out.className = r.included ? "ok" : "bad";
  } catch (e) { out.textContent = "Not verified: " + e.message; out.className = "bad"; }
});

loadTenders();
