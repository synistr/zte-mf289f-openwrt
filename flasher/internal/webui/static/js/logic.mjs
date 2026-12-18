// Pure view logic: which results apply to the selected model, what each step
// shows, and why an action is locked. No DOM access, so it is unit-tested directly.

export const ROUTER_TASKS = ["stage1_flash", "stage1_reboot", "stage2_flash"];

// Filter a copy so switching back can still show the original verified results.
// A rollback hold always applies, including while another model is selected.
export function stateForDevice(state, id, mismatchMsg = (model) => `model ${model}`) {
  const gates = { ...(state.gates || {}) };
  const st = { ...state, gates };
  for (const key of ["initramfs", "sysupgrade", "backup", "stage1_preflight", "stage1_execute", "post_install"]) {
    if (st[key] && (st[key].device_id || "mf289f") !== id) {
      if (key === "stage1_execute" && gates.critical_rollback_hold) continue;
      st[key] = null;
    }
  }
  if (st.stock_root?.device_id && st.stock_root.device_id !== id) {
    gates.stage1_preflight_ready = false;
    gates.stage1_complete = false;
  }
  if (!st.initramfs || !st.sysupgrade) gates.images_ready = false;
  if (!st.initramfs || !st.backup) gates.backup_ready = false;
  if (!gates.backup_ready) gates.stage1_preflight_ready = false;
  if (!gates.stage1_preflight_ready || !gates.images_ready) gates.stage1_execute_ready = false;
  if (!st.initramfs || !st.stage1_execute) gates.stage1_complete = false;
  if (st.stage2_inspect?.device_id && st.stage2_inspect.device_id !== id) {
    const i = st.stage2_inspect;
    st.stage2_inspect = { ...i, ready_for_stage2: false, errors: [...(i.errors || []), mismatchMsg(i.device_id)] };
  }
  if (!st.sysupgrade || !st.stage2_inspect?.ready_for_stage2) gates.stage2_flash_ready = false;
  // An installation in progress belongs to the router, even if the user
  // replaces the image or its download fails.
  const run = st.stage2_result;
  if (run && !run.flash_initiated && !run.flash_unconfirmed && !run.cleanup_unconfirmed &&
      (!st.sysupgrade || run.image_md5 !== st.sysupgrade.md5)) {
    st.stage2_result = null;
  }
  return st;
}

// Status of every partition for the flash map: verified, active, failed or pending.
export function partitionStates(specs, st) {
  const map = st.backup?.partitions || st.backup_relay?.partitions || {};
  const prog = st.backup_progress || null;
  return specs.map((spec, i) => {
    const rec = map[spec.partition] || null;
    let status = rec?.verified ? "verified" : "pending";
    if (prog && status !== "verified") {
      const pos = i + 1;
      if (prog.partition === spec.partition) {
        if (prog.phase === "failed") status = "failed";
        else if (prog.phase === "verified" || prog.phase === "skipped") status = st.busy ? "verified" : status;
        else if (st.busy) status = "active";
      } else if (st.busy && pos < prog.index) {
        status = "verified";
      }
    }
    return { spec, rec, status };
  });
}

export function deriveView(st, deviceId, specs = []) {
  const g = st.gates || {};
  const run = st.stage2_result || null;
  const post = st.post_install || null;
  const exec = st.stage1_execute || null;

  const verifiedBoot = Boolean(
    (run?.flash_initiated || run?.flash_unconfirmed) && post?.all_healthy &&
    run.device_id && run.device_id === post.device_id &&
    run.openwrt_release && run.openwrt_release === post.openwrt_release
  );
  const pendingInstall = !verifiedBoot && Boolean(run?.flash_unconfirmed || run?.cleanup_unconfirmed);
  const bootNeedsCheck = Boolean(run?.flash_initiated && post?.is_permanent && !verifiedBoot);
  const installStarted = Boolean(run?.flash_initiated && !bootNeedsCheck);
  const postWarnings = Boolean(post?.all_healthy && post.warnings?.length > 0);

  const criticalHold = Boolean(g.critical_rollback_hold);
  const criticalUBI = exec?.status === "critical_ubi_state";
  const lebs = Number(exec?.original_kernel_lebs || 0);
  const rollbackLEBs = Number.isInteger(lebs) && lebs > 0 ? lebs : 0;
  const s1RolledBack = exec?.status === "rollback_verified_ok";
  const rebootReady = Boolean(g.stage1_complete && g.stage1_reboot_ready && !criticalHold && !st.busy);
  const changesBlocked = Boolean(
    st.busy || (post && !post.all_healthy) || ((run?.flash_initiated || pendingInstall) && !verifiedBoot)
  );

  const parts = partitionStates(specs, st);
  const backupTotal = specs.length || 20;
  const mapCount = Object.values(st.backup?.partitions || st.backup_relay?.partitions || {}).filter((p) => p.verified).length;
  const backupCount = Math.max(mapCount, parts.filter((p) => p.status === "verified").length);

  const relayWaiting = Boolean(st.stage1_relay && !st.stage1_relay.done && !st.stage1_relay.started);
  const takeover = Boolean(st.busy && ROUTER_TASKS.includes(st.router_task) && !relayWaiting);

  const steps = {};
  steps[1] = g.images_ready
    ? { tone: "done", key: "status.done" }
    : st.initramfs || st.sysupgrade
    ? { tone: "partial", key: "status.oneOfTwo" }
    : { tone: "open", key: "status.open" };
  steps[2] = g.backup_ready
    ? { tone: "done", key: "status.backupDone" }
    : backupCount > 0
    ? { tone: "partial", key: "status.backupCount", vars: { n: backupCount, total: backupTotal } }
    : { tone: "open", key: "status.open" };
  steps[3] = criticalHold
    ? { tone: "danger", key: criticalUBI ? "status.criticalHold" : "status.rollbackFailed" }
    : g.stage1_complete
    ? { tone: "done", key: "status.stage1Done" }
    : s1RolledBack
    ? { tone: "warn", key: "status.rolledBack" }
    : g.stage1_execute_ready
    ? { tone: "partial", key: "status.preflightOK" }
    : g.stage1_preflight_ready
    ? { tone: "open", key: "status.readyToCheck" }
    : { tone: "locked", key: !g.images_ready && !g.backup_ready ? "status.needImagesAndBackup" : !g.backup_ready ? "status.needBackup" : "status.needImages" };
  steps[4] = verifiedBoot
    ? { tone: "done", key: "status.bootVerified" }
    : bootNeedsCheck
    ? { tone: "warn", key: "status.checkNeeded" }
    : pendingInstall
    ? { tone: "warn", key: "status.unconfirmed" }
    : installStarted
    ? { tone: "done", key: "status.running" }
    : st.stage2_inspect?.ready_for_stage2
    ? { tone: "partial", key: "status.connected" }
    : !g.stage1_complete && !st.stage2_inspect && !run
    ? { tone: "locked", key: "status.afterReboot" }
    : { tone: "open", key: "status.open" };
  steps[5] = post?.first_boot_pending
    ? { tone: "warn", key: "status.pending" }
    : postWarnings
    ? { tone: "warn", key: "status.withWarnings" }
    : post?.all_healthy
    ? { tone: "done", key: "status.allHealthy" }
    : post
    ? { tone: "warn", key: "status.checkNeeded" }
    : !run
    ? { tone: "locked", key: "status.afterInstall" }
    : { tone: "open", key: "status.open" };

  const hasProgress = Boolean(
    st.initramfs || st.sysupgrade || st.backup || st.stage1_preflight || exec ||
    st.stage2_inspect || run || post
  );

  let recommendedStep = 1;
  if (criticalHold || g.stage1_reboot_ready) recommendedStep = 3;
  else if (post || bootNeedsCheck || verifiedBoot) recommendedStep = 5;
  else if (run || st.stage2_inspect || g.stage1_complete) recommendedStep = 4;
  else if (st.stage1_preflight || exec || (g.images_ready && g.backup_ready)) recommendedStep = 3;
  else if (g.images_ready) recommendedStep = 2;

  return {
    g, run, post, exec, verifiedBoot, pendingInstall, bootNeedsCheck, installStarted, postWarnings,
    criticalHold, criticalUBI, rollbackLEBs, s1RolledBack, rebootReady, changesBlocked,
    parts, backupCount, backupTotal, takeover, relayWaiting, steps, hasProgress, recommendedStep,
  };
}

// The first reason an action is locked, as an i18n key, or null when it may run.
export function blockReason(action, st, view, { confirmed = false, deviceId = "" } = {}) {
  const g = view.g;
  switch (action) {
    case "s1Preflight":
      if (view.criticalHold) return "why.critical";
      if (!st.initramfs) return "why.needImages";
      if (!g.backup_ready) return "why.needBackup";
      if (!g.stage1_preflight_ready) return "why.modelMismatch";
      return st.busy ? "why.busy" : null;
    case "s1Execute":
      if (view.criticalHold) return "why.critical";
      if (!g.images_ready) return "why.needImages";
      if (!g.backup_ready) return "why.needBackup";
      if (!g.stage1_execute_ready) return "why.needPreflight";
      if (st.busy) return "why.busy";
      return confirmed ? null : "why.confirm";
    case "s2Flash":
      if (!st.sysupgrade) return "why.needSysupgrade";
      if (!g.stage2_flash_ready) return "why.needInspect";
      if (st.busy) return "why.busy";
      return confirmed ? null : "why.confirm";
    case "irq":
      if (deviceId === "mf286d") return "why.mf286d";
      return view.changesBlocked ? (st.busy ? "why.busy" : "why.verifyFirst") : null;
    case "watchcat":
      return view.changesBlocked ? (st.busy ? "why.busy" : "why.verifyFirst") : null;
    default:
      return null;
  }
}

// ---------- guided run ----------
// The run view walks these tasks in order. A task is done when the backend
// state proves it; the autopilot only ever starts read-only or restart actions.
// Both writes happen exclusively on an explicit click with a ticked checkbox.
export const RUN_TASKS = [
  { id: "images", step: 0 },
  { id: "backup", step: 1 },
  { id: "check", step: 1 },
  { id: "write1", step: 2, you: "confirm" },
  { id: "restart", step: 2 },
  { id: "cable", step: 3, you: "cable" },
  { id: "write2", step: 3, you: "confirm" },
  { id: "verify", step: 4 },
];

export function taskDone(id, st, view, ctx = {}) {
  const g = view.g;
  const run = view.run;
  const inStage2 = Boolean(st.stage2_inspect?.ready_for_stage2 || run);
  switch (id) {
    case "images": return Boolean(run || (g.images_ready && !ctx.freshImages));
    case "backup": return Boolean(g.backup_ready || g.stage1_complete || inStage2);
    case "check": return Boolean(g.stage1_execute_ready || g.stage1_complete || inStage2);
    case "write1": return Boolean(g.stage1_complete || inStage2);
    case "restart": return Boolean((g.stage1_complete && !g.stage1_reboot_ready) || inStage2);
    case "cable": return inStage2;
    case "write2": return Boolean(run?.flash_initiated || run?.flash_unconfirmed);
    case "verify": return Boolean(view.verifiedBoot);
    default: return false;
  }
}

export function currentTask(st, view, ctx = {}) {
  return RUN_TASKS.find((task) => !taskDone(task.id, st, view, ctx)) || null;
}

// What the autopilot should do next. ctx: { method, wifi, attempted:Set, reachable,
// freshImages } where freshImages asks for new images built from the current setup.
// Returns { kind, task, key? } with kind one of: done, busy, stop, pause, poll,
// relay, call, stuck. "call" keys map to API requests in the controller.
export function nextAction(st, view, ctx) {
  if (view.criticalHold) return { kind: "stop", task: "write1", key: "critical" };
  const task = currentTask(st, view, ctx);
  if (!task) return { kind: "done", task: null };
  const id = task.id;
  if (st.busy) return { kind: "busy", task: id };
  const g = view.g;
  const call = (key) => (ctx.attempted.has(key) ? { kind: "stuck", task: id, key } : { kind: "call", task: id, key });
  const relay = ctx.method === "relay";
  switch (id) {
    case "images":
      if (!st.initramfs || (ctx.freshImages && !ctx.attempted.has("initramfs"))) return call("initramfs");
      return call(ctx.wifi ? "asu" : "sysupgrade");
    case "backup":
      if (relay && st.backup_relay) return { kind: "relay", task: id, key: "backupRelay" };
      return call(ctx.method === "ssh" ? "backupSSH" : relay ? "backupRelay" : "backup");
    case "check":
      if (relay && st.stage1_relay && !st.stage1_relay.done) return { kind: "relay", task: id, key: "preflightRelay" };
      if (st.stage1_preflight && !g.stage1_preflight_ready) return { kind: "stop", task: id, key: "preflight" };
      return call("preflight");
    case "write1":
      if (relay && st.stage1_relay && !st.stage1_relay.done) return { kind: "relay", task: id, key: "executeRelay" };
      return g.stage1_execute_ready ? { kind: "pause", task: id } : { kind: "stop", task: id, key: "preflight" };
    case "restart":
      return view.rebootReady ? call("reboot") : { kind: "stop", task: id, key: "reboot" };
    case "cable":
      if (st.stage2_inspect && !st.stage2_inspect.ready_for_stage2 && ctx.attempted.has("inspect")) return { kind: "stop", task: id, key: "inspect" };
      return ctx.reachable ? call("inspect") : { kind: "poll", task: id };
    case "write2":
      return g.stage2_flash_ready ? { kind: "pause", task: id } : { kind: "stop", task: id, key: "inspect" };
    case "verify":
      if (!ctx.attempted.has("wait") && !st.post_install) return call("wait");
      return call("verify");
    default:
      return { kind: "stop", task: id };
  }
}

// Detected router: the flash layout decides the model; the firmware decides
// whether it is tested. Returns { state, deviceId } with state one of
// none, noaccess (the check failed), tested, untested, unsupported, unknown
// (layout not readable).
export function routerVerdict(st) {
  const root = st.stock_root;
  const layout = st.router_layout;
  if (!root) return { state: st.router_access?.failed ? "noaccess" : "none", deviceId: "" };
  if (layout?.checked && !layout.match) return { state: "unsupported", deviceId: "" };
  const deviceId = (layout?.match && layout.device_id) || root.device_id || "";
  if (!layout?.checked && !root.verified_firmware) return { state: "unknown", deviceId };
  return { state: root.verified_firmware ? "tested" : "untested", deviceId };
}
