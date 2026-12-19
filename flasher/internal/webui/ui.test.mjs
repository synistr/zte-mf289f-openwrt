// Web UI tests: run the real app against a fake DOM, SSE stream and HTTP API,
// plus static checks that every referenced element ID and string key exists.
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

import { createApp } from "./static/js/app.mjs";
import { STRINGS } from "./static/js/i18n.mjs";
import { blockReason, deriveView, nextAction, partitionStates, ROUTER_TASKS, routerVerdict, RUN_TASKS, stateForDevice } from "./static/js/logic.mjs";
import * as R from "./static/js/render.mjs";

const here = fileURLToPath(new URL(".", import.meta.url));
const html = readFileSync(join(here, "static/index.html"), "utf8");
const jsDir = join(here, "static/js");
const js = Object.fromEntries(readdirSync(jsDir).map((f) => [f, readFileSync(join(jsDir, f), "utf8")]));

// Elements that index.html hides initially, so the fake DOM starts in the same state.
const initiallyHidden = new Set(
  [...html.matchAll(/<[^>]*\bid="([^"]+)"[^>]*>/g)]
    .filter((m) => /\bclass="[^"]*\bhidden\b/.test(m[0]))
    .map((m) => m[1])
);

function fakeElement(id = "") {
  const classes = new Set(initiallyHidden.has(id) ? ["hidden"] : []);
  const attrs = new Map();
  return Object.assign(new EventTarget(), {
    id, value: "", checked: false, disabled: false, textContent: "", innerHTML: "", className: "", title: "",
    href: "", type: "text", style: {}, dataset: {}, files: undefined, inert: false,
    classList: {
      add: (n) => classes.add(n),
      remove: (n) => classes.delete(n),
      contains: (n) => classes.has(n),
      toggle: (n, on) => {
        const want = on === undefined ? !classes.has(n) : Boolean(on);
        if (want) classes.add(n); else classes.delete(n);
        return want;
      },
    },
    setAttribute: (k, v) => attrs.set(k, String(v)),
    getAttribute: (k) => attrs.get(k) ?? null,
    removeAttribute: (k) => attrs.delete(k),
    focus() {}, appendChild() {}, remove() {}, querySelector: () => null, closest: () => null,
  });
}

const PARTS = [
  { partition: "mtd0", expected_name: "0:SBL1", expected_size: 262144, is_nand: false, critical: true },
  { partition: "mtd9", expected_name: "0:ART", expected_size: 524288, is_nand: true, critical: true },
  { partition: "mtd17", expected_name: "rootfs", expected_size: 30408704, is_nand: true },
];
const FIRMWARE = { mf289f: "CR_VDFDEMF289FV1.0.0B08", mf286d: "Nordic_MF286D_B14" };
const PROFILES = ["mf289f", "mf286d"].map((id) => ({ id, model: `ZTE ${id.toUpperCase()}`, stock_firmware: FIRMWARE[id], partitions: PARTS, art_mtd: 9, rootfs_mtd: 17 }));

async function start(state, { responses = {}, timers = null, storage = null } = {}) {
  const els = new Map();
  const $ = (id) => {
    if (!els.has(id)) els.set(id, fakeElement(id));
    return els.get(id);
  };
  $("deviceProfileSelect").value = "mf289f";
  $("openwrtVersionInput").value = "25.12.6";
  $("autoScrollChk").checked = true;
  $("wifiWPA2Key").type = "password";
  const requests = [];
  const probes = [];
  const listeners = {};
  const keepalive = [];
  const events = new EventTarget();
  const app = createApp({
    document: {
      documentElement: fakeElement("html"), getElementById: $, querySelector: () => null, querySelectorAll: () => [],
      createElement: () => fakeElement(), addEventListener() {}, visibilityState: "visible",
    },
    window: { location: { search: "?lang=en" }, addEventListener: (type, fn) => { listeners[type] = fn; } },
    localStorage: storage,
    navigator: { languages: ["en"], clipboard: { writeText: async () => {} } },
    fetch: async (url, opts) => {
      if (opts?.method === "POST") {
        const body = opts.body instanceof FormData ? opts.body : JSON.parse(opts.body);
        (url === "/api/network/probe" ? probes : requests).push([url, body]);
        if (opts.keepalive) keepalive.push(url);
      }
      const r = typeof responses[url] === "function" ? responses[url]() : responses[url];
      return { ok: true, json: async () => r ?? { device_profiles: PROFILES, partitions: PARTS, state } };
    },
    EventSource: class { constructor() { return events; } },
    FormData,
    setTimeout: timers ? (fn, ms) => timers.push({ fn, ms, live: true }) : () => 0,
    clearTimeout: timers ? (id) => { if (timers[id - 1]) timers[id - 1].live = false; } : () => {},
    setInterval: () => 1, clearInterval: () => {}, confirm: () => true, now: () => 0,
  });
  await app.ready;
  const push = (value) => events.dispatchEvent(Object.assign(new Event("state"), { data: JSON.stringify(value) }));
  const click = (id) => $(id).dispatchEvent(new Event("click"));
  const change = (id) => $(id).dispatchEvent(new Event("change"));
  const hidden = (id) => $(id).classList.contains("hidden");
  return { $, app, requests, probes, push, click, change, hidden, listeners, keepalive };
}

// ---------- helpers ----------

const flush = () => new Promise(setImmediate);
const urls = (requests) => requests.map(([u]) => u);
const isWrite = ([url, body]) => url === "/api/stage2/flash" || (/^\/api\/stage1\/(auto\/run|relay\/start|ssh\/run)$/.test(url) && body.mode === "execute");
const tested = { device_id: "mf289f", firmware: "CR_VDFDEMF289FV1.0.0B08", verified_firmware: true, root: true, identity: "uid=0(admin)", transport: "chksvr-root", router_ip: "192.168.0.1" };
const layoutOK = (id = "mf289f") => ({ checked: true, match: true, device_id: id });

// Push a task's busy phase and its result, like the server does over SSE.
function settle(push, state) {
  push({ ...state, busy: true });
  push({ ...state, busy: false });
}

async function toRun(env, state) {
  const { $, click, push } = env;
  push(state);
  click("btnNext");
  click("btnNext");
  $("wifiWPA2Key").value = "correct-horse";
  $("wifiWPA2Key").dispatchEvent(new Event("input"));
  click("btnNext");
  await flush();
}

// ---------- setup screens ----------

test("router verdicts gate the setup: tested, untested with consent, unsupported never", async () => {
  const { $, push, click, change, hidden, requests } = await start({ gates: {} });
  assert.equal($("btnNext").disabled, true);
  push({ gates: {}, stock_root: tested, router_layout: layoutOK() });
  assert.equal($("btnNext").disabled, false);
  assert.equal(hidden("untestedBox"), true);

  const untested = { ...tested, device_id: "", firmware: "BD_MF286DV1.0.0B21", verified_firmware: false };
  push({ gates: {}, stock_root: untested, router_layout: layoutOK("mf286d") });
  assert.equal($("deviceProfileSelect").value, "mf286d");
  assert.equal(hidden("untestedBox"), false);
  assert.match($("routerDevice").innerHTML, /not with this firmware yet/);
  assert.equal($("btnNext").disabled, true);
  $("ackUntested").checked = true;
  change("ackUntested");
  assert.equal($("btnNext").disabled, false);

  const diffs = [{ mtd: "mtd12", expected_name: "cfg-param", expected_size: 4194304, found_name: "cfg-param", found_size: 2097152 }];
  push({ gates: {}, stock_root: untested, router_layout: { checked: true, match: false, closest: "mf289f", diffs } });
  assert.equal(hidden("unsupportedBox"), false);
  assert.match($("diffRows").innerHTML, /mtd12/);
  assert.equal($("btnNext").disabled, true);
  click("btnNext");
  assert.equal(hidden("scrRouter"), false, "an unsupported router must not leave the first screen");
  click("btnSupportReport");
  await flush();
  assert.ok(urls(requests).includes("/api/stock/support-report"));
});

for (const [old, model] of [["mf289f", "mf286d"], ["mf286d", "mf289f"]]) {
  test(`a hand-picked ${model} survives ${old} workspace updates and drives requests`, async () => {
    const saved = {
      backup: { device_id: old, audit: { device_id: old } },
      initramfs: { device_id: old, fit: {} },
      sysupgrade: { device_id: old, fit: {} },
      stock_root: { ...tested, device_id: old },
      gates: { images_ready: true, backup_ready: true, stage1_preflight_ready: true, stage1_execute_ready: true },
    };
    const { $, requests, push, click, change, hidden } = await start(saved);
    assert.equal($("deviceProfileSelect").value, old);
    $("deviceProfileSelect").value = model;
    change("deviceProfileSelect");
    assert.equal($("wifiSSID2G").value, model.toUpperCase() + "-OpenWrt-2G");
    assert.equal($("wifiMultiCoreChk").disabled, model === "mf286d");
    $("wifiHostname").value = "custom-name";
    push(saved);
    assert.equal($("deviceProfileSelect").value, model);
    assert.equal($("wifiHostname").value, "custom-name");
    click("btnRetry");
    await flush();
    const [url, body] = requests.at(-1);
    assert.equal(url, "/api/images/download-initramfs");
    assert.equal(body.device_id, model);
    push({ ...saved, gates: { critical_rollback_hold: true } });
    assert.equal(hidden("criticalBanner"), false);
    assert.equal($("shell").inert, true);
  });
}

test("manual Firmware Selector box warns to append add-on packages on 25.12", async () => {
  let res = { version: "25.12.6", packages_mode: "append", packages: "luci luci-ssl", script: "#!/bin/sh\n", firmware_selector_url: "https://firmware-selector.openwrt.org/" };
  const { $, click } = await start({ gates: {} }, { responses: { "/api/images/render-defaults": () => res } });
  click("btnRenderDefaults");
  await flush();
  assert.match($("renderedDefaultsBox").innerHTML, /APPEND this list/);
  res = { ...res, version: "24.10.8", packages_mode: "replace", packages: "base-files luci" };
  click("btnRenderDefaults");
  await flush();
  assert.match($("renderedDefaultsBox").innerHTML, /Complete package list/);
});

// ---------- guided run ----------

test("the guided run starts only safe actions and writes only on a click", async () => {
  const responses = {};
  const env = await start({ gates: {} }, { responses });
  const { $, push, click, change, requests, hidden, app } = env;
  const base = { stock_root: tested, router_layout: layoutOK() };
  await toRun(env, { gates: {}, ...base });
  assert.equal(app.screen, "run");
  assert.equal(requests.at(-1)[0], "/api/images/download-initramfs");

  let s = { ...base, initramfs: { device_id: "mf289f", sha256: "a", fit: {} }, gates: {} };
  settle(push, s);
  await flush();
  assert.equal(requests.at(-1)[0], "/api/images/build-asu");
  assert.equal(requests.at(-1)[1].wifi.wpa2_key, "correct-horse");

  s = { ...s, sysupgrade: { device_id: "mf289f", sha256: "b", md5: "m", fit: {} }, gates: { images_ready: true } };
  settle(push, s);
  await flush();
  assert.equal(requests.at(-1)[0], "/api/backup/auto/start");

  s = { ...s, backup: { device_id: "mf289f" }, gates: { images_ready: true, backup_ready: true, stage1_preflight_ready: true } };
  settle(push, s);
  await flush();
  assert.deepEqual([requests.at(-1)[0], requests.at(-1)[1].mode], ["/api/stage1/auto/run", "preflight"]);

  s = { ...s, stage1_preflight: { status: "preflight_ok" }, gates: { ...s.gates, stage1_execute_ready: true } };
  settle(push, s);
  await flush();
  assert.equal(hidden("panelConfirm1"), false);
  assert.equal(requests.filter(isWrite).length, 0, "the run waits at the question");
  assert.equal($("btnS1Execute").disabled, false);
  click("btnS1Execute");
  click("btnS1Execute");
  await flush();
  assert.equal(requests.filter(isWrite).length, 1, "a double click sends one write");
  assert.deepEqual([requests.at(-1)[0], requests.at(-1)[1].mode, requests.at(-1)[1].confirm, requests.at(-1)[1].image_sha256], ["/api/stage1/auto/run", "execute", true, "a"]);

  s = { ...s, stage1_execute: { status: "stage1_verified_ok" }, gates: { ...s.gates, stage1_complete: true, stage1_reboot_ready: true } };
  settle(push, s);
  await flush();
  assert.deepEqual([requests.at(-1)[0], requests.at(-1)[1].confirm_reboot], ["/api/stage1/auto/reboot", true]);

  s = { ...s, gates: { ...s.gates, stage1_reboot_ready: false } };
  settle(push, s);
  await flush();
  assert.equal(hidden("cableArt"), false);
  const polled = env.probes.length;
  responses["/api/network/probe"] = { reachable: true, latency_ms: 3 };
  await app.poll();
  await flush();
  assert.deepEqual(env.probes[polled], ["/api/network/probe", { host: "192.168.1.1", port: 22 }]);
  assert.equal(requests.at(-1)[0], "/api/stage2/inspect");

  s = { ...s, stage2_inspect: { device_id: "mf289f", ready_for_stage2: true }, gates: { ...s.gates, stage2_flash_ready: true } };
  settle(push, s);
  await flush();
  assert.equal(hidden("panelConfirm2"), false);
  assert.equal(requests.filter(isWrite).length, 1, "the run waits at the second question");
  click("btnS2Flash");
  await flush();
  assert.deepEqual([requests.at(-1)[0], requests.at(-1)[1].confirm, requests.at(-1)[1].image_sha256], ["/api/stage2/flash", true, "b"]);

  s = { ...s, stage2_result: { flash_initiated: true, device_id: "mf289f", openwrt_release: "25.12.6", image_md5: "m" } };
  settle(push, s);
  await flush();
  assert.equal(requests.at(-1)[0], "/api/stage2/wait-reboot");
  settle(push, s);
  await flush();
  assert.equal(requests.at(-1)[0], "/api/postinstall/verify");
  s = { ...s, post_install: { all_healthy: true, is_permanent: true, device_id: "mf289f", openwrt_release: "25.12.6" } };
  settle(push, s);
  assert.equal(hidden("panelDone"), false);
  assert.equal($("btnInstallWatchcat").disabled, false);

  const writes = requests.filter(isWrite);
  assert.equal(writes.length, 2, "exactly the two clicked writes");
});

test("a failed step stops the run, names it and retries only on request", async () => {
  const env = await start({ gates: {} });
  const { $, push, click, hidden, requests } = env;
  const base = { stock_root: tested, router_layout: layoutOK(), gates: {} };
  await toRun(env, base);
  const sent = requests.length;
  push({ ...base, busy: true });
  push({ ...base, last_error: "sha256 mismatch" });
  assert.equal(hidden("panelStop"), false);
  assert.equal($("errorText").textContent, "sha256 mismatch");
  assert.match($("stopLead").textContent, /Download and build/);
  push({ ...base, last_error: "sha256 mismatch" });
  await flush();
  assert.equal(requests.length, sent, "no automatic retry");
  click("btnRetry");
  await flush();
  assert.equal(requests.at(-1)[0], "/api/images/download-initramfs");
});

test("Stop here leaves the router untouched and returns to the question", async () => {
  const ready = {
    stock_root: tested, router_layout: layoutOK(),
    initramfs: { device_id: "mf289f", sha256: "a", fit: {} }, sysupgrade: { device_id: "mf289f", sha256: "b", fit: {} },
    backup: { device_id: "mf289f" }, stage1_preflight: { status: "preflight_ok" },
    gates: { images_ready: true, backup_ready: true, stage1_preflight_ready: true, stage1_execute_ready: true },
  };
  const { $, click, hidden, requests, app } = await start(ready);
  assert.equal(app.screen, "run");
  assert.equal(hidden("panelStop"), false, "a restored workspace waits for Continue");
  assert.match($("stopLead").textContent, /Write the temporary system/);
  click("btnRetry");
  assert.equal(hidden("panelConfirm1"), false);
  click("btnStop1");
  assert.match($("stopTitle").textContent, /Stopped before writing/);
  assert.equal(requests.filter(isWrite).length, 0);
});

test("the first write carries the current images and uses the chosen transport", async () => {
  const snapshot = {
    stock_root: tested, router_layout: layoutOK(),
    initramfs: { device_id: "mf289f", sha256: "first", fit: {} },
    sysupgrade: { device_id: "mf289f", sha256: "permanent", fit: {} },
    backup: { device_id: "mf289f", audit: {} }, stage1_preflight: { status: "preflight_ok" },
    gates: { images_ready: true, backup_ready: true, stage1_preflight_ready: true, stage1_execute_ready: true },
  };
  const { $, push, requests, click } = await start(snapshot);
  click("btnRetry");
  for (const [tab, url] of [["s1MethodAuto", "/api/stage1/auto/run"], ["s1MethodRelay", "/api/stage1/relay/start"], ["s1MethodSSH", "/api/stage1/ssh/run"]]) {
    click(tab);
    click("btnS1Execute");
    await flush();
    const [gotURL, body] = requests.at(-1);
    assert.equal(gotURL, url);
    assert.deepEqual([body.mode, body.confirm, body.image_sha256, body.sysupgrade_sha256], ["execute", true, "first", "permanent"]);
    settle(push, snapshot);
  }
  settle(push, { ...snapshot, initramfs: { ...snapshot.initramfs, sha256: "second" } });
  click("btnS1Execute");
  await flush();
  assert.equal(requests.at(-1)[1].image_sha256, "second");
  push({ ...snapshot, gates: { ...snapshot.gates, stage1_execute_ready: false } });
  assert.equal($("btnS1Execute").disabled, true, "no write without a passed safety check");
});

test("uncertain handoffs stay visible and are never shown as done", async () => {
  const state = {
    gates: {},
    sysupgrade: { device_id: "mf289f", md5: "abc", fit: {} },
    stage2_result: { image_md5: "abc", flash_unconfirmed: true, sysupgrade_test_passed: true, device_id: "mf289f", openwrt_release: "25.12.6" },
    post_install: { first_boot_pending: true, all_healthy: false, device_id: "mf289f" },
  };
  const { $, push, hidden } = await start(state);
  assert.equal(hidden("panelDone"), true);
  assert.match($("drawerReports").innerHTML, /unconfirmed/i);
  assert.match($("drawerReports").innerHTML, /first boot/i);
  push({ ...state, stage2_result: { ...state.stage2_result, cleanup_unconfirmed: true, flash_unconfirmed: false }, post_install: undefined });
  assert.equal(hidden("panelDone"), true);
  push({ ...state, post_install: { all_healthy: true, is_permanent: true, device_id: "mf289f", openwrt_release: "25.12.6", warnings: ["Wi-Fi inactive on radio0"] } });
  assert.equal(hidden("panelDone"), false);
  assert.match($("doneTitle").textContent, /with notes/);
  assert.match($("drawerReports").innerHTML, /radio0/);
});

test("the MF286D done screen offers no core tuning", async () => {
  const fw = { ...tested, device_id: "", firmware: "BD_MF286DV1.0.0B21", verified_firmware: false };
  const { hidden } = await start({
    gates: {}, stock_root: fw, router_layout: layoutOK("mf286d"),
    stage2_result: { flash_initiated: true, device_id: "mf286d", openwrt_release: "25.12.6" },
    post_install: { all_healthy: true, is_permanent: true, device_id: "mf286d", openwrt_release: "25.12.6" },
  });
  assert.equal(hidden("panelDone"), false);
  assert.equal(hidden("btnInstallIRQ"), true, "the MF286D needs no core tuning");
});

test("a verified install sends one success report when opted in, else offers GitHub", async () => {
  const done = {
    gates: {}, stock_root: { ...tested, device_id: "", firmware: "BD_MF286DV1.0.0B21", verified_firmware: false }, router_layout: layoutOK("mf286d"),
    stage2_result: { flash_initiated: true, device_id: "mf286d", openwrt_release: "25.12.6" },
    post_install: { all_healthy: true, is_permanent: true, device_id: "mf286d", openwrt_release: "25.12.6" },
  };
  const withService = { "/api/state": { device_profiles: PROFILES, partitions: PARTS, state: done, report_service: true } };
  const a = await start(done, { responses: withService });
  await flush();
  a.push(done);
  await flush();
  assert.equal(a.requests.filter(([u]) => u === "/api/report/success").length, 1);
  assert.match(a.$("doneShareText").textContent, /Sending|sent/);
  a.push({ ...done, success_report: { issue_url: "https://github.com/x/y/issues/7" } });
  assert.match(a.$("doneShareText").textContent, /sent/);
  assert.equal(a.$("doneIssueLink").href, "https://github.com/x/y/issues/7");
  assert.equal(a.hidden("doneGithubLink"), true, "no second way to report once sent");

  const b = await start(done);
  await flush();
  assert.equal(b.requests.filter(([u]) => u === "/api/report/success").length, 0, "no service, nothing sent");
  assert.match(b.$("doneShareText").textContent, /BD_MF286DV1\.0\.0B21 isn’t on the tested list/);
  assert.equal(b.hidden("btnSendSuccess"), true);
  assert.match(b.$("doneGithubLink").href, /template=compatibility_report\.yml&title=.*Works.*&report=.*it%20worked/);

  // Offline failure queues the report and retries when the browser comes back online.
  const c = await start(done, { responses: { ...withService, "/api/report/success": { error: "offline", retryable: true } } });
  await flush();
  c.push({ ...done, success_pending: true, success_report: { error: "offline", retryable: true } });
  assert.match(c.$("doneShareText").textContent, /No internet yet/);
  assert.equal(c.hidden("btnSendSuccess"), false);
  const beforeOnline = c.requests.filter(([u]) => u === "/api/report/success").length;
  c.listeners.online();
  await flush();
  assert.equal(c.requests.filter(([u]) => u === "/api/report/success").length, beforeOnline + 1, "online event retries queued report");
  c.$("shareResultChk").checked = false;
  c.change("shareResultChk");
  await flush();
  assert.equal(c.requests.filter(([u, body]) => u === "/api/report/success" && body?.action === "disarm").length, 1, "unticking disarms queued report");
});

test("a ticked layout report goes out when the user leaves the step or closes the page", async () => {
  const unknown = {
    gates: {},
    stock_root: { firmware: "BD_MF287PROV1.0.0B04", root: true },
    router_layout: { checked: true, match: false, closest: "mf289f", diffs: [{ mtd: "mtd12", expected_name: "cfg-param", expected_size: 1, found_name: "cfg-param", found_size: 2 }], partitions: [{ mtd: "mtd0", name: "0:SBL1", size: 262144, erasesize: 65536 }] },
  };
  const service = (state) => ({ "/api/state": { device_profiles: PROFILES, partitions: PARTS, state, report_service: true } });
  const seen = (env, action) => env.requests.filter(([u, b]) => u === "/api/report/seen" && b.action === action).length;

  // Ticked: the server holds it, nothing is sent until the user leaves.
  const a = await start(unknown, { responses: service(unknown) });
  await flush();
  assert.equal(a.hidden("seenRow"), false);
  assert.equal(a.$("seenChk").checked, true);
  assert.equal(seen(a, "arm"), 1);
  assert.equal(seen(a, "send"), 0, "nothing sent while the user is still here");
  a.click("btnSupportReport");
  await flush();
  assert.equal(seen(a, "send"), 1, "opening a GitHub report sends it");
  a.push({ ...unknown, seen_report: { issue_url: "https://github.com/x/y/issues/8" } });
  assert.match(a.$("seenSub").innerHTML, /Sent\..*issues\/8/);
  assert.equal(a.$("seenChk").disabled, true);
  a.listeners.pagehide();
  await flush();
  assert.equal(seen(a, "send"), 1, "sent once only");

  // Closing the page sends it, with keepalive.
  const b = await start(unknown, { responses: service(unknown) });
  await flush();
  b.listeners.pagehide();
  await flush();
  assert.equal(seen(b, "send"), 1);
  assert.deepEqual(b.keepalive, ["/api/report/seen"]);

  // Unticked: the server forgets it and nothing goes out; the setting is shared.
  const c = await start(unknown, { responses: service(unknown) });
  await flush();
  c.$("seenChk").checked = false;
  c.change("seenChk");
  await flush();
  assert.equal(seen(c, "disarm"), 1);
  assert.equal(c.$("shareResultChk").checked, false, "one setting for all reports");
  c.click("btnSupportReport");
  c.listeners.pagehide();
  await flush();
  assert.equal(seen(c, "send"), 0, "unticked: never sent");

  // Untested firmware: Continue is the way out of this step.
  const untested = { ...unknown, stock_root: { ...unknown.stock_root, firmware: "BD_MF286DV1.0.0B21" }, router_layout: { ...layoutOK("mf286d"), partitions: unknown.router_layout.partitions } };
  const d = await start(untested, { responses: service(untested) });
  await flush();
  d.$("ackUntested").checked = true;
  d.change("ackUntested");
  d.click("btnNext");
  await flush();
  assert.equal(seen(d, "send"), 1);

  const testedState = { gates: {}, stock_root: tested, router_layout: { ...layoutOK(), partitions: unknown.router_layout.partitions } };
  const e = await start(testedState, { responses: service(testedState) });
  await flush();
  assert.equal(e.hidden("seenRow"), true, "nothing to send for a tested router");
  const f = await start(unknown);
  await flush();
  f.listeners.pagehide();
  await flush();
  assert.equal(f.hidden("seenRow"), true, "no service, no tick box");
  assert.equal(f.requests.filter(([u]) => u === "/api/report/seen").length, 0);
});

test("a router without access offers one report and the firmware name and error", async () => {
  const noAccess = { gates: {}, last_error: "Router check failed: chkSvr command did not return uid 0", router_access: { failed: true, firmware: "BD_MF287PROV1.0.0B04", reason: "denied" } };
  const responses = { "/api/state": { device_profiles: PROFILES, partitions: PARTS, state: noAccess, report_service: true } };
  const a = await start(noAccess, { responses });
  await flush();
  assert.equal(a.hidden("noAccessReportLink"), false);
  assert.match(a.$("noAccessReportLink").href, /template=compatibility_report\.yml&title=%5BNo%20access%5D%3A%20BD_MF287PROV1\.0\.0B04&report=.*denied/);
  assert.equal(a.hidden("btnSupportReport"), true);
  assert.equal(a.hidden("btnStockProbe"), false, "retrying helps with a cable or Wi-Fi problem");
  assert.equal(a.hidden("routerSupported"), true);
  assert.equal(a.hidden("seenRow"), false);
  assert.equal(a.$("seenLabel").textContent, "Send firmware name and error");
  assert.equal(a.requests.filter(([u, b]) => u === "/api/report/seen" && b.action === "arm").length, 1);
  a.click("noAccessReportLink");
  await flush();
  assert.equal(a.requests.filter(([u, b]) => u === "/api/report/seen" && b.action === "send").length, 1);

  // Without the firmware name there is nothing to send, but the GitHub report stays.
  const bare = { ...noAccess, router_access: { failed: true, reason: "unreachable" } };
  const b = await start(bare, { responses: { "/api/state": { ...responses["/api/state"], state: bare } } });
  await flush();
  assert.equal(b.hidden("seenRow"), true);
  assert.equal(b.hidden("noAccessReportLink"), false);
  assert.match(b.$("noAccessReportLink").href, /unknown%20firmware/);

  // An unknown layout: retrying can't change the answer.
  const unknown = { gates: {}, stock_root: { firmware: "BD_MF287PROV1.0.0B04", root: true }, router_layout: { checked: true, match: false, closest: "mf289f", diffs: [] } };
  const c = await start(unknown);
  await flush();
  assert.equal(c.hidden("btnSupportReport"), false);
  assert.equal(c.hidden("btnStockProbe"), true);
  assert.equal(c.hidden("routerSupported"), true);
});

test("see what's sent shows the exact report, or the known fields before an install", async () => {
  const unknown = {
    gates: {},
    stock_root: { firmware: "BD_MF287PROV1.0.0B04", root: true },
    router_layout: { checked: true, match: false, closest: "mf289f", diffs: [], partitions: [{ mtd: "mtd0", name: "0:SBL1", size: 262144, erasesize: 65536 }] },
  };
  const payload = { kind: "seen", verdict: "unsupported", firmware: "BD_MF287PROV1.0.0B04", partitions: [{ mtd: "mtd0", name: "0:SBL1" }] };
  const state = { device_profiles: PROFILES, partitions: PARTS, report_service: true, report_host: "relay.example" };
  const a = await start(unknown, { responses: { "/api/state": { ...state, state: unknown }, "/api/report/seen": payload } });
  await flush();
  assert.equal(a.hidden("seenPeek"), false);
  a.click("seenPeekBtn");
  await flush();
  assert.equal(a.requests.filter(([u, b]) => u === "/api/report/seen" && b.action === "preview").length, 1);
  assert.equal(a.requests.filter(([u, b]) => u === "/api/report/seen" && b.action === "send").length, 0, "a preview sends nothing");
  assert.match(a.$("seenPeekText").textContent, /relay\.example[\s\S]*"partitions"/);
  assert.equal(a.$("seenPeekBtn").textContent, "Hide");
  a.click("seenPeekBtn");
  assert.equal(a.hidden("seenPeekText"), true);

  const testedState = { gates: {}, stock_root: tested, router_layout: layoutOK() };
  const b = await start(testedState, { responses: { "/api/state": { ...state, state: testedState } } });
  await flush();
  assert.equal(b.hidden("sharePeek"), false);
  b.click("sharePeekBtn");
  const text = b.$("sharePeekText").textContent;
  assert.match(text, /"kind": "works"/);
  assert.match(text, /"firmware": "CR_VDFDEMF289FV1\.0\.0B08"/);
  assert.match(text, /"openwrt_release": "25\.12\.6"/);
  assert.match(text, /"warnings": "<number of notes from the final check>"/);
  assert.equal(b.requests.filter(([u]) => u === "/api/report/success").length, 0);

  const c = await start(testedState);
  await flush();
  assert.equal(c.hidden("sharePeek"), true, "no service, no preview");
});

test("a failed step offers a prefilled GitHub issue without paths from this PC", async () => {
  const env = await start({ gates: {}, workspace_dir: "/home/alice/zte2wrt" });
  const { $, push, hidden } = env;
  const base = { stock_root: tested, router_layout: layoutOK(), gates: {}, workspace_dir: "/home/alice/zte2wrt" };
  await toRun(env, base);
  push({ ...base, busy: true });
  push({ ...base, last_error: "sha256 mismatch in /home/alice/zte2wrt/images/x.itb" });
  assert.equal(hidden("stopReportLink"), false);
  const href = decodeURIComponent($("stopReportLink").href);
  assert.match(href, /report=\*\*Result:\*\* stopped at/);
  assert.match(href, /sha256 mismatch in <workspace>\/images\/x\.itb/);
  assert.doesNotMatch(href, /alice/);
});

test("MF286D with Nordic B14 shows the modem firmware note in Details", async () => {
  const probe = { ...tested, device_id: "mf286d", firmware: "Nordic_MF286D_B14" };
  const { $, push } = await start({ gates: {}, stock_root: probe, router_layout: layoutOK("mf286d") });
  assert.match($("drawerReports").innerHTML, /openwrt\.org\/toh\/zte\/mf286d#internal_modem/);
  push({ gates: {}, stock_root: tested, router_layout: layoutOK() });
  assert.doesNotMatch($("drawerReports").innerHTML, /Nordic B14/);
});

test("the link readout follows the stock router, then OpenWrt", async () => {
  const { $, probes, push, app } = await start({ gates: {} });
  assert.deepEqual(probes[0], ["/api/network/probe", { host: "192.168.0.1", port: 80 }]);
  push({ gates: { stage1_complete: true, stage1_reboot_ready: false }, initramfs: { device_id: "mf289f", fit: {} }, stage1_execute: { status: "stage1_verified_ok" } });
  // The new address shows at once, without the old address's last reply time.
  assert.equal($("linkAddr").textContent, "192.168.1.1");
  assert.equal($("linkMs").textContent, "");
  await flush();
  await app.poll();
  assert.deepEqual(probes.at(-1), ["/api/network/probe", { host: "192.168.1.1", port: 22 }]);
});

// ---------- pure logic ----------

test("flash map infers progress from a running automatic backup", () => {
  const st = { busy: true, backup_progress: { index: 2, partition: "mtd9", phase: "dumping" } };
  assert.deepEqual(partitionStates(PARTS, st).map((p) => p.status), ["verified", "active", "pending"]);
  const failed = { busy: false, backup_progress: { index: 3, partition: "mtd17", phase: "failed" } };
  assert.deepEqual(partitionStates(PARTS, failed).map((p) => p.status), ["pending", "pending", "failed"]);
  const done = { backup: { partitions: { mtd0: { verified: true }, mtd9: { verified: true }, mtd17: { verified: true } } } };
  assert.deepEqual(partitionStates(PARTS, done).map((p) => p.status), ["verified", "verified", "verified"]);
});

test("block reasons explain the first missing prerequisite", () => {
  const reason = (state, action, opts) => {
    const st = stateForDevice({ gates: {}, ...state }, "mf289f");
    return blockReason(action, st, deriveView(st, "mf289f", PARTS), opts);
  };
  assert.equal(reason({}, "s1Execute"), "why.needImages");
  assert.equal(reason({ initramfs: { fit: {} }, sysupgrade: { fit: {} }, gates: { images_ready: true } }, "s1Execute"), "why.needBackup");
  assert.equal(reason({ gates: { critical_rollback_hold: true } }, "s1Preflight"), "why.critical");
  assert.equal(reason({}, "s2Flash"), "why.needSysupgrade");
  assert.equal(reason({ sysupgrade: { fit: {} } }, "s2Flash"), "why.needInspect");
  assert.equal(reason({}, "irq", { deviceId: "mf286d" }), "why.mf286d");
  assert.equal(ROUTER_TASKS.length, 3);
});

test("result cards escape router output", () => {
  const t = (k, v) => `${k}${v ? JSON.stringify(v) : ""}`;
  const out = R.stockRoot(t, { firmware: "<img src=x onerror=alert(1)>", root: true, identity: "<b>", transport: "x", router_ip: "y" }, "mf289f");
  assert.doesNotMatch(out, /<img|<b>/);
  const log = R.logLine({ level: "error\"><script>", time: "1", step: "s", message: "<script>alert(1)</script>" });
  assert.doesNotMatch(log, /<script>/);
});

test("the autopilot pauses for both writes and never returns a write action", () => {
  const view = (state) => deriveView(stateForDevice({ gates: {}, ...state }, "mf289f"), "mf289f", PARTS);
  const act = (state, ctx = {}) => {
    const st = stateForDevice({ gates: {}, ...state }, "mf289f");
    return nextAction(st, view(state), { method: "auto", wifi: true, attempted: new Set(), reachable: false, ...ctx });
  };
  const ready = { initramfs: { fit: {} }, sysupgrade: { fit: {} }, backup: {}, gates: { images_ready: true, backup_ready: true, stage1_preflight_ready: true, stage1_execute_ready: true } };
  assert.deepEqual(act(ready), { kind: "pause", task: "write1" });
  const s2 = { ...ready, stage2_inspect: { ready_for_stage2: true }, gates: { ...ready.gates, stage2_flash_ready: true } };
  assert.deepEqual(act(s2), { kind: "pause", task: "write2" });
  assert.equal(act({}, { attempted: new Set(["initramfs"]) }).kind, "stuck");
  assert.equal(act({ gates: { critical_rollback_hold: true } }).kind, "stop");
  assert.equal(act({ busy: true }).kind, "busy");
  const keys = new Set(["initramfs", "asu", "sysupgrade", "backup", "backupRelay", "backupSSH", "preflight", "reboot", "inspect", "wait", "verify"]);
  for (const state of [{}, { initramfs: { fit: {} } }, ready, s2]) {
    const a = act(state);
    if (a.kind === "call") assert.ok(keys.has(a.key), a.key);
  }
  assert.equal(RUN_TASKS.filter((x) => x.you === "confirm").length, 2);
});

test("router verdicts: layout decides the model, firmware decides tested", () => {
  const root = { firmware: "X", verified_firmware: false, root: true };
  assert.deepEqual(routerVerdict({}), { state: "none", deviceId: "" });
  assert.deepEqual(routerVerdict({ router_access: { failed: true } }), { state: "noaccess", deviceId: "" });
  assert.deepEqual(routerVerdict({ stock_root: root, router_layout: { checked: true, match: true, device_id: "mf286d" } }), { state: "untested", deviceId: "mf286d" });
  assert.equal(routerVerdict({ stock_root: { ...root, verified_firmware: true, device_id: "mf289f" }, router_layout: { checked: true, match: true, device_id: "mf289f" } }).state, "tested");
  assert.equal(routerVerdict({ stock_root: { ...root, verified_firmware: true }, router_layout: { checked: true, match: false } }).state, "unsupported");
  assert.equal(routerVerdict({ stock_root: root }).state, "unknown");
});

// ---------- static consistency ----------

test("every string key exists in both languages", () => {
  const en = Object.keys(STRINGS.en).sort();
  assert.deepEqual(Object.keys(STRINGS.de).sort(), en);
  const used = new Set();
  for (const m of html.matchAll(/data-i18n(?:-html|-placeholder|-aria)?="([^"]+)"/g)) used.add(m[1]);
  for (const src of Object.values(js)) for (const m of src.matchAll(/\bt\("([a-z0-9.]+)"/gi)) used.add(m[1]);
  for (const m of js["logic.mjs"].matchAll(/"((?:why|status)\.[a-zA-Z0-9]+)"/g)) used.add(m[1]);
  for (const n of [1, 2, 3, 4, 5]) used.add(`step.${n}`);
  for (const task of ROUTER_TASKS) { used.add(`takeover.${task}.title`); used.add(`takeover.${task}.body`); }
  for (const k of ["auto", "light", "dark"]) used.add(`theme.${k}`);
  for (const k of ["connecting", "connected", "disconnected"]) used.add(`conn.${k}`);
  for (const k of ["auto", "relay", "ssh"]) used.add(`p3.method.${k}Note`);
  for (const k of ["waiting", "ok", "no"]) used.add(`p4.reach.${k}`);
  const missing = [...used].filter((k) => !(k in STRINGS.en));
  assert.deepEqual(missing, []);
});

test("every element the controller touches exists in index.html", () => {
  const ids = new Set([...html.matchAll(/\bid="([^"]+)"/g)].map((m) => m[1]));
  const referenced = new Set();
  const src = js["app.mjs"];
  for (const m of src.matchAll(/(?<![\w.])(?:\$|on|setText|setHTML|liveLine)\(\s*"([A-Za-z0-9]+)"/g)) referenced.add(m[1]);
  for (const m of src.matchAll(/\[\s*"([a-z]+[A-Z][A-Za-z0-9]*)",\s*"[a-z]+"\s*\]/g)) referenced.add(m[1]);
  for (const m of src.matchAll(/"((?:btn|panel|scr|device|upload|path)[A-Z][A-Za-z0-9]*)"/g)) referenced.add(m[1]);
  for (const p of ["routerLive", "workLive"]) for (const s of ["Icon", "Title", "Sub"]) referenced.add(p + s);
  for (const n of [1, 2, 3, 4, 5]) for (const s of ["", "N", "Note"]) referenced.add(`stp${n}${s}`);
  const missing = [...referenced].filter((id) => !ids.has(id));
  assert.deepEqual(missing, []);
  assert.ok(referenced.size > 100, `only ${referenced.size} IDs found; the scan pattern is probably broken`);
});
