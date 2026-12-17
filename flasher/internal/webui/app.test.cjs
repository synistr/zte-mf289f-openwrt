// Run the embedded application with an in-memory DOM, SSE stream and HTTP API.
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const { join } = require("node:path");
const { test } = require("node:test");
const vm = require("node:vm");

const app = readFileSync(join(__dirname, "static/app.js"), "utf8");

async function start(state) {
  const elements = new Map();
  function element(id) {
    if (!elements.has(id)) {
      const classes = new Set();
      elements.set(id, Object.assign(new EventTarget(), {
        value: "", style: {}, classList: {
          add: (name) => classes.add(name),
          remove: (name) => classes.delete(name),
          contains: (name) => classes.has(name),
          toggle: (name, on) => on ? classes.add(name) : classes.delete(name),
        },
      }));
    }
    return elements.get(id);
  }
  const profiles = ["mf289f", "mf286d"].map((id) => ({ id, partitions: [] }));
  const requests = [];
  const events = new EventTarget();
  vm.runInNewContext(app, {
    document: { documentElement: {}, getElementById: element, querySelector: () => null, querySelectorAll: () => [] },
    FormData, URLSearchParams, window: { location: { search: "?lang=en" } },
    EventSource: class { constructor() { return events; } },
    fetch: async (url, opts) => {
      if (opts) requests.push([url, opts.body instanceof FormData ? opts.body : JSON.parse(opts.body)]);
      return { ok: true, json: async () => ({ device_profiles: profiles, state }) };
    },
  });
  await new Promise(setImmediate);
  const push = (value) => events.dispatchEvent(Object.assign(new Event("state"), { data: JSON.stringify(value) }));
  return { element, requests, push };
}

for (const [old, model] of [["mf289f", "mf286d"], ["mf286d", "mf289f"]]) {
  test("explicit " + model + " selection survives " + old + " workspace updates", async () => {
    const saved = {
      backup: { device_id: old, audit: { device_id: old } },
      post_install: { device_id: old, all_healthy: true },
      stage2_inspect: { device_id: old, ready_for_stage2: true },
      initramfs: { device_id: old, fit: {} },
      sysupgrade: { device_id: old, fit: {} },
      gates: { images_ready: true, backup_ready: true, stage1_preflight_ready: true,
        stage1_execute_ready: true, stage2_flash_ready: true },
    };
    const { element, requests, push } = await start(saved);
    const select = element("deviceProfileSelect");
    assert.equal(select.value, old);
    assert.equal(element("wifiHostname").value, old.toUpperCase() + "-OpenWrt");
    element("s2ConfirmChk").checked = true;
    select.value = model;
    select.dispatchEvent(new Event("change"));
    assert.equal(element("s2ConfirmChk").checked, false);
    assert.equal(element("btnS2Flash").disabled, true);
    assert.equal(element("wifiSSID2G").value, model.toUpperCase() + "-OpenWrt-2G");
    element("wifiHostname").value = "custom-name";
    push(saved);
    push({ ...saved, initramfs: { device_id: model, fit: {} } });
    assert.equal(element("btnS1AutoExecute").disabled, true);
    assert.equal(element("btnS2Flash").disabled, true);
    assert.equal(element("wifiMultiCoreChk").disabled, model === "mf286d");
    assert.equal(element("wifiHostname").value, "custom-name");
    assert.equal(select.value, model);
    element("btnDownloadSysupgrade").dispatchEvent(new Event("click"));
    assert.equal(requests[0][1].device_id, model);
    push({ ...saved, gates: { critical_rollback_hold: true } });
    assert.equal(element("criticalBanner").classList.contains("hidden"), false);
  });
}

test("initial selection favors a verified image over an old backup", async () => {
  const { element } = await start({ backup: { device_id: "mf289f" }, sysupgrade: { device_id: "mf286d", fit: {} } });
  assert.equal(element("deviceProfileSelect").value, "mf286d");
});

test("manual Firmware Selector box warns to append add-on packages on 25.12", async () => {
  const elements = new Map();
  function element(id) {
    if (!elements.has(id)) {
      const classes = new Set();
      elements.set(id, Object.assign(new EventTarget(), {
        value: "", innerHTML: "", textContent: "", style: {}, classList: {
          add: (name) => classes.add(name),
          remove: (name) => classes.delete(name),
          contains: (name) => classes.has(name),
          toggle: (name, on) => on ? classes.add(name) : classes.delete(name),
        },
      }));
    }
    return elements.get(id);
  }
  const events = new EventTarget();
  let mode = "append";
  let version = "25.12.6";
  vm.runInNewContext(app, {
    document: { documentElement: {}, getElementById: element, querySelector: () => null, querySelectorAll: () => [] },
    URLSearchParams, window: { location: { search: "?lang=en" } },
    EventSource: class { constructor() { return events; } },
    fetch: async (url) => {
      if (url === "/api/images/render-defaults") {
        return {
          ok: true,
          json: async () => ({
            version,
            packages_mode: mode,
            packages: mode === "append" ? "luci luci-ssl" : "base-files luci",
            script: "#!/bin/sh\n",
            firmware_selector_url: "https://firmware-selector.openwrt.org/",
          }),
        };
      }
      return { ok: true, json: async () => ({ device_profiles: [{ id: "mf289f", partitions: [] }], state: {} }) };
    },
  });
  await new Promise(setImmediate);
  element("btnRenderDefaults").dispatchEvent(new Event("click"));
  await new Promise(setImmediate);
  assert.match(element("renderedDefaultsBox").innerHTML, /APPEND this list/);
  mode = "replace";
  version = "24.10.8";
  element("btnRenderDefaults").dispatchEvent(new Event("click"));
  await new Promise(setImmediate);
  assert.match(element("renderedDefaultsBox").innerHTML, /Complete package list/);
});

test("uncertain handoff and pending defaults are never displayed as final results", async () => {
  const snapshot = {
    gates: {stage2_flash_ready: false},
    sysupgrade: { device_id: "mf289f", md5: "abc", fit: {} },
    stage2_result: { image_md5: "abc", flash_unconfirmed: true, sysupgrade_test_passed: true },
    post_install: { first_boot_pending: true, all_healthy: false },
  };
  const {element} = await start(snapshot);
  assert.match(element("stage2FlashReport").innerHTML, /unconfirmed/i);
  assert.doesNotMatch(element("stage2FlashReport").innerHTML, /aborted/i);
  assert.equal(element("btnS2Flash").disabled, true);
  assert.equal(element("s2ConfirmChk").checked, false);
  assert.match(element("postInstallBadge").innerHTML, /first boot/i);
});

test("a completed Stage 1 retains its report after the reboot approval is used", async () => {
  const snapshot = {
    initramfs: { device_id: "mf289f", md5: "abc", fit: {} },
    stage1_execute: { status: "stage1_verified_ok", image_md5: "abc", summary: "Trigger reboot now" },
    gates: { stage1_complete: true, stage1_reboot_ready: true },
  };
  const { element, push } = await start(snapshot);
  assert.equal(element("stage1RebootCard").classList.contains("hidden"), false);
  assert.equal(element("btnS1AutoReboot").disabled, false);
  push({ ...snapshot, gates: { stage1_complete: true, stage1_reboot_ready: false } });
  assert.equal(element("stage1RebootCard").classList.contains("hidden"), true);
  assert.equal(element("btnS1AutoReboot").disabled, true);
  assert.equal(element("btnS1SSHReboot").disabled, true);
  assert.match(element("stage1Badge").innerHTML, /verified/i);
  assert.doesNotMatch(element("stage1ExecuteReport").innerHTML, /trigger reboot/i);
});

test("interrupted cleanup and inactive Wi-Fi remain visible", async () => {
  const { element, push } = await start({
    gates: {},
    stage2_result: { cleanup_unconfirmed: true, image_md5: "abc", openwrt_release: "25.12.6" },
  });
  assert.match(element("stage2FlashReport").innerHTML, /volume removal unconfirmed/i);
  assert.match(element("stage2FlashReport").innerHTML, /25\.12\.6/);
  assert.doesNotMatch(element("stage2FlashReport").innerHTML, /aborted/i);
  assert.match(element("stage2Badge").innerHTML, /unconfirmed/i);
  push({ gates: {}, post_install: { all_healthy: true, warnings: ["Wi-Fi inactive on radio0, radio1"] } });
  assert.match(element("postInstallBadge").innerHTML, /warnings/i);
  assert.doesNotMatch(element("postInstallBadge").innerHTML, /all healthy/i);
  assert.match(element("postInstallReport").innerHTML, /radio0, radio1/);
});

test("replacing an image clears approval before the server replies", async () => {
  const { element, push } = await start({
    busy: false,
    gates: {stage2_flash_ready: true},
    sysupgrade: {device_id: "mf289f", sha256: "previous", fit: {}},
    stage2_inspect: {device_id: "mf289f", ready_for_stage2: true},
  });
  assert.equal(element("btnS2Flash").disabled, false);
  element("s2ConfirmChk").checked = true;
  element("btnBuildASU").dispatchEvent(new Event("click"));
  assert.equal(element("s2ConfirmChk").checked, false);
  push({ gates: {}, last_error: "HTTP 403" });
  assert.equal(element("btnS2Flash").disabled, true);
});

test("post-install writes require a matching boot after an uncertain handoff", async () => {
  const state = {
    gates: {},
    stage2_result: { flash_unconfirmed: true, device_id: "mf289f", openwrt_release: "25.12.6" },
    post_install: { all_healthy: false, device_id: "mf289f", openwrt_release: "24.10.8" },
  };
  const {element, push} = await start(state);
  assert.equal(element("btnInstallIRQ").disabled, true);
  assert.equal(element("btnInstallWatchcat").disabled, true);
  assert.match(element("stage2FlashReport").innerHTML, /unconfirmed/i);
  push({
    ...state,
    sysupgrade: { device_id: "mf289f", md5: "img", fit: {} },
    stage2_result: { ...state.stage2_result, image_md5: "img", flash_initiated: true, flash_unconfirmed: false, message: "Flashing NAND" },
    post_install: { ...state.post_install, is_permanent: true },
  });
  assert.doesNotMatch(element("stage2FlashReport").innerHTML, /Flashing NAND/i);
  assert.match(element("stage2FlashReport").innerHTML, /review the result/i);
  push({ ...state, post_install: { ...state.post_install, openwrt_release: "25.12.6", all_healthy: true } });
  assert.equal(element("btnInstallIRQ").disabled, false);
  assert.equal(element("btnInstallWatchcat").disabled, false);
  assert.match(element("stage2FlashReport").innerHTML, /Board and version match/);
  assert.doesNotMatch(element("stage2FlashReport").innerHTML, /unconfirmed|aborted/i);
});

test("Stage 1 approval follows both images across all transports", async () => {
  const snapshot = {
    initramfs: { device_id: "mf289f", sha256: "first", fit: {} },
    sysupgrade: { device_id: "mf289f", sha256: "permanent", fit: {} },
    backup: { device_id: "mf289f", audit: {} },
    gates: { images_ready: true, backup_ready: true, stage1_preflight_ready: true, stage1_execute_ready: true },
  };
  const { element, push, requests } = await start(snapshot);
  const modes = ["Auto", "Relay", "SSH"];
  for (const mode of modes) {
    element("s1" + mode + "ConfirmChk").checked = true;
    element("btnS1" + mode + "Execute").dispatchEvent(new Event("click"));
    assert.equal(requests.at(-1)[1].image_sha256, "first");
    assert.equal(requests.at(-1)[1].sysupgrade_sha256, "permanent");
  }
  for (const id of ["openwrtVersionInput", "btnDownloadInitramfs", "btnPathInitramfs", "btnUploadInitramfs"]) {
    for (const mode of modes) element("s1" + mode + "ConfirmChk").checked = true;
    element("uploadInitramfsInput").files = ["fixture"];
    element(id).dispatchEvent(new Event(id === "openwrtVersionInput" ? "change" : "click"));
    for (const mode of modes) assert.equal(element("s1" + mode + "ConfirmChk").checked, false);
  }
  element("s1AutoConfirmChk").checked = true;
  push({ ...snapshot, initramfs: { ...snapshot.initramfs, sha256: "second" } });
  assert.equal(element("s1AutoConfirmChk").checked, false);
  push(snapshot);
  element("s1AutoConfirmChk").checked = true;
  push({ ...snapshot, sysupgrade: { ...snapshot.sysupgrade, sha256: "changed" } });
  assert.equal(element("s1AutoConfirmChk").checked, false);
  push({ gates: {}, last_error: "HTTP 403" });
  for (const mode of modes) assert.equal(element("btnS1" + mode + "Execute").disabled, true);
});

test("clearing or replacing the image keeps an initiated installation visible until boot verification", async () => {
  const run = { flash_initiated: true, device_id: "mf289f", openwrt_release: "25.12.6", image_md5: "old", message: "Do not unplug power." };
  const snapshot = { gates: {}, stage2_result: run };
  const { element, push } = await start(snapshot);
  for (const img of [undefined, { device_id: "mf289f", md5: "new", fit: {} }]) {
    push({ ...snapshot, sysupgrade: img });
    assert.equal(element("stage2FlashReport").classList.contains("hidden"), false);
    assert.match(element("stage2FlashReport").innerHTML, /Do not unplug power/);
    assert.equal(element("btnInstallIRQ").disabled, true);
    assert.equal(element("btnInstallWatchcat").disabled, true);
  }
  push({ ...snapshot, post_install: { all_healthy: true, is_permanent: true, device_id: "mf289f", openwrt_release: "25.12.6" } });
  assert.equal(element("btnInstallIRQ").disabled, false);
  assert.equal(element("btnInstallWatchcat").disabled, false);
});

test("only a verified rollback advises rebooting before a retry", async () => {
  const { element, push } = await start({ gates: {}, stage1_execute: {status:"rollback_verified_ok",exit_code:31} });
  const result = element("stage1ExecuteReport");
  assert.match(result.innerHTML, /exit 35/i);
  assert.match(result.innerHTML, /reboot cleanly.*repeat Step A/);
  push({ gates: {critical_rollback_hold:true}, stage1_execute: {status:"critical_rollback_failed",exit_code:32} });
  assert.doesNotMatch(result.innerHTML, /reboot cleanly/);
  assert.equal(element("criticalBanner").classList.contains("hidden"), false);
});

test("MF286D profile and Nordic B14 probe show the modem firmware note", async () => {
  const { element, push } = await start({ gates: {} });
  const select = element("deviceProfileSelect");
  assert.equal(element("mf286dModemNote").classList.contains("hidden"), true);
  select.value = "mf286d";
  select.dispatchEvent(new Event("change"));
  assert.equal(element("mf286dModemNote").classList.contains("hidden"), false);
  push({
    gates: {},
    stock_root: {
      device_id: "mf286d",
      firmware: "Nordic_MF286D_B14",
      verified_firmware: true,
      root: true,
      identity: "uid=0(root)",
      transport: "chkSvr",
      router_ip: "192.168.0.1",
    },
  });
  assert.match(element("stockRootReport").innerHTML, /openwrt\.org\/toh\/zte\/mf286d#internal_modem/);
  assert.match(element("stockRootReport").innerHTML, /Nordic B14 detected/);
  push({
    gates: {},
    stock_root: {
      device_id: "mf289f",
      firmware: "CR_VDFDEMF289FV1.0.0B08",
      verified_firmware: true,
      root: true,
      identity: "uid=0(root)",
      transport: "chkSvr",
      router_ip: "192.168.0.1",
    },
  });
  assert.doesNotMatch(element("stockRootReport").innerHTML, /Nordic B14/);
});
