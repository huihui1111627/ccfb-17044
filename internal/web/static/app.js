/* Dashboard logic: vanilla JS, no build step. */

const ALL_VERSIONS = ["v1", "v2", "v3", "v4"];
let typeDefs = [];

async function api(path, opts) {
  const res = await fetch(path, opts);
  const body = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(body.error || ("HTTP " + res.status));
  return body;
}

function toast(msg, isErr) {
  const box = document.getElementById("toast");
  const el = document.createElement("div");
  el.className = "toast-item" + (isErr ? " err" : "");
  el.textContent = msg;
  box.appendChild(el);
  setTimeout(() => el.remove(), 6000);
}

function fillSelect(sel, values, allowed) {
  sel.innerHTML = "";
  for (const v of values) {
    if (allowed && !allowed.includes(v)) continue;
    const o = document.createElement("option");
    o.value = v; o.textContent = v;
    sel.appendChild(o);
  }
}

function pct(part, total) {
  if (!total) return 100;
  return Math.round((part / total) * 1000) / 10;
}

function fmtTime(t) {
  if (!t) return "—";
  return new Date(t).toLocaleString();
}

function esc(s) {
  return String(s ?? "").replace(/[&<>"]/g, c =>
    ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" }[c]));
}

/* ---------- path query ---------- */

async function queryPath() {
  const typ = document.getElementById("path-type").value;
  const from = document.getElementById("path-from").value;
  const to = document.getElementById("path-to").value;
  const box = document.getElementById("path-result");
  try {
    const r = await api(`/api/types/${typ}/path?from=${from}&to=${to}`);
    box.innerHTML = `<b>${esc(typ)}</b>：<span class="pill">${esc(from)}</span>
      ${r.path.map((v, i) => (i ? ' <span class="muted">→</span> <span class="pill">' + esc(v) + "</span>" : "")).join("")}
      <div class="muted" style="margin-top:6px">共 ${r.hops} 跳，每一跳都是一个已注册的相邻转换器</div>`;
  } catch (e) {
    box.innerHTML = `<span class="err">${esc(e.message)}</span>`;
  }
}

/* ---------- overview ---------- */

function graphSVG(ov) {
  const w = 560, h = 120, step = 130, x0 = 50, y = 55, bw = 86, bh = 40;
  const existing = ov.versions.filter(v => v.exists);
  let edges = "";
  existing.forEach((v, i) => {
    if (i === 0) return;
    const x1 = x0 + (i - 1) * step + bw, x2 = x0 + i * step, xm = (x1 + x2) / 2;
    edges += `<path class="edge-line" d="M${x1},${y} L${x2},${y}" marker-end="url(#arr)"/>`;
    edges += `<text class="edge-label" x="${xm}" y="${y - 8}">相邻转换</text>`;
  }
  let nodes = "";
  existing.forEach((v, i) => {
    const x = x0 + i * step;
    const cls = "node-box" + (v.is_storage ? " storage" : v.decommissioned ? " off" : v.read_only ? " ro" : "");
    nodes += `<rect class="${cls}" x="${x}" y="${y - bh / 2}" width="${bw}" height="${bh}" rx="8"/>`;
    nodes += `<text class="node-text" x="${x + bw / 2}" y="${y + 4}">${v.version}</text>`;
  });
  return `<svg class="graph-svg" viewBox="0 0 ${w} ${h}">
    <defs><marker id="arr" markerWidth="8" markerHeight="8" refX="6" refY="3" orient="auto">
      <path d="M0,0 L6,3 L0,6 Z" fill="#8b98b3"/></marker></defs>${edges}${nodes}</svg>`;
}

function versionTags(v) {
  const tags = [];
  if (v.is_storage) tags.push(`<span class="tag storage">存储版本</span>`);
  if (v.read_only) tags.push(`<span class="tag ro">只读</span>`);
  if (v.decommissioned) tags.push(`<span class="tag off">已下线</span>`);
  return tags.join(" ");
}

function renderType(ov) {
  const allV = ALL_VERSIONS;
  const rows = ov.versions.map(v => {
    if (!v.exists) {
      return `<tr><td>${v.version}</td><td colspan="7" class="muted">该类型在此版本不存在（${esc(ov.type)} 从 ${ov.introduced_in} 才引入）</td></tr>`;
    }
    return `<tr>
      <td><b>${v.version}</b> ${versionTags(v)}</td>
      <td class="num">${v.reads}</td>
      <td class="num">${v.writes}</td>
      <td class="num">${v.stored_object_count}</td>
      <td class="num">${v.last_write_count}</td>
      <td class="muted">${fmtTime(v.last_client_use)}</td>
      <td class="row" style="gap:6px">
        <button onclick="toggleRO('${ov.type}','${v.version}',${v.read_only})">
          ${v.read_only ? "解除只读" : "设为只读"}</button>
        <button class="danger" onclick="decommission('${ov.type}','${v.version}')">下线</button>
        ${v.decommissioned ? `<button onclick="reactivate('${ov.type}','${v.version}')">重新启用</button>` : ""}
      </td></tr>`;
  }).join("");

  const m = ov.migration;
  const prog = pct(m.up_to_date, m.total);
  const storedBreakdown = Object.entries(m.by_stored_version)
    .map(([ver, n]) => `<span class="pill">${ver}: ${n}</span>`).join(" ");
  const verOpts = allV.filter(x => ov.versions.find(z => z.version === x && z.exists))
    .map(x => `<option value="${x}" ${x === m.storage_version ? "selected" : ""}>${x}</option>`).join("");

  return `<div class="panel">
    <h3>${esc(ov.type)} <span class="muted">（类型引入于 ${ov.introduced_in}）</span>
      <span style="flex:1"></span>
      <span class="muted">物理存储版本：</span><span class="tag storage">${m.storage_version}</span>
    </h3>
    ${graphSVG(ov)}
    <table>
      <thead><tr><th>版本</th><th>读次数</th><th>写次数</th><th>物理存于该版本的对象</th>
        <th>最后由该版本写入的对象</th><th>客户端最后使用</th><th>操作</th></tr></thead>
      <tbody>${rows}</tbody>
    </table>
    <div style="margin-top:14px">
      <div class="row" style="justify-content:space-between">
        <b>迁移到 ${m.storage_version} 的进度</b>
        <span class="num">${m.up_to_date} / ${m.total}（${prog}%），剩余 ${m.pending}</span>
      </div>
      <div class="bar ${m.pending ? "pending" : ""}" style="margin-top:6px">
        <i style="width:${prog}%"></i></div>
      <div class="muted" style="margin-top:6px">对象物理版本分布：${storedBreakdown || "—"}</div>
      <div class="controls">
        <label>切换存储版本
          <select id="sv-${ov.type}">${verOpts}</select></label>
        <button class="primary" onclick="switchStorage('${ov.type}')">切换（后台逐步重写）</button>
        <button onclick="migrateNow('${ov.type}')">立即重写一批</button>
        <button onclick="showLastWriters('${ov.type}')">查看仅被老客户端写过的对象</button>
      </div>
      ${ov.active_warnings.map(w => `<div class="warn">⚠ ${esc(w)}</div>`).join("")}
      <div id="lw-${ov.type}"></div>
    </div>
  </div>`;
}

async function loadOverview() {
  const data = await api("/api/overview");
  document.getElementById("overview").innerHTML = data.map(renderType).join("");
}

async function switchStorage(typ) {
  const v = document.getElementById("sv-" + typ).value;
  try {
    await api(`/api/types/${typ}/storage-version`, {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ version: v }),
    });
    toast(`${typ} 存储版本已切换为 ${v}，后台迁移开始收敛`);
    loadAll();
  } catch (e) { toast(e.message, true); }
}

async function migrateNow(typ) {
  try {
    const r = await api("/api/migrate", {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ batch: 100 }),
    });
    toast(`${typ} 本批重写 ${r.rewritten} 个，失败 ${r.failed} 个`);
    loadAll();
  } catch (e) { toast(e.message, true); }
}

async function toggleRO(typ, ver, currently) {
  try {
    await api(`/api/types/${typ}/versions/${ver}/readonly`, {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ read_only: !currently }),
    });
    loadAll();
  } catch (e) { toast(e.message, true); }
}

async function decommission(typ, ver) {
  const note = prompt(`下线 ${typ} ${ver}：仅当全部对象已迁出且无活跃客户端时允许。\n可填写备注（留空继续）：`, "");
  if (note === null) return;
  try {
    await api(`/api/types/${typ}/versions/${ver}/decommission`, {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ force: false, note }),
    });
    toast(`${typ} ${ver} 已下线`);
    loadAll();
  } catch (e) {
    if (confirm(e.message + "\n\n是否强制下线（忽略客户端活跃提醒）？")) {
      try {
        await api(`/api/types/${typ}/versions/${ver}/decommission`, {
          method: "POST", headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ force: true, note }),
        });
        toast("已强制下线");
        loadAll();
      } catch (e2) { toast(e2.message, true); }
    } else {
      toast(e.message, true);
    }
  }
}

async function reactivate(typ, ver) {
  try {
    await api(`/api/types/${typ}/versions/${ver}/reactivate`, { method: "POST" });
    loadAll();
  } catch (e) { toast(e.message, true); }
}

async function showLastWriters(typ) {
  const ver = prompt("按客户端写入版本统计（如 v1）：", "v1");
  if (!ver) return;
  try {
    const r = await api(`/api/types/${typ}/last-writers/${ver}`);
    const shown = r.ids.slice(0, 50).map(esc).join(", ");
    document.getElementById("lw-" + typ).innerHTML =
      `<div class="warn" style="margin-top:8px">最后由 ${ver} 客户端写入的对象共 ${r.count} 个：
       ${shown || "（无）"}${r.ids.length > 50 ? " …" : ""}</div>`;
  } catch (e) { toast(e.message, true); }
}

/* ---------- failures ---------- */

async function loadFailures() {
  const list = await api("/api/failures");
  const box = document.getElementById("failures");
  if (!list.length) { box.innerHTML = `<span class="muted">暂无失败记录</span>`; return; }
  box.innerHTML = `<table><thead><tr><th>时间</th><th>类型</th><th>对象</th>
    <th>从</th><th>到</th><th>尝试次数</th><th>错误</th></tr></thead><tbody>` +
    list.slice().reverse().map(f => `<tr>
      <td class="muted">${fmtTime(f.failed_at)}</td><td>${esc(f.type)}</td>
      <td>${esc(f.id)}</td><td>${f.from}</td><td>${f.to}</td>
      <td class="num">${f.attempt}</td><td class="err">${esc(f.error)}</td></tr>`).join("") +
    "</tbody></table>";
}

async function clearFailures() {
  await api("/api/failures", { method: "DELETE" });
  loadFailures();
}

/* ---------- object browser ---------- */

async function browse() {
  const typ = document.getElementById("br-type").value;
  const ver = document.getElementById("br-ver").value;
  const box = document.getElementById("browser");
  try {
    const rows = await api(`/api/types/${typ}/versions/${ver}/objects`);
    document.getElementById("br-count").textContent = `共 ${rows.length} 个对象（按 ${ver} 视图）`;
    if (!rows.length) { box.innerHTML = `<span class="muted">无结果——该类型可能在此版本中不存在</span>`; return; }
    box.innerHTML = `<table><thead><tr><th>ID</th><th>物理版本</th><th>最后写入版本</th>
      <th>对象内容（${ver} 字段）</th></tr></thead><tbody>` +
      rows.slice(0, 200).map(r => `<tr>
        <td>${esc(r.id)}</td><td>${r.stored_version}</td><td>${r.last_write_version}</td>
        <td><details><summary>查看字段</summary><pre>${esc(JSON.stringify(r.object, null, 2))}</pre></details></td>
      </tr>`).join("") + "</tbody></table>" +
      (rows.length > 200 ? `<div class="muted">仅显示前 200 行</div>` : "");
  } catch (e) {
    box.innerHTML = `<span class="err">${esc(e.message)}</span>`;
  }
}

/* ---------- bootstrap ---------- */

async function loadAll() {
  try {
    await Promise.all([loadOverview(), loadFailures()]);
  } catch (e) { toast(e.message, true); }
}

async function init() {
  typeDefs = await api("/api/types");
  const types = typeDefs.map(d => d.name);
  for (const id of ["path-type", "br-type"]) {
    fillSelect(document.getElementById(id), types);
  }
  fillSelect(document.getElementById("path-from"), ALL_VERSIONS);
  fillSelect(document.getElementById("path-to"), ALL_VERSIONS);
  fillSelect(document.getElementById("br-ver"), ALL_VERSIONS);
  document.getElementById("path-to").value = "v4";

  const syncPathVersions = () => {
    const t = typeDefs.find(d => d.name === document.getElementById("path-type").value);
    fillSelect(document.getElementById("path-from"), ALL_VERSIONS, t.versions);
    fillSelect(document.getElementById("path-to"), ALL_VERSIONS, t.versions);
  };
  const syncBrVersions = () => {
    const t = typeDefs.find(d => d.name === document.getElementById("br-type").value);
    fillSelect(document.getElementById("br-ver"), ALL_VERSIONS, t.versions);
  };
  document.getElementById("path-type").onchange = syncPathVersions;
  document.getElementById("br-type").onchange = syncBrVersions;
  syncPathVersions();
  syncBrVersions();

  document.getElementById("refresh").onchange = e => {
    if (window.__timer) clearInterval(window.__timer);
    const ms = parseInt(e.target.value, 10);
    if (ms) window.__timer = setInterval(loadAll, ms);
  };
  window.__timer = setInterval(loadAll, 3000);
  loadAll();
}
init();
