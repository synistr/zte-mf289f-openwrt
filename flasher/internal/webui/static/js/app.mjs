// Controller: binds the static page to the JSON/SSE API. All browser globals
// come in through `env`, so tests can run the app against a fake DOM.
//
// Flow: three setup screens (router, version, Wi-Fi), then a guided run. The
// run starts read-only and restart actions by itself (see nextAction in
// logic.mjs). Both writes need a ticked checkbox and a click.
import { detectLang, makeTranslator } from "./i18n.mjs";
import { esc, fmtSize, ICON } from "./dom.mjs";
import { blockReason, currentTask, deriveView, nextAction, routerVerdict, RUN_TASKS, stateForDevice, taskDone } from "./logic.mjs";
import * as R from "./render.mjs";

const THEMES = ["auto", "light", "dark"];
const SETUP = ["router", "version", "wifi"];
const POLL_MS = 3000;
const ISSUE_URL = "https://github.com/synistr/zte-openwrt-flasher/issues/new?template=compatibility_report.yml";
const CHECK = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 12.5 10 17 19 7"/></svg>';
const CROSS = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 6l12 12M18 6 6 18"/></svg>';
// Re-rendered spinners start at the angle the previous one had reached, so
// frequent progress updates do not restart the rotation.
const SPIN_MS = 800;
const spinner = () => `<span class="spin" style="animation-delay:-${Date.now() % SPIN_MS}ms"></span>`;

export function createApp(env) {
  const doc = env.document;
  const win = env.window || {};
  const storage = env.localStorage;
  const fetchFn = env.fetch;
  const setTimer = env.setTimeout || (() => 0);
  const clearTimer = env.clearTimeout || (() => {});
  const setIntv = env.setInterval || (() => 0);
  const clearIntv = env.clearInterval || (() => {});

  const $ = (id) => doc.getElementById(id);
  const hide = (el, hidden) => el?.classList.toggle("hidden", Boolean(hidden));
  const setText = (id, text) => { const el = $(id); if (el && el.textContent !== text) el.textContent = text; };
  const setHTML = (id, html) => { const el = $(id); if (el && el.innerHTML !== html) el.innerHTML = html; };
  const all = (sel) => Array.from(doc.querySelectorAll?.(sel) || []);
  const token = doc.querySelector?.('meta[name="session-token"]')?.getAttribute("content") || "";

  let lang = detectLang(win.location?.search, storage, env.navigator);
  const t = makeTranslator(() => lang);
  let theme = readPref("zte2wrt_theme", THEMES, "auto");
  let raw = null;
  let st = null;
  let view = null;
  let profiles = [];
  let specs = [];
  let logs = [];
  let logFilter = "all";
  let screen = "router";
  let method = "auto";
  let wifiOn = true;
  let versionMode = "rec";
  let targetVersion = "25.12.6";
  let manualDevice = false;
  let renderedDefaults = null;
  // Reports
  let reportService = false;
  let reportHost = "";
  let seenTried = "";
  let seenArmed = "";
  let shareTried = false;
  let shareSending = false;
  const issueBodies = new Map();
  // Guided run
  let armed = false;
  let attempted = new Set();
  let pending = null;
  let stopInfo = null;
  let errorBaseline = "";
  let freshImages = false;
  // Router search and link readout
  let autoProbed = false;
  let probeSent = false;
  let link = { host: "", pts: [], ms: null };
  let reach = false;
  let pollTimer = 0;
  let pollInFlight = false;
  let events = null;

  function readPref(key, allowed, fallback) {
    try {
      const v = storage?.getItem(key);
      return allowed.includes(v) ? v : fallback;
    } catch {
      return fallback;
    }
  }
  function writePref(key, value) {
    try { storage?.setItem(key, value); } catch {}
  }

  // ---------- model and version ----------
  const selectedDevice = () => $("deviceProfileSelect").value || "mf289f";
  const profileOf = (id) => profiles.find((p) => (p.id || p.ID) === id);
  const modelName = (id) => profileOf(id)?.model || (id ? `ZTE ${String(id).toUpperCase()}` : t("common.unknown"));
  const shortModel = (id) => (profileOf(id) ? String(id).toUpperCase() : modelName(id).replace(/^ZTE /, ""));
  const selectedVersion = () => (versionMode === "rec" ? targetVersion : ($("openwrtVersionInput").value || "").trim());
  const rootfsMTD = () => `mtd${profileOf(selectedDevice())?.rootfs_mtd ?? 17}`;

  // Only initialization, detection and a user change may set the model.
  function selectDevice(id) {
    const profile = profileOf(id);
    if (!profile) return;
    $("deviceProfileSelect").value = id;
    specs = profile.partitions || profile.Partitions || [];
    const mf286d = id === "mf286d";
    const hostname = mf286d ? "MF286D-OpenWrt" : "MF289F-OpenWrt";
    $("wifiHostname").value = hostname;
    $("wifiSSID2G").value = hostname + "-2G";
    $("wifiSSID5G").value = hostname + "-5G";
    $("wifiMultiCoreChk").checked = !mf286d;
    $("wifiMultiCoreChk").disabled = mf286d;
    setText("wifiCoresSub", t(mf286d ? "ui.wifi.coresNA" : "ui.wifi.coresSub"));
    renderedDefaults = null;
    hide($("renderedDefaultsBox"), true);
  }

  function fillProfiles() {
    $("deviceProfileSelect").innerHTML = profiles.map((p) => `<option value="${esc(p.id)}">${esc(p.model)}</option>`).join("");
  }

  // ---------- i18n, theme ----------
  function applyI18n() {
    if (doc.documentElement) doc.documentElement.lang = lang;
    doc.title = "ZTE2WRT";
    for (const el of all("[data-i18n]")) el.textContent = t(el.dataset.i18n);
    for (const el of all("[data-i18n-placeholder]")) el.setAttribute("placeholder", t(el.dataset.i18nPlaceholder));
    for (const el of all("[data-i18n-aria]")) el.setAttribute("aria-label", t(el.dataset.i18nAria));
    for (const [id, l] of [["langDE", "de"], ["langEN", "en"]]) {
      $(id).classList.toggle("active", lang === l);
      $(id).setAttribute("aria-pressed", String(lang === l));
    }
    setText("wifiPassToggle", t($("wifiWPA2Key").type === "password" ? "common.show" : "common.hide"));
    setText("wifiCoresSub", t(selectedDevice() === "mf286d" ? "ui.wifi.coresNA" : "ui.wifi.coresSub"));
    renderTheme();
    renderLogs();
    if (renderedDefaults) renderDefaults();
    render();
  }

  function setLanguage(l) {
    if (l !== "de" && l !== "en") return;
    lang = l;
    writePref("mf289f_lang", l);
    applyI18n();
  }

  function renderTheme() {
    if (doc.documentElement?.dataset) doc.documentElement.dataset.theme = theme;
    const btn = $("themeBtn");
    btn.innerHTML = theme === "light" ? ICON.sun : theme === "dark" ? ICON.moon : ICON.auto;
    btn.setAttribute("aria-label", t(`theme.${theme}`));
    btn.title = t(`theme.${theme}`);
  }

  // ---------- feedback ----------
  function toast(msg, kind = "info") {
    const box = $("toastBox");
    if (!box || !doc.createElement) return;
    const el = doc.createElement("div");
    el.className = `toast toast-${kind}`;
    el.setAttribute("role", kind === "error" ? "alert" : "status");
    el.innerHTML = `${kind === "error" ? ICON.warn : kind === "ok" ? ICON.check : ICON.info}<span>${esc(msg)}</span>`;
    box.appendChild(el);
    setTimer(() => el.remove(), kind === "error" ? 8000 : 4000);
  }

  async function copyText(text, okKey = "toast.copied") {
    try {
      await env.navigator.clipboard.writeText(text);
      toast(t(okKey), "ok");
    } catch {
      toast(t("toast.copyFailed"), "error");
    }
  }

  // ---------- API ----------
  async function parse(resp) {
    const data = await resp.json().catch(() => ({}));
    if (!resp.ok) {
      const msg = data.error || `HTTP ${resp.status}`;
      toast(msg, "error");
      throw new Error(msg);
    }
    return data;
  }
  function apiPost(path, body = {}) {
    return fetchFn(path, {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-Session-Token": token, "X-UI-Lang": lang },
      body: JSON.stringify(body),
    }).then(parse);
  }
  function apiUpload(path, file) {
    const fd = new env.FormData();
    fd.append("file", file);
    return fetchFn(path, { method: "POST", headers: { "X-Session-Token": token, "X-UI-Lang": lang }, body: fd }).then(parse);
  }
  const fire = (path, body) => apiPost(path, body).catch(() => {});

  const stockConn = () => ({ router_ip: $("s1RouterIP").value.trim() || "192.168.0.1", local_ip: $("s1LocalIP").value.trim() });
  const s1SSH = () => ({
    host: $("s1SSHHost").value.trim() || "192.168.0.1", port: Number($("s1SSHPort").value) || 22,
    user: $("s1SSHUser").value.trim() || "root", password: $("s1SSHPass").value,
  });
  const s2SSH = () => ({
    host: $("s2Host").value.trim() || "192.168.1.1", port: Number($("s2Port").value) || 22,
    user: $("s2User").value.trim() || "root", password: $("s2Pass").value,
  });
  const wifiCfg = () => ({
    hostname: $("wifiHostname").value, country: $("wifiCountry").value, ssid_2g: $("wifiSSID2G").value,
    ssid_5g: $("wifiSSID5G").value, wpa2_key: $("wifiWPA2Key").value, enable_multicore_tuning: $("wifiMultiCoreChk").checked,
  });

  async function detectIP({ quiet = false } = {}) {
    const target = $("s1RouterIP").value.trim() || "192.168.0.1";
    try {
      const r = await fetchFn(`/api/network/detect-ip?target=${encodeURIComponent(target)}`, { headers: { "X-UI-Lang": lang } });
      const d = await r.json().catch(() => ({}));
      if (!r.ok || !d.local_ip) {
        if (!quiet) toast(d.error || t("toast.detectFailed"), "error");
        return false;
      }
      $("s1LocalIP").value = d.local_ip;
      if (!quiet) toast(t("toast.detectedIP", { ip: d.local_ip }), "ok");
      return true;
    } catch {
      if (!quiet) toast(t("toast.detectFailed"), "error");
      return false;
    }
  }
  async function ensureLocalIP() {
    if (!$("s1LocalIP").value.trim()) await detectIP({ quiet: true });
  }

  function stage1Payload(mode) {
    const base = { device_id: selectedDevice(), mode };
    if (mode === "execute") {
      // The click on the red button of the question screen is the confirmation.
      Object.assign(base, { image_sha256: raw?.initramfs?.sha256, sysupgrade_sha256: raw?.sysupgrade?.sha256, confirm: true });
    }
    if (method === "ssh") return ["/api/stage1/ssh/run", { ...s1SSH(), ...base }];
    return [method === "relay" ? "/api/stage1/relay/start" : "/api/stage1/auto/run", { ...stockConn(), ...base }];
  }

  async function runStockProbe() {
    autoProbed = true;
    probeSent = true;
    await ensureLocalIP();
    fire("/api/stock/probe", stockConn());
  }

  // Requests the autopilot may send. None of them writes to the router's flash.
  async function request(key) {
    const dev = selectedDevice();
    const version = selectedVersion();
    const dir = $("backupDirInput").value.trim();
    if (["backup", "backupRelay", "preflight", "reboot"].includes(key) && method !== "ssh") await ensureLocalIP();
    switch (key) {
      case "initramfs": return apiPost("/api/images/download-initramfs", { version, device_id: dev });
      case "asu": return apiPost("/api/images/build-asu", { version, device_id: dev, wifi: wifiCfg() });
      case "sysupgrade": return apiPost("/api/images/download-sysupgrade", { version, device_id: dev });
      case "backup": return apiPost("/api/backup/auto/start", { ...stockConn(), dir, device_id: dev });
      case "backupRelay": return apiPost("/api/backup/relay/start", { ...stockConn(), dir, device_id: dev });
      case "backupSSH": return apiPost("/api/backup/ssh/start", { ...s1SSH(), dir });
      case "preflight": return apiPost(...stage1Payload("preflight"));
      case "reboot":
        return method === "ssh"
          ? apiPost("/api/stage1/ssh/reboot", { ...s1SSH(), confirm_reboot: true })
          : apiPost("/api/stage1/auto/reboot", { ...stockConn(), confirm_reboot: true });
      case "inspect": return apiPost("/api/stage2/inspect", s2SSH());
      case "wait": return apiPost("/api/stage2/wait-reboot", { ...s2SSH(), initial_delay_s: 30, timeout_s: 180 });
      case "verify": return apiPost("/api/postinstall/verify", s2SSH());
      default: return null;
    }
  }

  // ---------- GitHub reports ----------
  // Report bodies stay in English: they are read by the maintainer, not the user.
  const cell = (v) => String(v ?? "").replace(/\r?\n/g, " ").replace(/\|/g, "\\|");
  const stockFirmware = () => raw?.stock_root?.firmware || raw?.stock_firmware || "";

  function reportBody(result, extra = [], tail = "") {
    const rows = [
      ["ZTE2WRT", st.version || "?"],
      ["Model", `${modelName(selectedDevice())} (\`${selectedDevice()}\`)`],
      ["Stock firmware", stockFirmware() ? `\`${stockFirmware()}\`` : "unknown"],
      ["OpenWrt", st.post_install?.openwrt_release || selectedVersion()],
      ["Connection", method],
      ...extra,
    ];
    const ws = st.workspace_dir || "";
    const text = [`**Result:** ${result}`, "", "| Field | Value |", "|---|---|", ...rows.map(([k, v]) => `| ${cell(k)} | ${cell(v)} |`)].join("\n") + tail;
    return ws ? text.split(ws).join("<workspace>") : text;
  }

  function logTail(n = 40) {
    const lines = logs.slice(-n).map((e) => `${e.time} [${e.level}] ${e.message}`).join("\n");
    return lines ? `\n\n<details><summary>Log, last ${n} lines</summary>\n\n\`\`\`\n${lines}\n\`\`\`\n</details>` : "";
  }

  // Prefills the issue form's report field; long reports go to the clipboard instead.
  function issueLink(id, title, body) {
    const base = `${ISSUE_URL}&title=${encodeURIComponent(title)}`;
    const full = `${base}&report=${encodeURIComponent(body)}`;
    const fits = full.length <= 7500;
    $(id).href = fits ? full : base;
    $(id).dataset.copy = fits ? "" : "1";
    issueBodies.set(id, body);
  }

  function failureReport() {
    const task = currentTask(st, view, ctx());
    const name = task ? t(`ui.task.${task.id}`, { v: selectedVersion() }) : "";
    const extra = [["Stopped at", task?.id || "?"], ["Error", st.last_error || "no error message"]];
    const device = st.support_report?.markdown ? `\n\n${st.support_report.markdown}` : "";
    issueLink("stopReportLink", `[Compatibility]: ${shortModel(selectedDevice())} ${stockFirmware() || ""} stopped at ${task?.id || "?"}`.replace(/\s+/g, " "), reportBody(`stopped at "${name}"`, extra, logTail() + device));
  }

  // A router without access: only what the user can see themselves.
  function noAccessReport() {
    const acc = raw.router_access || {};
    const rows = [
      ["ZTE2WRT", st.version || "?"],
      ["Stock firmware", acc.firmware ? `\`${acc.firmware}\`` : "unknown"],
      ["Router check", acc.reason || "?"],
      ["Error", raw.last_error || "no error message"],
      ["Connection", method],
    ];
    const ws = st.workspace_dir || "";
    let body = ["**Result:** no root access", "", "| Field | Value |", "|---|---|", ...rows.map(([k, val]) => `| ${cell(k)} | ${cell(val)} |`)].join("\n") + logTail();
    if (ws) body = body.split(ws).join("<workspace>");
    issueLink("noAccessReportLink", `[No access]: ${acc.firmware || "unknown firmware"}`, body);
  }

  function worksReport() {
    const p = st.post_install || {};
    const extra = [["Final check", p.all_healthy ? (p.warnings?.length ? `healthy, ${p.warnings.length} notes` : "healthy") : "not healthy"]];
    issueLink("doneGithubLink", `[Works]: ${modelName(selectedDevice())}, ${stockFirmware() || "unknown firmware"}`, reportBody("it worked", extra));
  }

  const reportedKey = () => `zte2wrt_reported:${selectedDevice()}:${stockFirmware()}:${st.post_install?.openwrt_release || ""}`;

  async function sendSuccess() {
    if (shareSending) return;
    shareTried = true;
    shareSending = true;
    try {
      const r = await fetchFn("/api/report/success", {
        method: "POST",
        headers: { "Content-Type": "application/json", "X-Session-Token": token, "X-UI-Lang": lang },
        body: "{}",
      });
      if (r.ok && r.status !== 202) writePref(reportedKey(), "1");
    } catch {}
    shareSending = false;
    render();
  }

  // Anonymous reports share one setting: the router-screen tick and the Wi-Fi tick.
  function setReports(on) {
    writePref("zte2wrt_share", on ? "1" : "0");
    $("shareResultChk").checked = on;
    $("seenChk").checked = on;
    if (!on && reportService && raw?.success_pending) {
      fetchFn("/api/report/success", {
        method: "POST",
        headers: { "Content-Type": "application/json", "X-Session-Token": token, "X-UI-Lang": lang },
        body: JSON.stringify({ action: "disarm" }),
      }).catch(() => {});
    }
  }

  // Early "seen" report for untested firmware or an unknown flash layout. While
  // the box stays ticked the server holds it ("armed"); it goes out when the
  // user leaves this step, closes the page, or quits ZTE2WRT.
  const seenFirmware = () => raw?.stock_root?.firmware || raw?.router_access?.firmware || "";
  const seenKey = () => `zte2wrt_seen:${seenFirmware()}:${routerVerdict(raw).state}`;
  const seenEligible = (v) => reportService && (
    (["untested", "unsupported"].includes(v.state) && (raw.router_layout?.partitions || []).length > 0) ||
    (v.state === "noaccess" && seenFirmware().length >= 2));
  const seenSentBefore = () => Boolean(raw?.seen_report?.issue_url) || readPref(seenKey(), ["1"], "") === "1";

  function postSeen(action, keepalive = false) {
    return fetchFn("/api/report/seen", {
      method: "POST",
      keepalive,
      headers: { "Content-Type": "application/json", "X-Session-Token": token, "X-UI-Lang": lang },
      body: JSON.stringify({ action }),
    });
  }

  // Sends now if the box is ticked; used when the user leaves this step.
  async function flushSeen(keepalive = false) {
    const key = seenKey();
    if (!raw || !seenEligible(routerVerdict(raw)) || !$("seenChk").checked || seenSentBefore() || seenTried === key) return;
    seenTried = key;
    try {
      const r = await postSeen("send", keepalive);
      if (r.ok) writePref(key, "1");
    } catch {}
    render();
  }

  function renderSeen(v) {
    const show = seenEligible(v);
    hide($("seenRow"), !show);
    hide($("seenPeek"), !show);
    if (!show) return;
    setText("seenPeekBtn", t($("seenPeekText").classList.contains("hidden") ? "ui.peek.show" : "ui.peek.hide"));
    setText("seenLabel", t(v.state === "noaccess" ? "ui.seen.labelNoAccess" : "ui.seen.label"));
    const key = seenKey();
    const sr = raw.seen_report;
    const sent = seenSentBefore();
    const sending = seenTried === key && !sent && !sr?.error;
    $("seenChk").disabled = sent || sending;
    if (sent) {
      setHTML("seenSub", `${esc(t("ui.seen.sent"))}${sr?.issue_url ? ` <a href="${esc(sr.issue_url)}" target="_blank" rel="noopener">${esc(t("ui.share.view"))}</a>` : ""}`);
    } else {
      setText("seenSub", sending ? t("ui.seen.sending") : sr?.error && seenTried === key ? t("ui.seen.failed") : t("ui.seen.sub"));
    }
    // Tell the server whether to send it on exit.
    const want = !sent && !sending && $("seenChk").checked ? key : "";
    if (want !== seenArmed) {
      seenArmed = want;
      postSeen(want ? "arm" : "disarm").catch(() => {});
    }
  }

  // "See what's sent": the exact router-screen report from the server, and the
  // success report's fields with what is known before the install.
  const peekText = (payload) => `${t("ui.peek.where", { host: reportHost || "?" })}\n\n${JSON.stringify(payload, null, 2)}`;

  function togglePeek(id) {
    const open = $(`${id}Text`).classList.contains("hidden");
    hide($(`${id}Text`), !open);
    $(`${id}Btn`).setAttribute("aria-expanded", String(open));
    setText(`${id}Btn`, t(open ? "ui.peek.hide" : "ui.peek.show"));
    return open;
  }

  async function toggleSeenPeek() {
    if (!togglePeek("seenPeek")) return;
    setText("seenPeekText", "…");
    try {
      const r = await postSeen("preview");
      const data = await r.json();
      setText("seenPeekText", r.ok ? peekText(data) : data.error || "");
    } catch {}
  }

  function sharePreview() {
    const dev = selectedDevice();
    const multi = $("wifiMultiCoreChk");
    return {
      kind: "works",
      tool_version: st?.version || "",
      device_id: dev,
      model: modelName(dev),
      firmware: stockFirmware(),
      firmware_tested: Boolean(raw?.stock_root?.verified_firmware ?? raw?.stock_firmware_verified),
      openwrt_release: selectedVersion(),
      warnings: t("ui.peek.later"),
      multicore_tuning: Boolean(multi.checked && !multi.disabled),
    };
  }

  function renderSharePeek() {
    hide($("sharePeek"), !reportService);
    const open = !$("sharePeekText").classList.contains("hidden");
    setText("sharePeekBtn", t(open ? "ui.peek.hide" : "ui.peek.show"));
    if (open) setText("sharePeekText", peekText(sharePreview()));
  }

  // ---------- guided run ----------
  const ctx = () => ({ method, wifi: wifiOn, attempted, reachable: reach, freshImages });

  function arm() {
    armed = true;
    attempted = new Set();
    stopInfo = null;
    pending = null;
    errorBaseline = raw?.last_error || "";
  }
  function disarm(info) {
    armed = false;
    pending = null;
    stopInfo = info;
  }

  // Starting from setup builds images from the current choices, unless the
  // temporary system is already written.
  function startRun(withWifi) {
    wifiOn = withWifi;
    arm();
    freshImages = Boolean(raw && view && !taskDone("write1", st, view));
    showScreen("run");
  }

  function send(key, promise) {
    pending = { key, sawBusy: false };
    errorBaseline = raw?.last_error || "";
    Promise.resolve(promise).then(
      () => setTimer(() => {
        // The task may finish before its busy state reaches us.
        if (pending?.key === key && !pending.sawBusy && !raw?.busy) { pending = null; render(); }
      }, 1500),
      () => { if (pending?.key === key) { disarm({ kind: "error", task: currentTask(st, view, ctx())?.id }); render(); } }
    );
  }

  // A sent request is done once the server reported it busy and then idle.
  // Runs before drawing, so the screen never shows a finished task as pending.
  function settlePending() {
    if (!pending || !raw) return;
    if (raw.busy) pending.sawBusy = true;
    else if (pending.sawBusy) pending = null;
  }

  function autopilot() {
    if (!armed || !raw || screen !== "run" || pending) return;
    if (freshImages && attempted.has("initramfs") && (attempted.has("asu") || attempted.has("sysupgrade")) && view.g.images_ready) freshImages = false;
    if (!raw.busy && raw.last_error && raw.last_error !== errorBaseline) {
      disarm({ kind: "error", task: currentTask(st, view, ctx())?.id });
      renderRun();
      return;
    }
    const a = nextAction(st, view, ctx());
    if (a.kind === "call") {
      attempted.add(a.key);
      send(a.key, request(a.key));
    } else if (a.kind === "stuck" || a.kind === "stop") {
      disarm({ kind: a.key === "critical" ? "critical" : "stuck", task: a.task });
      renderRun();
    } else if (a.kind === "done") {
      armed = false;
    }
  }

  // ---------- rendering ----------
  function renderState(state) {
    raw = state;
    const verdict = routerVerdict(raw);
    if (verdict.deviceId && !manualDevice && verdict.deviceId !== selectedDevice()) selectDevice(verdict.deviceId);
    if (!$("backupDirInput").value && raw.backup_dir) $("backupDirInput").value = raw.backup_dir;
    render();
  }

  function render() {
    if (!raw) return;
    const dev = selectedDevice();
    st = stateForDevice(raw, dev, (model) => t("status.modelMismatch", { model }));
    view = deriveView(st, dev, specs);
    settlePending();
    setText("workspacePath", st.workspace_dir || "");
    setText("appVersion", st.version ? t("version.label", { v: st.version }) : "");
    renderStepper();
    renderSetup();
    renderSharePeek();
    renderRun();
    renderSupport();
    renderCritical();
    // The drawer only shows diagnostics; a malformed report must not stop the run.
    try { renderDrawer(); } catch (err) { setHTML("drawerReports", `<p class="small">${esc(String(err))}</p>`); }
    syncLinkTarget();
    updatePolling();
    autopilot();
  }

  function renderStepper() {
    const task = screen === "run" ? currentTask(st, view, ctx()) : null;
    const done = screen === "run" && !task;
    const cur = screen !== "run" ? 0 : done ? 5 : task.step;
    const bad = screen === "run" && stopInfo && stopInfo.kind !== "user";
    const total = specs.reduce((sum, p) => sum + Number(p.expected_size || 0), 0);
    const notes = [
      `${shortModel(selectedDevice())}, ${selectedVersion()}`,
      t("ui.note.backup", { size: fmtSize(total) }),
      t("ui.note.temp"),
      `OpenWrt ${st.post_install?.openwrt_release || selectedVersion()}`,
      "",
    ];
    for (let n = 1; n <= 5; n++) {
      const k = n - 1;
      const li = $(`stp${n}`);
      li.className = k < cur ? "done" : k === cur ? (bad ? "now bad" : "now") : "";
      if (k === cur) li.setAttribute("aria-current", "step"); else li.removeAttribute("aria-current");
      setHTML(`stp${n}N`, k < cur ? CHECK : String(n));
      setText(`stp${n}Note`, k < cur ? notes[k] : "");
    }
  }

  // ----- setup screens -----
  function showScreen(name) {
    screen = name;
    hide($("scrRouter"), name !== "router");
    hide($("scrVersion"), name !== "version");
    hide($("scrWifi"), name !== "wifi");
    hide($("scrRun"), name !== "run");
    hide($("setupFoot"), name === "run");
    $("main")?.focus?.({ preventScroll: true });
    win.scrollTo?.({ top: 0 });
    render();
  }

  function routerReady() {
    const v = routerVerdict(raw || {});
    if (raw?.busy) return [false, "ui.need.router"];
    if (v.state === "unsupported") return [false, "ui.need.unsupported"];
    if (v.state === "tested") return [true, ""];
    if (v.state === "untested") return $("ackUntested").checked ? [true, ""] : [false, "ui.need.ack"];
    return manualDevice ? [true, ""] : [false, "ui.need.router"];
  }

  function renderSetup() {
    if (screen === "run") return;
    renderRouter();
    renderVersion();
    const idx = SETUP.indexOf(screen);
    $("btnBack").classList.toggle("gone", idx === 0);
    hide($("btnNoWifi"), screen !== "wifi");
    let ok = true;
    let note = "";
    if (screen === "router") [ok, note] = routerReady();
    else if (screen === "version" && !selectedVersion()) [ok, note] = [false, "ui.need.version"];
    else if (screen === "wifi") {
      const pass = $("wifiWPA2Key").value;
      if (pass.length < 8 || pass.length > 63) [ok, note] = [false, "ui.need.pass"];
      else note = "ui.startNote";
    }
    if (raw?.busy && screen !== "router") ok = false;
    setText("btnNext", t(screen === "wifi" ? "ui.start" : "ui.continue"));
    $("btnNext").disabled = !ok;
    $("btnNoWifi").disabled = Boolean(raw?.busy);
    setText("footNote", note ? t(note) : "");
  }

  function liveLine(prefix, icon, title, sub, bad = false) {
    $(prefix).classList.toggle("bad", bad);
    setHTML(`${prefix}Icon`, icon === "spin" ? spinner() : icon === "wait" ? '<span class="wait"></span>' : icon === "ok" ? CHECK : CROSS);
    setText(`${prefix}Title`, title);
    setText(`${prefix}Sub`, sub);
  }

  function renderRouter() {
    const v = routerVerdict(raw);
    const root = raw.stock_root;
    const layout = raw.router_layout;
    const ip = $("s1RouterIP").value.trim() || "192.168.0.1";
    const probing = Boolean(raw.busy && probeSent && !root);
    hide($("routerLive"), Boolean(root));
    if (!root) {
      if (probing) liveLine("routerLive", "spin", t("ui.router.reading"), t("ui.router.readingSub"));
      else if ((probeSent && raw.last_error) || raw.router_access?.failed) liveLine("routerLive", "x", t("ui.router.failed", { ip }), t("ui.router.failedSub"), true);
      else liveLine("routerLive", "spin", t("ui.router.looking", { ip }), t("ui.router.lookingSub"));
    }
    hide($("routerDevice"), !root);
    if (root) {
      const closest = layout?.closest;
      const layoutText = layout?.match
        ? t("ui.dev.layoutMatch", { model: shortModel(layout.device_id) })
        : layout?.checked
        ? t("ui.dev.layoutNone", { model: shortModel(closest), n: (layout.diffs || []).length })
        : t("ui.dev.layoutUnread");
      const tested = profileOf(v.deviceId)?.stock_firmware;
      const testedText = v.state === "tested" ? t("ui.dev.testedYes")
        : v.state === "untested" && tested ? t("ui.dev.testedNo", { list: tested }) : t("ui.dev.testedNa");
      setHTML("routerDevice", [
        [t("ui.dev.model"), `<b>${esc(v.deviceId ? modelName(v.deviceId) : t("common.unknown"))}</b>`],
        [t("ui.dev.firmware"), `<span class="mono">${esc(root.firmware || "")}</span>`],
        [t("ui.dev.layout"), esc(layoutText)],
        [t("ui.dev.tested"), esc(testedText)],
      ].map(([k, val]) => `<dt>${esc(k)}</dt><dd>${val}</dd>`).join(""));
    }
    hide($("untestedBox"), v.state !== "untested");
    if (v.state === "untested") setText("untestedBody", t("ui.v.untestedBody", { model: shortModel(v.deviceId) }));
    else $("ackUntested").checked = false;
    hide($("unsupportedBox"), v.state !== "unsupported");
    if (v.state === "unsupported") {
      setText("diffExpectHead", t("ui.v.colExpect", { model: shortModel(layout.closest) }));
      const part = (name, size) => `${esc(String(name || "").replace(/^0:/, ""))} ${esc(fmtSize(size))}`;
      setHTML("diffRows", (layout.diffs || []).map((d) =>
        `<tr><td>${esc(d.mtd)}</td><td>${part(d.expected_name, d.expected_size)}</td><td>${d.missing ? esc(t("ui.v.missing")) : part(d.found_name, d.found_size)}</td></tr>`).join(""));
    }
    hide($("unknownBox"), v.state !== "unknown");
    renderSeen(v);
    // One main action per state: report an unknown router, or retry a failed check.
    hide($("btnSupportReport"), !["unsupported", "unknown"].includes(v.state));
    $("btnSupportReport").disabled = Boolean(raw.busy);
    hide($("noAccessReportLink"), v.state !== "noaccess");
    if (v.state === "noaccess") noAccessReport();
    hide($("btnStockProbe"), v.state === "unsupported");
    $("btnStockProbe").disabled = Boolean(raw.busy) || method === "ssh";
    hide($("routerSupported"), v.state !== "none");
    const models = profiles.map((p) => p.model);
    const list = models.length > 1 ? `${models.slice(0, -1).join(", ")}${t("ui.and")}${models[models.length - 1]}` : models.join("");
    setHTML("routerSupported", `${esc(t("ui.supported", { list }))} <a href="${ISSUE_URL}" target="_blank" rel="noopener">${esc(t("ui.request"))}</a>`);
  }

  function renderVersion() {
    setText("verRecName", targetVersion);
    $("verRecommended").setAttribute("aria-checked", String(versionMode === "rec"));
    $("verOther").setAttribute("aria-checked", String(versionMode === "other"));
    hide($("versionOtherField"), versionMode !== "other");
    setText("versionLead", t("ui.version.lead", { model: modelName(selectedDevice()) }));
  }

  // ----- run view -----
  const taskName = (id) => t(`ui.task.${id}`, { v: selectedVersion() });

  function renderTasks(task, action) {
    const curIdx = task ? RUN_TASKS.findIndex((x) => x.id === task.id) : RUN_TASKS.length;
    const results = {
      images: t("ui.res.images"), backup: t("ui.res.backup", { n: specs.length || 20 }), check: t("ui.res.check"),
      write1: t("ui.res.write1"), restart: t("ui.res.restart"), cable: t("ui.res.cable", { host: $("s2Host").value.trim() || "192.168.1.1" }),
      write2: t("ui.res.write2"), verify: t("ui.res.verify"),
    };
    const stopped = stopInfo && stopInfo.kind !== "user";
    setHTML("taskList", RUN_TASKS.map((x, i) => {
      let cls = "";
      let glyph = "";
      let sub = "";
      if (i < curIdx || taskDone(x.id, st, view, ctx())) {
        cls = "done"; glyph = CHECK; sub = results[x.id];
      } else if (i === curIdx) {
        const waiting = ["pause", "poll", "relay"].includes(action.kind) || (!armed && !stopped && !st.busy);
        cls = stopped ? "now bad" : "now";
        glyph = stopped ? CROSS : waiting ? '<span class="wait"></span>' : spinner();
        sub = action.kind === "pause" || action.kind === "relay" ? t("ui.task.waiting") : progressLabel();
      } else {
        cls = x.you ? "you" : "";
        sub = x.you === "confirm" ? t("ui.task.asks") : x.you ? t("ui.task.needs") : "";
      }
      return `<li class="${cls}"><span class="g">${glyph}</span><span>${esc(taskName(x.id))}</span><span class="r">${esc(sub)}</span></li>`;
    }).join(""));
  }

  function pct() {
    const p = st.progress;
    return p?.total > 0 ? Math.min(100, Math.round((p.current * 100) / p.total)) : null;
  }
  function progressLabel() {
    const p = pct();
    return st.busy ? (p === null ? st.progress?.label || "" : `${p}%`) : "";
  }

  function showPanel(id) {
    for (const p of ["panelWork", "panelConfirm1", "panelConfirm2", "panelDone", "panelStop"]) hide($(p), p !== id);
  }

  function renderRun() {
    if (screen !== "run") return;
    const task = currentTask(st, view, ctx());
    const action = nextAction(st, view, ctx());
    renderTasks(task, action);
    if (!task) return renderDone();
    if (stopInfo || (!armed && !st.busy)) return renderStop(task);
    if (action.kind === "pause") {
      if (task.id === "write1") return renderConfirm1();
      return renderConfirm2();
    }
    renderWork(task, action);
  }

  function renderStop(task) {
    showPanel("panelStop");
    const kind = stopInfo?.kind || "paused";
    const name = taskName(task.id);
    if (kind === "user") {
      setText("stopTitle", t("ui.stopped.t"));
      setText("stopLead", t("ui.stopped.l", { path: st.backup?.dir || st.backup_dir || $("backupDirInput").value || "" }));
      setText("btnRetry", t("ui.stopped.back"));
    } else if (kind === "paused") {
      setText("stopTitle", t("ui.paused.t"));
      setText("stopLead", t("ui.paused.l", { task: name }));
      setText("btnRetry", t("ui.resume"));
    } else {
      setText("stopTitle", t("ui.err.t"));
      setText("stopLead", t("ui.err.l", { task: name }));
      setText("btnRetry", t("ui.retry"));
    }
    const err = kind === "error" ? st.last_error || "" : kind === "stuck" ? (st.last_error || t("ui.err.stuck")) : "";
    const failed = kind === "error" || kind === "stuck";
    hide($("stopReportLink"), !failed);
    if (failed) failureReport();
    hide($("errorText"), !err);
    setText("errorText", err);
    $("btnRetry").disabled = Boolean(st.busy) || view.criticalHold;
  }

  function renderWork(task, action) {
    showPanel("panelWork");
    const kind = st.router_task;
    const writing1 = kind === "stage1_flash" || (st.busy && task.id === "write1");
    const installing = kind === "stage2_flash" || (task.id === "write2" && st.busy);
    const titleKey = writing1 ? "ui.a.writing1.t" : installing ? "ui.a.installing.t" : `ui.a.${task.id}.t`;
    setText("workTitle", t(titleKey, { v: selectedVersion() }));
    const leads = {
      images: t("ui.a.images.l", { v: selectedVersion() }), backup: t("ui.a.backup.l"),
      check: t("ui.a.check.l", { model: modelName(selectedDevice()) }), restart: t("ui.a.restart.l"),
      cable: t("ui.a.cable.l"), verify: t("ui.a.verify.l"),
    };
    let lead = leads[task.id] || st.progress?.label || st.active_task || "";
    if (writing1 || installing) lead = st.progress?.label || st.active_task || "";
    const relay = action.kind === "relay";
    if (relay) {
      setText("workTitle", t("ui.a.relay.t"));
      lead = t("ui.a.relay.l");
    }
    setText("workLead", lead);
    hide($("relayBox"), !relay);
    if (relay) setText("relayCmd", (task.id === "backup" ? st.backup_relay?.shell_cmd : st.stage1_relay?.shell_cmd) || "");

    const host = $("s2Host").value.trim() || "192.168.1.1";
    const cable = task.id === "cable";
    hide($("cableArt"), !cable);
    hide($("workLive"), !cable);
    if (cable) {
      if (reach) liveLine("workLive", "spin", t("ui.a.cable.found", { host }), "");
      else liveLine("workLive", "wait", t("ui.a.cable.wait", { host }), t("ui.a.cable.waitSub"));
    }

    const mapMode = task.id === "backup" ? "backup" : writing1 ? "w1" : installing ? "w2" : "";
    hide($("workMap"), !mapMode);
    if (mapMode) setHTML("workMap", flashMap(mapMode));
    const p = pct();
    const showBar = Boolean(st.busy) && !relay;
    hide($("workBar"), !showBar);
    hide($("workMeta"), !showBar);
    $("workBar").classList.toggle("write", writing1 || installing);
    $("workBar").classList.toggle("indeterminate", p === null);
    $("workFill").style.width = p === null ? "" : `${p}%`;
    setText("workLabel", st.progress?.label || st.active_task || "");
    setText("workPct", p === null ? "" : `${p}%`);
    hide($("workKeep"), !(writing1 || installing || task.id === "restart" || task.id === "verify"));
  }

  function renderConfirm1() {
    showPanel("panelConfirm1");
    setHTML("c1Map", flashMap("c1"));
    setText("c1Kernel", t("ui.w1.a"));
    const reason = blockReason("s1Execute", st, view, { confirmed: true });
    $("btnS1Execute").disabled = Boolean(reason || pending);
    setText("s1ExecuteWhy", reason && reason !== "why.busy" ? t(reason) : "");
  }

  function renderConfirm2() {
    showPanel("panelConfirm2");
    setHTML("c2Map", flashMap("c2"));
    setText("c2Rootfs", t("ui.w2.a"));
    setText("c2Version", t("ui.w2.b", { v: st.sysupgrade?.openwrt_release || selectedVersion() }));
    const reason = blockReason("s2Flash", st, view, { confirmed: true });
    $("btnS2Flash").disabled = Boolean(reason || pending);
    setText("s2FlashWhy", reason && reason !== "why.busy" ? t(reason) : "");
  }

  function renderDone() {
    showPanel("panelDone");
    const p = st.post_install || {};
    const v = p.openwrt_release || selectedVersion();
    setText("doneTitle", view.postWarnings ? t("ui.done.warnT") : t("ui.done.t", { v }));
    setText("doneLead", view.postWarnings ? t("ui.done.warnL") : t("ui.done.l"));
    setHTML("doneMap", flashMap("done"));
    const host = $("s2Host").value.trim() || "192.168.1.1";
    $("openLuci").href = `http://${host}`;
    const ssid = wifiOn ? $("wifiSSID2G").value : "";
    const multi = Boolean(p.multicore_tuning_active);
    setHTML("doneFacts", [
      [t("ui.done.web"), `<span class="mono">http://${esc(host)}</span>`],
      [t("ui.done.wifi"), ssid ? `“${esc(ssid)}”` : esc(t("ui.done.wifiOff"))],
      [t("ui.done.cpu"), esc(t(multi ? "ui.done.cpuOn" : "ui.done.cpuOff"))],
      [t("ui.done.backup"), `<span class="mono">${esc(st.backup?.dir || st.backup_dir || "")}</span><button type="button" class="copy" data-copy="backup">${esc(t("ui.copyPath"))}</button>`],
    ].map(([k, val]) => `<dt>${esc(k)}</dt><dd>${val}</dd>`).join(""));
    renderShare();
    const dev = selectedDevice();
    const irq = blockReason("irq", st, view, { deviceId: dev });
    hide($("btnInstallIRQ"), multi || dev === "mf286d");
    $("btnInstallIRQ").disabled = Boolean(irq);
    const wc = blockReason("watchcat", st, view);
    $("btnInstallWatchcat").disabled = Boolean(wc);
    const why = [irq, wc].find((r) => r && r !== "why.busy" && r !== "why.mf286d");
    setText("extrasWhy", why ? t(why) : "");
  }

  // Success report: sent once, automatically when opted in, else on request.
  function renderShare() {
    const sr = st.success_report;
    const sent = Boolean(sr?.issue_url) || readPref(reportedKey(), ["1"], "") === "1";
    const pending = Boolean(st.success_pending) && !sent;
    const opted = reportService && $("shareResultChk").checked;
    if (opted && !sent && !shareTried && !st.busy) sendSuccess();
    const sending = shareSending || (opted && !sent && !pending && !sr?.error && shareTried);
    const fw = stockFirmware();
    const untested = fw && !(raw.stock_root?.verified_firmware ?? raw.stock_firmware_verified);
    let text = untested ? t("ui.share.askUntested", { fw, model: modelName(selectedDevice()) }) : t("ui.share.ask");
    if (sent) text = t("ui.share.sent");
    else if (sending) text = t("ui.share.sending");
    else if (pending) text = t("ui.share.waiting");
    else if (sr?.error) text = `${t("ui.share.failed")} ${untested ? t("ui.share.askUntested", { fw, model: modelName(selectedDevice()) }) : ""}`.trim();
    setText("doneShareText", text);
    hide($("btnSendSuccess"), !reportService || sent || sending);
    $("btnSendSuccess").disabled = Boolean(st.busy);
    hide($("doneIssueLink"), !sr?.issue_url);
    if (sr?.issue_url) $("doneIssueLink").href = sr.issue_url;
    hide($("doneGithubLink"), sent || sending);
    worksReport();
    const asButton = !reportService;
    // Toggle single classes: assigning className would also drop "hidden".
    for (const [cls, on] of [["btn", asButton], ["ghost", asButton], ["alt", !asButton]]) $("doneGithubLink").classList.toggle(cls, on);
    setText("doneGithubLink", t(asButton ? "ui.share.github" : "ui.share.githubAlt"));
  }

  // ----- flash map -----
  function flashMap(mode) {
    if (!specs.length) return "";
    const parts = view.parts;
    const rootfs = rootfsMTD();
    const p = pct();
    const legends = {
      backup: [["", "ui.map.unread"], ["c", "ui.map.copied"]],
      c1: [["c", "ui.map.copied"], ["w", "ui.map.written"]], w1: [["c", "ui.map.copied"], ["w", "ui.map.written"]],
      c2: [["c", "ui.map.copied"], ["w", "ui.map.written"]], w2: [["c", "ui.map.copied"], ["w", "ui.map.written"]],
      done: [["c", "ui.map.copied"], ["f", "ui.map.openwrt"]],
    };
    const cell = ({ spec, status }) => {
      const isRoot = spec.partition === rootfs;
      let cls = "";
      let style = "";
      let slice = "";
      let name = String(spec.expected_name || spec.partition).replace(/^0:/, "");
      if (mode === "backup") {
        cls = status === "verified" ? "copied" : status === "failed" ? "failed" : "";
        if (status === "active") style = "--p:.5;";
      } else {
        cls = "copied";
        if (isRoot && (mode === "c1" || mode === "w1")) {
          cls = "copied has-slice";
          style = "--w:max(22%, 46px);";
          slice = `<span class="slice">${esc(t("ui.map.kernel"))}</span>`;
        } else if (isRoot && mode === "c2") cls = "target";
        else if (isRoot && mode === "w2") { cls = "writing"; style = `--p:${(p ?? 0) / 100};`; }
        else if (isRoot && mode === "done") { cls = "final"; name = t("ui.map.openwrt"); }
      }
      const size = Number(spec.expected_size || 0);
      return `<div class="cell ${cls}" style="flex:${Math.pow(size / 1024 || 1, 0.62).toFixed(1)} 1 0;${style}" title="${esc(`${spec.partition} ${spec.expected_name}, ${fmtSize(size)}`)}"><span class="nm">${esc(name)}</span><span class="sz">${esc(fmtSize(size))}</span>${slice}</div>`;
    };
    const row = (nand, label, sub) => {
      const cells = parts.filter((x) => Boolean(x.spec.is_nand) === nand);
      return cells.length ? `<div class="chip"><span class="chip-name"><b>${label}</b>${esc(sub)}</span><div class="cells">${cells.map(cell).join("")}</div></div>` : "";
    };
    const sum = (nand) => fmtSize(parts.filter((x) => Boolean(x.spec.is_nand) === nand).reduce((a, x) => a + Number(x.spec.expected_size || 0), 0));
    return row(false, "NOR", sum(false)) + row(true, "NAND", sum(true)) +
      `<div class="legend">${legends[mode].map(([c, k]) => `<span><i class="${c}"></i>${esc(t(k))}</span>`).join("")}</div>`;
  }

  // ----- drawer -----
  function drawerKey() {
    if (screen !== "run") return screen;
    return currentTask(st, view, ctx())?.id || "verify";
  }

  function renderDrawer() {
    const key = drawerKey();
    const dev = selectedDevice();
    setText("drawerTitle", t("ui.details"));
    setText("drawerText", t(`ui.x.${key}`));
    const reps = [];
    if (key === "router" && st.stock_root) reps.push(R.stockRoot(t, st.stock_root, dev));
    if (key === "images" || key === "version") {
      if (st.initramfs) reps.push(R.initramfs(t, st.initramfs, modelName));
      if (st.sysupgrade) reps.push(R.sysupgrade(t, st.sysupgrade, modelName));
    }
    if (key === "backup") {
      const a = st.backup?.audit || st.backup_relay?.audit;
      if (a) reps.push(R.audit(t, a, profileOf(a.device_id || st.backup?.device_id || dev)));
      if (specs.length) reps.push(R.partitionTable(t, view.parts));
    }
    if (key === "check" && st.stage1_preflight) reps.push(R.stage1(t, st.stage1_preflight, t("rep.preflightResult")));
    if ((key === "write1" || key === "restart") && st.stage1_execute) reps.push(R.stage1(t, st.stage1_execute, t("rep.stage1Result")));
    if ((key === "cable" || key === "write2") && st.stage2_inspect) {
      reps.push(R.inspect(t, st.stage2_inspect, profileOf(st.stage2_inspect.device_id)?.expected_modem_usb));
    }
    if (key === "verify") {
      if (st.stage2_result) reps.push(R.flashResult(t, st.stage2_result, view));
      if (st.post_install) reps.push(R.postInstall(t, st.post_install, view, dev));
    }
    setHTML("drawerReports", reps.join(""));
    hide($("cancelTaskBtn"), !st.busy);
    $("cancelTaskBtn").disabled = !st.can_cancel;
    const busy = Boolean(st.busy);
    for (const id of ["btnUploadInitramfs", "btnPathInitramfs", "btnUploadSysupgrade", "btnPathSysupgrade", "btnBackupVerifyExisting", "btnSupportReport2", "deviceProfileSelect"]) {
      $(id).disabled = busy;
    }
  }

  function setDrawer(open) {
    $("drawer").classList.toggle("open", open);
    $("detailsBtn").setAttribute("aria-expanded", String(open));
    if (open) scrollLog();
  }

  function renderSupport() {
    const sr = st.support_report;
    hide($("supportReportCard"), !sr?.markdown);
    if (!sr?.markdown) return;
    setText("supportReportText", sr.markdown);
    issueLink("supportReportIssueLink", `[Compatibility]: ${stockFirmware() || "Device support request"}`, sr.markdown);
    hide($("supportReportSaved"), !sr.saved_path);
    setText("supportReportSaved", sr.saved_path ? t("ui.report.saved", { path: sr.saved_path }) : "");
  }

  function renderCritical() {
    const show = view.criticalHold;
    const el = $("criticalBanner");
    const wasHidden = el.classList.contains("hidden");
    hide(el, !show);
    $("shell").inert = Boolean(show);
    if (!show) return;
    const ubi = view.criticalUBI;
    setText("criticalTitle", t(ubi ? "critical.ubiTitle" : "critical.title"));
    setHTML("criticalBody", t(ubi ? "critical.ubiBody" : "critical.body"));
    setHTML("criticalVerifyNote", t(ubi ? "critical.ubiVerify" : view.rollbackLEBs ? "critical.verify" : "critical.missingAllocation"));
    setText("criticalConfirmText", t(ubi ? "critical.ubiConfirm" : "critical.confirm"));
    if (view.rollbackLEBs) {
      setText("criticalRestoreCommand", `./zte2wrt root 'ubirsvol /dev/ubi0 -N kernel -S ${view.rollbackLEBs} && ubiupdatevol /dev/ubi0_0 /tmp/stock_kernel_backup.bin && sync && printf "LEBs=" && cat /sys/class/ubi/ubi0_0/reserved_ebs && printf "upd_marker/corrupted=" && cat /sys/class/ubi/ubi0_0/upd_marker /sys/class/ubi/ubi0_0/corrupted && head -c "$(wc -c < /tmp/stock_kernel_backup.bin)" /dev/ubi0_0 | md5sum && ubinfo -a'`);
    }
    hide($("criticalCmdBox"), ubi || !view.rollbackLEBs);
    if (!$("criticalLog").classList.contains("hidden")) setHTML("criticalLog", logs.slice(-200).map(R.logLine).join(""));
    if (wasHidden) $("criticalCard")?.focus?.();
  }

  function renderDefaults() {
    if (!renderedDefaults) return;
    setHTML("renderedDefaultsBox", R.defaultsBox(t, renderedDefaults, selectedVersion()));
    hide($("renderedDefaultsBox"), false);
  }

  // ---------- link readout and router search ----------
  function linkTarget() {
    if (raw && view && (taskDone("restart", st, view) || st.stage2_inspect)) {
      return { host: $("s2Host").value.trim() || "192.168.1.1", port: Number($("s2Port").value) || 22, owrt: true };
    }
    return { host: $("s1RouterIP").value.trim() || "192.168.0.1", port: 80, owrt: false };
  }

  function updatePolling() {
    const want = Boolean(raw) && doc.visibilityState !== "hidden";
    if (want && !pollTimer) {
      pollTimer = setIntv(pollLink, POLL_MS);
      pollLink();
    } else if (!want && pollTimer) {
      clearIntv(pollTimer);
      pollTimer = 0;
    }
  }

  async function pollLink() {
    if (pollInFlight || !raw) return;
    const target = linkTarget();
    if (link.host !== target.host) link = { host: target.host, pts: [], ms: null };
    pollInFlight = true;
    let ok = false;
    let ms = null;
    try {
      const resp = await fetchFn("/api/network/probe", {
        method: "POST",
        headers: { "Content-Type": "application/json", "X-Session-Token": token, "X-UI-Lang": lang },
        body: JSON.stringify({ host: target.host, port: target.port }),
      });
      const data = await resp.json().catch(() => ({}));
      ok = Boolean(resp.ok && data.reachable);
      ms = ok && Number.isFinite(data.latency_ms) ? Math.round(data.latency_ms) : null;
    } catch {
      ok = false;
    } finally {
      pollInFlight = false;
    }
    if (link.host !== target.host) return; // the address changed while this probe ran
    link.pts.push(ok ? (ms ?? 1) : null);
    if (link.pts.length > 24) link.pts.shift();
    link.ms = ok ? ms : null;
    renderLink();
    const was = reach;
    reach = target.owrt && ok;
    if (!target.owrt && ok && screen === "router" && !raw.stock_root && !raw.busy && !autoProbed && method !== "ssh") runStockProbe();
    if (reach !== was) render();
  }

  // When the router changes address (stock to OpenWrt), show the new one at
  // once instead of the old address's last sample.
  function syncLinkTarget() {
    if (!raw || !view) return;
    const host = linkTarget().host;
    if (link.host === host) return;
    link = { host, pts: [], ms: null };
    renderLink();
    if (pollTimer) pollLink();
  }

  function renderLink() {
    const last = link.pts[link.pts.length - 1];
    const fresh = link.pts.length === 0;
    const up = last !== null && last !== undefined;
    $("linkTrace").classList.toggle("down", !up && !fresh);
    const n = 24;
    const pts = link.pts.map((v, i) => `${((n - link.pts.length + i) * 60) / (n - 1)},${v === null ? 15 : Math.max(2, 14 - Math.min(v, 30) * 0.4)}`).join(" ");
    $("linkLine").setAttribute("points", pts);
    setText("linkAddr", link.host);
    let silent = 0;
    for (let i = link.pts.length - 1; i >= 0 && link.pts[i] === null; i--) silent++;
    setText("linkMs", fresh ? "" : up ? (link.ms === null ? "" : t("ui.ms", { n: link.ms })) : t("ui.noReply"));
    $("linkTrace").title = up ? "" : `${silent * (POLL_MS / 1000)} s`;
  }

  // ---------- log ----------
  const logMatches = (e) => logFilter === "all" || (logFilter === "error" ? e.level === "error" : e.level === "warn" || e.level === "error");

  function renderLogs() {
    const shown = logs.filter(logMatches);
    setHTML("logStream", shown.length ? shown.map(R.logLine).join("") : `<div class="log-empty">${esc(t("log.empty"))}</div>`);
    for (const [id, key] of [["logFilterAll", "all"], ["logFilterWarn", "warn"], ["logFilterError", "error"]]) {
      $(id).classList.toggle("active", logFilter === key);
    }
    scrollLog();
  }

  function scrollLog() {
    const stream = $("logStream");
    if ($("autoScrollChk").checked && stream) stream.scrollTop = stream.scrollHeight;
  }

  function appendLog(entry) {
    if (logs.length && logs[logs.length - 1].id >= entry.id) return;
    logs.push(entry);
    if (logs.length > 2000) logs = logs.slice(-2000);
    if (logMatches(entry) && doc.createElement) {
      const stream = $("logStream");
      stream.querySelector?.(".log-empty")?.remove();
      const tmp = doc.createElement("div");
      tmp.innerHTML = R.logLine(entry);
      if (tmp.firstChild) stream.appendChild(tmp.firstChild);
      while (stream.childElementCount > 2000) stream.firstElementChild.remove();
    }
    scrollLog();
    if (view?.criticalHold && !$("criticalLog").classList.contains("hidden")) setHTML("criticalLog", logs.slice(-200).map(R.logLine).join(""));
  }

  // ---------- inputs ----------
  function setMethod(m) {
    method = m;
    for (const [id, key] of [["s1MethodAuto", "auto"], ["s1MethodRelay", "relay"], ["s1MethodSSH", "ssh"]]) {
      $(id).classList.toggle("active", key === m);
      $(id).setAttribute("aria-selected", String(key === m));
    }
    hide($("s1StockFields"), m === "ssh");
    hide($("s1SSHFields"), m !== "ssh");
    if (m === "ssh") setManual(true);
    // Keep a chosen fallback visible.
    if (m !== "auto") $("ownShell").open = true;
    render();
  }

  function setManual(open) {
    hide($("manualModel"), !open);
    $("manualModelChk").checked = open;
    manualDevice = open;
  }

  function setVersionMode(mode) {
    versionMode = mode;
    render();
  }

  // ---------- bindings ----------
  function on(id, ev, fn) { $(id).addEventListener(ev, fn); }

  function bind() {
    on("langDE", "click", () => setLanguage("de"));
    on("langEN", "click", () => setLanguage("en"));
    on("themeBtn", "click", () => {
      theme = THEMES[(THEMES.indexOf(theme) + 1) % THEMES.length];
      writePref("zte2wrt_theme", theme);
      renderTheme();
    });
    on("detailsBtn", "click", () => setDrawer(!$("drawer").classList.contains("open")));
    on("drawerClose", "click", () => setDrawer(false));

    // Setup
    on("btnNext", "click", () => {
      if ($("btnNext").disabled) return;
      if (screen === "wifi") return startRun(true);
      if (screen === "router") flushSeen();
      showScreen(SETUP[SETUP.indexOf(screen) + 1]);
    });
    on("btnBack", "click", () => showScreen(SETUP[Math.max(0, SETUP.indexOf(screen) - 1)]));
    on("btnNoWifi", "click", () => startRun(false));
    on("btnStockProbe", "click", runStockProbe);
    on("btnSupportReport", "click", async () => { flushSeen(); await ensureLocalIP(); fire("/api/stock/support-report", stockConn()); });
    on("seenChk", "change", () => { setReports($("seenChk").checked); render(); });
    on("seenPeekBtn", "click", toggleSeenPeek);
    on("sharePeekBtn", "click", () => { togglePeek("sharePeek"); renderSharePeek(); });
    // Closing the page counts as leaving this step.
    win.addEventListener?.("pagehide", () => flushSeen(true));
    win.addEventListener?.("online", () => {
      if (reportService && $("shareResultChk").checked && raw?.success_pending && !shareSending) {
        sendSuccess();
        render();
      }
    });
    on("btnSupportReport2", "click", async () => { await ensureLocalIP(); fire("/api/stock/support-report", stockConn()); });
    on("copySupport", "click", () => copyText($("supportReportText").textContent));
    on("noAccessReportLink", "click", () => flushSeen());
    for (const id of ["supportReportIssueLink", "stopReportLink", "doneGithubLink", "noAccessReportLink"]) {
      on(id, "click", () => { if ($(id).dataset.copy === "1") copyText(issueBodies.get(id) || "", "ui.report.copied"); });
    }
    on("shareResultChk", "change", () => { setReports($("shareResultChk").checked); render(); });
    on("btnSendSuccess", "click", () => { $("btnSendSuccess").disabled = true; sendSuccess(); render(); });
    on("ackUntested", "change", render);
    on("manualModelChk", "change", () => { setManual($("manualModelChk").checked); render(); });
    on("deviceProfileSelect", "change", () => {
      manualDevice = true;
      selectDevice($("deviceProfileSelect").value);
      render();
    });
    on("verRecommended", "click", () => setVersionMode("rec"));
    on("verOther", "click", () => { setVersionMode("other"); $("openwrtVersionInput").focus?.(); });
    on("openwrtVersionInput", "input", render);
    on("wifiWPA2Key", "input", render);
    on("wifiPassToggle", "click", () => {
      const input = $("wifiWPA2Key");
      const show = input.type === "password";
      input.type = show ? "text" : "password";
      setText("wifiPassToggle", t(show ? "common.hide" : "common.show"));
    });
    on("btnRenderDefaults", "click", async () => {
      try {
        const id = selectedDevice();
        const defaults = await apiPost("/api/images/render-defaults", { ...wifiCfg(), version: selectedVersion(), device_id: id });
        if (id !== selectedDevice()) return;
        renderedDefaults = defaults;
        renderDefaults();
      } catch {}
    });

    // Run
    // Each write is sent once per click; the button stays off until the task ends.
    on("btnS1Execute", "click", () => {
      if ($("btnS1Execute").disabled || pending) return;
      $("btnS1Execute").disabled = true;
      if (!armed) arm();
      send("execute", apiPost(...stage1Payload("execute")));
      render();
    });
    on("btnS2Flash", "click", () => {
      if ($("btnS2Flash").disabled || pending) return;
      $("btnS2Flash").disabled = true;
      if (!armed) arm();
      send("flash", apiPost("/api/stage2/flash", { device_id: selectedDevice(), ...s2SSH(), image_sha256: raw?.sysupgrade?.sha256, confirm: true }));
      render();
    });
    on("btnStop1", "click", () => { disarm({ kind: "user" }); render(); });
    on("btnStop2", "click", () => { disarm({ kind: "user" }); render(); });
    on("btnRetry", "click", () => { arm(); render(); });
    on("btnShowLog", "click", () => { logFilter = "all"; renderLogs(); setDrawer(true); });
    on("btnToSetup", "click", () => { disarm(null); showScreen("router"); });
    on("copyRelay", "click", () => copyText($("relayCmd").textContent));
    on("btnRelayStop", "click", () => {
      fire(currentTask(st, view, ctx())?.id === "backup" ? "/api/backup/relay/stop" : "/api/stage1/relay/stop");
      disarm({ kind: "user" });
      render();
    });
    on("btnInstallIRQ", "click", () => fire("/api/postinstall/install-irq-tuning", s2SSH()));
    on("btnInstallWatchcat", "click", () => fire("/api/postinstall/install-watchcat-helper", s2SSH()));
    on("doneFacts", "click", (ev) => {
      if (ev.target?.dataset?.copy === "backup") copyText(st.backup?.dir || st.backup_dir || "");
    });

    // Drawer: advanced options
    on("cancelTaskBtn", "click", () => fire("/api/task/cancel"));
    on("s1MethodAuto", "click", () => setMethod("auto"));
    on("s1MethodRelay", "click", () => setMethod("relay"));
    on("s1MethodSSH", "click", () => setMethod("ssh"));
    on("btnDetectS1IP", "click", () => detectIP());
    on("s1RouterIP", "change", () => { autoProbed = false; link = { host: "", pts: [], ms: null }; });
    on("s2Host", "change", () => { reach = false; link = { host: "", pts: [], ms: null }; });
    on("btnUploadInitramfs", "click", () => {
      const f = $("uploadInitramfsInput").files?.[0];
      if (!f) return toast(t("toast.pickItb"), "error");
      apiUpload("/api/images/upload?kind=initramfs&device_id=" + selectedDevice(), f).catch(() => {});
    });
    on("btnUploadSysupgrade", "click", () => {
      const f = $("uploadSysupgradeInput").files?.[0];
      if (!f) return toast(t("toast.pickSysupgrade"), "error");
      apiUpload("/api/images/upload?kind=sysupgrade&device_id=" + selectedDevice(), f).catch(() => {});
    });
    on("btnPathInitramfs", "click", () => { fire("/api/images/select-path", { device_id: selectedDevice(), kind: "initramfs", path: $("pathInitramfsInput").value }); });
    on("btnPathSysupgrade", "click", () => { fire("/api/images/select-path", { device_id: selectedDevice(), kind: "sysupgrade", path: $("pathSysupgradeInput").value }); });
    on("btnBackupVerifyExisting", "click", () => fire("/api/backup/verify-existing", { device_id: selectedDevice(), dir: $("backupDirInput").value.trim() }));

    // Log
    for (const [id, key] of [["logFilterAll", "all"], ["logFilterWarn", "warn"], ["logFilterError", "error"]]) {
      on(id, "click", () => { logFilter = key; renderLogs(); });
    }
    on("autoScrollChk", "change", scrollLog);
    on("btnCopyLogs", "click", () => copyText(logs.map((e) => `${e.time} [${e.level}] [${e.step}] ${e.message}`).join("\n")));

    // Critical hold
    on("criticalCopy", "click", () => copyText($("criticalRestoreCommand").textContent));
    on("criticalResetBtn", "click", async () => {
      await fire("/api/stage1/ack-critical-reset", { confirm: $("criticalResetChk").checked });
      $("criticalResetChk").checked = false;
    });
    on("criticalShowLog", "click", () => {
      const box = $("criticalLog");
      const open = box.classList.contains("hidden");
      hide(box, !open);
      if (open) setHTML("criticalLog", logs.slice(-200).map(R.logLine).join(""));
    });

    doc.addEventListener?.("visibilitychange", updatePolling);
  }

  function connectSSE() {
    if (events) events.close?.();
    events = new env.EventSource("/api/events");
    events.addEventListener("init", (ev) => {
      const data = JSON.parse(ev.data);
      logs = data.logs || [];
      renderLogs();
      renderState(data.state);
    });
    events.addEventListener("state", (ev) => renderState(JSON.parse(ev.data)));
    events.addEventListener("log", (ev) => appendLog(JSON.parse(ev.data)));
  }

  async function init() {
    bind();
    setMethod("auto");
    applyI18n();
    try {
      const r = await fetchFn("/api/state");
      const data = await r.json();
      profiles = data.device_profiles || [];
      specs = data.partitions || [];
      fillProfiles();
      if (data.target_version) targetVersion = data.target_version;
      reportService = Boolean(data.report_service);
      reportHost = data.report_host || "";
      hide($("shareRow"), !reportService);
      $("shareResultChk").checked = readPref("zte2wrt_share", ["0", "1"], "1") === "1";
      $("seenChk").checked = $("shareResultChk").checked;
      $("openwrtVersionInput").value = targetVersion;
      const s = data.state || {};
      const detected = routerVerdict(s).deviceId;
      selectDevice(
        detected || s.initramfs?.device_id || s.sysupgrade?.device_id || s.backup?.device_id ||
        s.stage2_inspect?.device_id || s.post_install?.device_id || s.stock_root?.device_id || "mf289f"
      );
      // Resume an earlier version choice if the images were built for another release.
      const builtFor = s.sysupgrade?.openwrt_release || s.initramfs?.openwrt_release;
      if (builtFor && builtFor !== targetVersion) {
        versionMode = "other";
        $("openwrtVersionInput").value = builtFor;
      }
      logs = data.logs || [];
      renderLogs();
      raw = s;
      render();
      if (view.hasProgress) showScreen("run");
      else showScreen("router");
    } catch {
      toast(t("toast.initFailed"), "error");
    }
    connectSSE();
  }

  const ready = init();
  return {
    ready, renderState, showScreen, setMethod, poll: pollLink,
    get view() { return view; }, get screen() { return screen; }, get armed() { return armed; },
  };
}
