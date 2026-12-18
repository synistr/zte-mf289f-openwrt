// HTML builders for result cards. Pure functions of (t, data) so they can be
// tested without a browser. Every value from the backend goes through esc().
import { esc, fmtBytes, fmtSize, ICON } from "./dom.mjs";

const TONE_ICON = { ok: ICON.check, warn: ICON.warn, bad: ICON.x, info: ICON.info, neutral: ICON.dot };
const yesNo = (t, v) => (v ? t("common.yes") : t("common.no"));
const baseName = (p) => String(p || "").split(/[\\/]/).pop();

export function checks(rows) {
  const items = rows.filter(Boolean).map(
    ([tone, html]) => `<li class="check check-${tone}">${TONE_ICON[tone] || ICON.dot}<span>${html}</span></li>`
  );
  return items.length ? `<ul class="checks">${items.join("")}</ul>` : "";
}

export function kv(rows) {
  return `<dl class="kv">${rows
    .filter(Boolean)
    .map(([k, v]) => `<dt>${esc(k)}</dt><dd>${v}</dd>`)
    .join("")}</dl>`;
}

export function disclosure(summary, inner, extra = "") {
  return `<details class="disclosure disclosure-sm${extra}"><summary>${ICON.chevron}<span>${esc(summary)}</span></summary><div class="disclosure-body">${inner}</div></details>`;
}

export function result(tone, title, meta, body) {
  const icon = tone === "ok" ? ICON.check : tone === "bad" ? ICON.x : tone === "warn" ? ICON.warn : ICON.info;
  return `<div class="result result-${tone}"><div class="result-head"><span class="result-icon">${icon}</span><strong>${esc(title)}</strong>${
    meta ? `<span class="result-meta">${esc(meta)}</span>` : ""
  }</div>${body}</div>`;
}

const warnRows = (list) => (list || []).map((w) => ["warn", esc(w)]);
const errRows = (list) => (list || []).map((e) => ["bad", esc(e)]);

export function initramfs(t, r, modelName) {
  const fit = r.fit || {};
  return result("ok", t("res.verified"), `${baseName(r.path)} · ${fmtBytes(r.size)}`,
    checks([
      ["ok", esc(t("res.builtFor", { model: modelName(r.device_id || "mf289f") }))],
      r.openwrt_release && ["ok", esc(t("res.openwrt", { v: r.openwrt_release }))],
      fit.default_config && ["ok", esc(t("res.bootConfig", { cfg: fit.default_config }))],
      fit.has_ramdisk ? ["bad", esc(t("res.ramdisk"))] : ["ok", esc(t("res.noRamdisk"))],
      r.needed_lebs && ["neutral", esc(t("res.lebs", { n: r.needed_lebs }))],
      ...warnRows(r.warnings),
    ]) +
    disclosure(t("common.techDetails"), kv([
      [t("rep.file"), esc(r.path)],
      [t("rep.size"), esc(`${fmtBytes(r.size)}, ${r.needed_lebs ?? "?"} UBI LEBs`)],
      [t("rep.kernel"), esc(fit.kernel_description || "OpenWrt Linux")],
      [t("rep.fitConfig"), esc(fit.default_config)],
      [t("rep.loadEntry"), esc(`${(fit.kernel_loads || []).join(", ")} / ${(fit.kernel_entries || []).join(", ")}`)],
      [t("rep.fitHashes"), esc((fit.hash_algos || []).join(", "))],
      ["MD5", `<code>${esc(r.md5)}</code>`],
      ["SHA-256", `<code>${esc(r.sha256)}</code>`],
    ]))
  );
}

export function sysupgrade(t, r, modelName) {
  const fit = r.fit || {};
  const mib = Number(r.headroom_bytes || 0) / 1048576;
  return result("ok", t("res.verified"), `${baseName(r.path)} · ${fmtBytes(r.size)}`,
    checks([
      ["ok", esc(t("res.builtFor", { model: r.board || modelName(r.device_id || "mf289f") }))],
      r.openwrt_release && ["ok", esc(t("res.openwrt", { v: r.openwrt_release }))],
      [mib >= 10 ? "ok" : "warn", esc(t("res.headroom", { mib: mib.toFixed(1) }))],
      r.rootfs_package_count > 0 && ["ok", esc(t("res.packages", { n: r.rootfs_package_count }))],
      ...warnRows(r.warnings),
    ]) +
    disclosure(t("common.techDetails"), kv([
      [t("rep.file"), esc(r.path)],
      [t("rep.board"), esc(r.board)],
      [t("rep.size"), esc(fmtBytes(r.size))],
      [t("rep.kernelRoot"), esc(`${fmtBytes(r.kernel_size)} / ${fmtBytes(r.root_size)}`)],
      [t("rep.kernel"), esc(fit.kernel_description || "OpenWrt Linux")],
      [t("rep.fitConfig"), esc(`${fit.default_config || ""}, ${(fit.kernel_loads || []).join(", ")}`)],
      [t("rep.fitHashes"), esc((fit.hash_algos || []).join(", "))],
      ["MD5", `<code>${esc(r.md5)}</code>`],
      ["SHA-256", `<code>${esc(r.sha256)}</code>`],
    ]))
  );
}

export function defaultsBox(t, res, fallbackVersion) {
  const ver = res.version || fallbackVersion || "25.12.6";
  const isAppend = res.packages_mode ? res.packages_mode === "append" : !ver.startsWith("24.10.");
  return `<div class="result result-info">
    <p>${esc(t("p1.render.open"))} <a href="${esc(res.firmware_selector_url)}" target="_blank" rel="noopener">OpenWrt ${esc(ver)} Firmware Selector ${ICON.external}</a></p>
    <p class="label-strong">${esc(isAppend ? t("p1.render.append") : t("p1.render.replace"))}</p>
    <pre class="code">${esc(res.packages)}</pre>
    <p class="label-strong">${esc(t("p1.render.script"))}</p>
    <pre class="code">${esc(res.script)}</pre>
  </div>`;
}

export function stockRoot(t, r, activeDeviceID) {
  const conflict = Boolean(r.device_id && r.device_id !== activeDeviceID);
  const untested = r.verified_firmware === false;
  const nordicB14 = (r.firmware || "").trim() === "Nordic_MF286D_B14";
  const fw = r.firmware || t("common.unknown");
  const title = conflict ? t("status.modelMismatch", { model: r.device_id }) : untested ? t("status.connectedUntested") : t("status.connected");
  return result(conflict || untested ? "warn" : "ok", title, "",
    checks([
      [untested ? "warn" : "ok", esc(t(untested ? "probe.untested" : "probe.firmware", { fw }))],
      r.root ? ["ok", `${esc(t("probe.root"))} <span class="muted">${esc(r.identity || "")}</span>`] : ["bad", esc(t("probe.noRoot"))],
      ["neutral", esc(t("probe.via", { transport: r.transport || "?", ip: r.router_ip || "?" }))],
      untested && ["warn", esc(t("rep.untestedFirmwareWarn"))],
      nordicB14 && ["warn", `<strong>${esc(t("rep.modemNote"))}:</strong> ${t("rep.nordicB14Note")}`],
    ])
  );
}

export function audit(t, a, profile, fallbackMTD) {
  const artMTD = profile?.art_mtd ?? profile?.ARTMTD ?? "?";
  const rootfsMTD = a.rootfs_mtd ?? profile?.rootfs_mtd ?? fallbackMTD ?? "?";
  const hasUBI = a.rootfs_has_ubi ?? a.mtd17_has_ubi;
  const rawFIT = a.rootfs_has_raw_fit ?? a.mtd17_has_raw_fit;
  return result(a.art_valid && hasUBI ? "ok" : "warn", t("audit.title"), "",
    checks([
      [a.is_uboot_2012_07 ? "ok" : "warn", esc(t(a.is_uboot_2012_07 ? "audit.uboot" : "audit.ubootOther"))],
      [a.art_valid ? "ok" : "bad", esc(t(a.art_valid ? "audit.art" : "audit.artBad", { mtd: artMTD }))],
      [hasUBI ? "ok" : "bad", esc(t(hasUBI ? "audit.ubi" : "audit.ubiBad", { mtd: rootfsMTD }))],
      a.hardware_variant && ["neutral", esc(t("audit.variant", { v: a.hardware_variant }))],
      ...warnRows(a.warnings),
    ]) +
    disclosure(t("common.techDetails"), kv([
      [t("rep.ubootBanner"), esc(a.uboot_banner || t("common.unknown"))],
      [t("rep.ubootFlags"), esc(`2012.07: ${yesNo(t, a.is_uboot_2012_07)}, VDFDE_CPE: ${yesNo(t, a.is_vodafone_de)}, bootipq: ${yesNo(t, a.has_bootipq)}`)],
      [`mtd${rootfsMTD} rootfs`, esc(`UBI: ${yesNo(t, hasUBI)}, raw d00dfeed: ${yesNo(t, rawFIT)}`)],
    ]))
  );
}

const shortName = (name) => String(name || "").replace(/^0:/, "");
const STATUS_KEY = { pending: "p2.map.pending", active: "p2.map.active", verified: "p2.map.verified", failed: "p2.map.failed" };

export function flashMap(t, parts) {
  const groups = [
    [t("p2.map.nor"), parts.filter((p) => !p.spec.is_nand)],
    [t("p2.map.nand"), parts.filter((p) => p.spec.is_nand)],
  ].filter(([, list]) => list.length);
  const rows = groups.map(([label, list]) => {
    const total = list.reduce((sum, p) => sum + (p.spec.expected_size || 0), 0) || 1;
    const segs = list.map(({ spec, status }) => {
      const share = (spec.expected_size || 0) / total;
      const tip = `${spec.partition} · ${spec.expected_name} · ${fmtSize(spec.expected_size)} · ${t(STATUS_KEY[status])}`;
      return `<div class="fseg fseg-${status}${spec.critical ? " fseg-critical" : ""}" style="flex-grow:${(Math.max(share, 0.04) * 100).toFixed(2)}" title="${esc(tip)}" role="img" aria-label="${esc(tip)}">${
        share >= 0.09 ? `<span class="fseg-label">${esc(shortName(spec.expected_name))}</span>` : ""
      }</div>`;
    });
    return `<div class="fmap-row"><div class="fmap-label"><span>${esc(label)}</span><span class="muted">${esc(fmtSize(total))}</span></div><div class="fmap-bar">${segs.join("")}</div></div>`;
  });
  const legend = ["verified", "active", "failed", "pending"]
    .map((s) => `<span class="legend-item"><span class="swatch fseg-${s}"></span>${esc(t(STATUS_KEY[s]))}</span>`)
    .join("") + `<span class="legend-item"><span class="swatch swatch-critical"></span>${esc(t("p2.map.critical"))}</span>`;
  return `<div class="fmap">${rows.join("")}</div><div class="fmap-legend">${legend}</div>`;
}

export function partitionTable(t, parts) {
  const rows = parts.map(({ spec, rec, status }) => {
    const icon = status === "verified" ? ICON.check : status === "failed" ? ICON.x : status === "active" ? ICON.dot : ICON.circle;
    return `<tr class="pt-${status}"><td><code>${esc(spec.partition)}</code> ${esc(spec.expected_name)}${
      spec.critical ? ` <span class="tag tag-critical">${ICON.shield}</span>` : ""
    }</td><td>${esc(fmtSize(spec.expected_size))}</td><td class="pt-status">${icon}<span>${esc(t(STATUS_KEY[status]))}</span>${
      rec?.md5 ? ` <code class="muted">${esc(rec.md5.slice(0, 12))}…</code>` : ""
    }</td></tr>`;
  });
  return `<table class="ptable"><thead><tr><th>${esc(t("p2.map.colPart"))}</th><th>${esc(t("p2.map.colSize"))}</th><th>${esc(t("p2.map.colStatus"))}</th></tr></thead><tbody>${rows.join("")}</tbody></table>`;
}

export function stage1(t, res, title) {
  const ok = res.status === "preflight_ok" || res.status === "stage1_verified_ok";
  const tone = ok ? (res.warnings?.length ? "warn" : "ok") : res.status === "rollback_verified_ok" ? "warn" : "bad";
  let guidance = "";
  if (res.status === "rollback_verified_ok") {
    guidance = `<div class="guidance"><div class="guidance-title">${esc(t("rep.rollbackOkTitle"))}</div>${t("rep.rollbackOkSteps")}</div>`;
  } else if (res.status === "critical_rollback_failed") {
    guidance = `<div class="guidance guidance-bad"><div class="guidance-title">${esc(t("rep.rollbackFailTitle"))}</div><p>${t("rep.rollbackFailSteps")}</p></div>`;
  } else if (res.status === "critical_ubi_state") {
    guidance = `<div class="guidance guidance-bad"><div class="guidance-title">${esc(t("rep.ubiCriticalTitle"))}</div><p>${t("rep.ubiCriticalSteps")}</p></div>`;
  }
  const statusText = res.status === "stage1_verified_ok" ? t("status.stage1Done") : res.summary;
  return result(tone, title, t("rep.exit", { code: res.exit_code ?? "?" }),
    checks([
      [tone === "bad" ? "bad" : tone === "warn" ? "warn" : "ok", esc(statusText)],
      ...warnRows(res.warnings),
    ]) +
    guidance +
    disclosure(t("common.techDetails"), kv([
      res.stock_fit_magic && [t("rep.stockMagic"), esc(`${res.stock_fit_magic}, ${t("rep.stockFitFormat")}`)],
      res.stock_backup_md5 && [t("rep.ramBackupMd5"), `<code>${esc(res.stock_backup_md5)}</code>`],
      res.verified_md5 && [t("rep.readbackMd5"), `<code>${esc(res.verified_md5)}</code>`],
      res.preflight_line && ["PREFLIGHT_OK", `<code>${esc(res.preflight_line)}</code>`],
      res.verified_line && ["STAGE1_VERIFIED_OK", `<code>${esc(res.verified_line)}</code>`],
    ]) + (res.raw_output ? `<p class="label-strong">${esc(t("rep.routerOutput"))}</p><pre class="code code-scroll">${esc(res.raw_output)}</pre>` : ""))
  );
}

export function inspect(t, i, modemUSB) {
  const tone = i.ready_for_stage2 ? (i.warnings?.length ? "warn" : "ok") : i.errors?.length ? "bad" : "warn";
  const radios = (i.radios || []).join(", ");
  const vols = (i.volumes || []).map((v) => `${v.device}=${v.name} ${v.reserved_ebs} LEBs`).join(", ");
  return result(tone, i.ready_for_stage2 ? t("status.ready") : t("status.checkNeeded"), `OpenWrt ${i.openwrt_release || "?"}`,
    checks([
      i.is_initramfs ? ["ok", esc(t("insp.initramfs"))] : i.has_overlay ? ["warn", esc(t("insp.permanent"))] : ["bad", esc(t("insp.unknownMode"))],
      i.mtd_valid ? ["ok", esc(t("insp.mtd"))] : ["bad", esc(i.mtd_error || t("rep.errors"))],
      [Number(i.bad_pebs) > 0 ? "warn" : "ok", esc(t("insp.ubi", { free: i.avail_lebs ?? "?", bad: i.bad_pebs ?? "?" }))],
      radios ? ["ok", esc(t("insp.radios", { list: radios }))] : ["warn", esc(t("insp.noRadios"))],
      i.has_modem_wdm && i.modem_usb_match ? ["ok", esc(t("insp.modem", { usb: modemUSB || "?" }))] : ["warn", esc(t("insp.noModem"))],
      ["neutral", esc(t("insp.tmp", { kib: i.tmp_free_kib ?? "?" }))],
      ...errRows(i.errors),
      ...warnRows(i.warnings),
    ]) +
    disclosure(t("common.techDetails"), kv([
      ["OpenWrt", esc(`${i.openwrt_release || "?"} ${i.openwrt_revision || ""}`)],
      [t("rep.uname"), esc(i.uname)],
      ["UBI0", esc(`mtd${i.ubi0_mtd_num ?? "?"}, Bad PEBs: ${i.bad_pebs ?? "?"}, LEBs: ${i.avail_lebs ?? "?"}`)],
      [t("rep.volumes"), esc(vols || "-")],
    ]))
  );
}

export function flashResult(t, r, view) {
  const status = view.verifiedBoot ? t("rep.bootVerified")
    : view.bootNeedsCheck ? t("rep.bootReview")
    : view.pendingInstall ? t(r.cleanup_unconfirmed ? "rep.cleanupUnconfirmed" : "rep.unconfirmed")
    : r.message || (r.flash_initiated ? t("rep.started") : t("rep.aborted"));
  const tone = view.verifiedBoot ? "ok" : view.pendingInstall || view.bootNeedsCheck ? "warn" : view.installStarted ? "info" : "bad";
  const title = view.verifiedBoot ? t("status.bootVerified")
    : view.pendingInstall ? t("status.unconfirmed")
    : view.bootNeedsCheck ? t("status.checkNeeded")
    : r.flash_initiated ? t("status.stage2Started") : t("rep.aborted");
  return result(tone, title, r.openwrt_release ? `OpenWrt ${r.openwrt_release}` : "",
    checks([[tone === "bad" ? "bad" : tone === "ok" ? "ok" : tone === "info" ? "info" : "warn", esc(status)]]) +
    disclosure(t("common.techDetails"), kv([
      r.openwrt_release && ["OpenWrt", esc(r.openwrt_release)],
      [t("rep.imageMd5"), `<code>${esc(r.image_md5)}</code>`],
      [t("rep.ubiRootfsRemoved"), esc(r.cleanup_unconfirmed ? t("status.unconfirmed") : yesNo(t, r.removed_stock_ubi_rootfs))],
      (r.sysupgrade_test_attempted || r.sysupgrade_test_passed) && [t("rep.freeLebs"), esc(String(r.avail_lebs_after_rm))],
      ["sysupgrade -T -n", esc(r.sysupgrade_test_passed ? t("rep.passed") : r.sysupgrade_test_attempted ? t("rep.failed") : t("rep.notRun"))],
    ]))
  );
}

export function postInstallTitle(t, p, view) {
  return p.first_boot_pending ? t("status.pending")
    : view.postWarnings ? t("status.withWarnings")
    : p.all_healthy ? t("status.allHealthy")
    : t("status.checkNeeded");
}

export function postInstall(t, p, view, deviceId) {
  const tone = p.all_healthy && !p.warnings?.length ? "ok" : p.all_healthy || p.first_boot_pending ? "warn" : "bad";
  const radios = (p.radios || []).map((r) =>
    r.up
      ? ["ok", esc(t("post.radio", { name: r.name, band: r.band || "?", channel: r.channel || "?", ssid: (r.ssids || []).join("/") || "-" }))]
      : ["warn", esc(t("post.radioDown", { name: r.name }))]
  );
  const vols = (p.volumes || []).map((v) => `${v.device}=${v.name} ${v.reserved_ebs} LEBs`).join(", ");
  return result(tone, postInstallTitle(t, p, view), "",
    checks([
      ["ok", esc(t("post.openwrt", { v: `${p.openwrt_release || "?"} ${p.openwrt_revision || ""}`.trim() }))],
      [p.is_permanent ? "ok" : "bad", esc(t(p.is_permanent ? "post.overlay" : "post.noOverlay"))],
      [p.ubi_layout_ok ? "ok" : "bad", esc(t(p.ubi_layout_ok ? "post.ubi" : "post.ubiBad", { bad: p.bad_pebs ?? "?" }))],
      (p.device_id || deviceId) !== "mf286d" && [p.multicore_tuning_active ? "ok" : "warn", esc(t(p.multicore_tuning_active ? "post.multicore" : "post.noMulticore"))],
      ...radios,
      [p.has_modem_wdm ? "ok" : "warn", esc(t(p.has_modem_wdm ? "post.modem" : "post.noModem"))],
      p.dmesg_crashes?.length ? ["warn", esc(t("post.crashes", { n: p.dmesg_crashes.length }))] : ["ok", esc(t("post.noCrashes"))],
      ...errRows(p.errors),
      ...warnRows(p.warnings),
    ]) +
    disclosure(t("common.techDetails"), kv([
      [t("rep.uname"), esc(p.uname)],
      ["/overlay", esc(p.overlay_summary || "-")],
      [t("rep.volumes"), esc(vols || "-")],
    ]))
  );
}

export function needs(t, title, items) {
  return `<div class="needs"><div class="needs-title">${ICON.lock}<span>${esc(title)}</span></div><ul>${items
    .map(({ ok, label, step }) =>
      `<li class="check check-${ok ? "ok" : "todo"}">${ok ? ICON.check : ICON.circle}<span>${esc(label)}</span>${
        !ok && step ? `<button type="button" class="link-btn" data-goto="${step}">${esc(t("common.goToStep", { n: step }))} ${ICON.arrow}</button>` : ""
      }</li>`)
    .join("")}</ul></div>`;
}

export function logLine(e) {
  return `<div class="log-line log-${esc(e.level)}"><span class="log-ts">${esc(e.time)}</span><span class="log-step">${esc(e.step)}</span><span class="log-msg">${esc(e.message)}</span></div>`;
}
