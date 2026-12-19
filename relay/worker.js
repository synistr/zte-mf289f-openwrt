// ZTE2WRT report relay (Cloudflare Worker).
//
// The flasher posts small anonymous JSON reports. This Worker checks them
// strictly and adds each one as a comment to a GitHub issue:
//  - "works": a verified install. One issue per model and stock firmware,
//    labelled "works" and closed as completed when it is opened, as there is
//    nothing to do. Later reports still go into it.
//  - "seen": a router whose firmware is untested or whose flash layout matches
//    no profile, with its partition table, or one ZTE2WRT could not get access
//    to, with a coarse reason. One issue per firmware, labelled "seen". Users
//    still open their own issue to get in touch.
// No IP address or other request data is stored; the rate limiter only keeps a
// short-lived counter.
//
// Setup:
//  1. GitHub: Settings > Developer settings > GitHub Apps > New GitHub App.
//     Name "ZTE2WRT reports", webhook off, repository permission Issues: read
//     and write. Install it on synistr/zte-openwrt-flasher only. Note the App ID
//     and the installation ID (the number at the end of the installation URL).
//     Generate a private key and convert it for WebCrypto:
//       openssl pkcs8 -topk8 -nocrypt -in app.private-key.pem -out app-pkcs8.pem
//  2. Create the labels "works" and "seen" in the repository.
//  3. In this folder: npx wrangler deploy
//       npx wrangler secret put GITHUB_APP_ID
//       npx wrangler secret put GITHUB_INSTALLATION_ID
//       npx wrangler secret put GITHUB_APP_PRIVATE_KEY   (paste app-pkcs8.pem)
//     Instead of the app, a fine-grained token with Issues read/write on the
//     repository also works: npx wrangler secret put GITHUB_TOKEN
//  4. DefaultURL in flasher/internal/report/report.go points at
//     https://zte2wrt-reports.zte2wrt.workers.dev/report. Start the flasher with
//     --report-url to use another relay, or --report-url "" to turn reports off.

const API = "https://api.github.com";

const PATTERNS = {
  device_id: /^[a-z0-9]{2,16}$/,
  model: /^[A-Za-z0-9 .()+_-]{2,48}$/,
  firmware: /^[A-Za-z0-9_.-]{0,64}$/,
  openwrt_release: /^(\d{2}\.\d{2}\.\d{1,2}(-rc\d{1,2})?|SNAPSHOT)$/,
  tool_version: /^[A-Za-z0-9_.+-]{1,24}$/,
  mtd: /^mtd\d{1,2}$/,
  part_name: /^[A-Za-z0-9:_.-]{1,32}$/,
};

const json = (data, status = 200) =>
  new Response(JSON.stringify(data), { status, headers: { "Content-Type": "application/json" } });

const text = (v, re) => typeof v === "string" && re.test(v);
const int = (v, max) => Number.isInteger(v) && v >= 0 && v <= max;

function validateWorks(body) {
  for (const key of ["device_id", "model", "firmware", "openwrt_release", "tool_version"]) {
    if (!text(body[key], PATTERNS[key])) return { error: `invalid ${key}` };
  }
  const warnings = Number(body.warnings);
  if (!int(warnings, 99)) return { error: "invalid warnings" };
  return {
    report: {
      kind: "works", device_id: body.device_id, model: body.model, firmware: body.firmware || "unknown firmware",
      openwrt_release: body.openwrt_release, tool_version: body.tool_version, warnings,
      firmware_tested: body.firmware_tested === true, multicore_tuning: body.multicore_tuning === true,
    },
  };
}

const REASONS = ["unreachable", "factory-mode", "no-chksvr", "no-callback", "denied", "other"];

function validateSeen(body) {
  if (!text(body.tool_version, PATTERNS.tool_version)) return { error: "invalid tool_version" };
  if (!text(body.firmware, PATTERNS.firmware)) return { error: "invalid firmware" };
  if (body.verdict === "noaccess") {
    if (body.firmware.length < 2) return { error: "invalid firmware" };
    if (!REASONS.includes(body.reason)) return { error: "invalid reason" };
    if (body.partitions !== undefined && !(Array.isArray(body.partitions) && body.partitions.length === 0)) return { error: "invalid partitions" };
    return { report: { kind: "seen", verdict: "noaccess", tool_version: body.tool_version, firmware: body.firmware, reason: body.reason } };
  }
  if (body.verdict === "untested") {
    if (!text(body.device_id, PATTERNS.device_id)) return { error: "invalid device_id" };
    if (!text(body.model, PATTERNS.model)) return { error: "invalid model" };
  } else if (body.verdict === "unsupported") {
    if (body.closest !== undefined && body.closest !== "" && !text(body.closest, PATTERNS.device_id)) return { error: "invalid closest" };
    if (!int(body.differences ?? 0, 64)) return { error: "invalid differences" };
  } else {
    return { error: "invalid verdict" };
  }
  const parts = body.partitions;
  if (!Array.isArray(parts) || parts.length < 1 || parts.length > 40) return { error: "invalid partitions" };
  for (const p of parts) {
    if (!p || !text(p.mtd, PATTERNS.mtd) || !text(p.name, PATTERNS.part_name) || !int(p.size, 2 ** 40) || !int(p.erasesize, 2 ** 30)) {
      return { error: "invalid partitions" };
    }
  }
  return {
    report: {
      kind: "seen", verdict: body.verdict, tool_version: body.tool_version, firmware: body.firmware || "unknown firmware",
      device_id: body.verdict === "untested" ? body.device_id : "", model: body.verdict === "untested" ? body.model : "",
      closest: body.verdict === "unsupported" ? body.closest || "" : "", differences: body.verdict === "unsupported" ? body.differences ?? 0 : 0,
      partitions: parts.map((p) => ({ mtd: p.mtd, name: p.name, size: p.size, erasesize: p.erasesize })),
    },
  };
}

// Returns the cleaned report or an error message.
export function validate(body) {
  if (!body || typeof body !== "object") return { error: "unsupported report kind" };
  if (body.kind === "works") return validateWorks(body);
  if (body.kind === "seen") return validateSeen(body);
  return { error: "unsupported report kind" };
}

const b64url = (bytes) => btoa(String.fromCharCode(...bytes)).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");

async function appJWT(env) {
  const der = Uint8Array.from(atob(env.GITHUB_APP_PRIVATE_KEY.replace(/-----[^-]+-----|\s+/g, "")), (c) => c.charCodeAt(0));
  const key = await crypto.subtle.importKey("pkcs8", der, { name: "RSASSA-PKCS1-v1_5", hash: "SHA-256" }, false, ["sign"]);
  const now = Math.floor(Date.now() / 1000);
  const part = (o) => b64url(new TextEncoder().encode(JSON.stringify(o)));
  const data = `${part({ alg: "RS256", typ: "JWT" })}.${part({ iat: now - 60, exp: now + 540, iss: String(env.GITHUB_APP_ID) })}`;
  const sig = await crypto.subtle.sign("RSASSA-PKCS1-v1_5", key, new TextEncoder().encode(data));
  return `${data}.${b64url(new Uint8Array(sig))}`;
}

async function gh(path, token, init = {}) {
  const resp = await fetch(API + path, {
    ...init,
    headers: {
      Accept: "application/vnd.github+json", Authorization: `Bearer ${token}`,
      "User-Agent": "zte2wrt-report-relay", "X-GitHub-Api-Version": "2022-11-28",
      ...(init.body ? { "Content-Type": "application/json" } : {}),
    },
  });
  if (!resp.ok) throw new Error(`GitHub ${init.method || "GET"} ${path.split("?")[0]}: HTTP ${resp.status}`);
  return resp.json();
}

async function githubToken(env) {
  if (env.GITHUB_TOKEN) return env.GITHUB_TOKEN;
  const res = await gh(`/app/installations/${env.GITHUB_INSTALLATION_ID}/access_tokens`, await appJWT(env), { method: "POST" });
  return res.token;
}

const md = (v) => String(v).replace(/[|`*_<>[\]]/g, (c) => `\\${c}`);
const today = () => new Date().toISOString().slice(0, 10);
const mib = (n) => (n >= 1 << 20 ? `${+(n / (1 << 20)).toFixed(2)} MiB` : `${+(n / 1024).toFixed(2)} KiB`);

async function fingerprint(parts) {
  const data = new TextEncoder().encode(parts.map((p) => `${p.mtd}:${p.name}:${p.size}:${p.erasesize}`).join("\n"));
  const hash = new Uint8Array(await crypto.subtle.digest("SHA-256", data));
  return [...hash.slice(0, 4)].map((b) => b.toString(16).padStart(2, "0")).join("");
}

function partitionTable(parts) {
  return [
    "| MTD | Name | Size | Erase size |",
    "|---|---|---|---|",
    ...parts.map((p) => `| ${p.mtd} | ${md(p.name)} | ${mib(p.size)} | ${mib(p.erasesize)} |`),
  ].join("\n");
}

// The issue that collects one kind of report, and the comment for this report.
async function describe(r) {
  if (r.kind === "works") {
    const check = r.warnings ? `healthy, ${r.warnings} notes` : "healthy";
    return {
      label: "works",
      title: `[Works]: ${r.model}, ${r.firmware}`,
      body: [
        `Anonymous success reports for **${md(r.model)}** with stock firmware \`${r.firmware}\`.`,
        "",
        r.firmware_tested
          ? "This firmware is already on the tested list."
          : "This firmware is not on the tested list yet. Each comment below is one verified install reported by ZTE2WRT.",
        "",
        "This issue is closed because there is nothing to do. New reports are still added below.",
      ].join("\n"),
      close: true,
      comment: [
        "| OpenWrt | ZTE2WRT | Final check | 4-core tuning | Date |",
        "|---|---|---|---|---|",
        `| ${r.openwrt_release} | ${md(r.tool_version)} | ${check} | ${r.multicore_tuning ? "on" : "off"} | ${today()} |`,
      ].join("\n"),
    };
  }
  if (r.verdict === "noaccess") {
    const why = {
      unreachable: "the router did not answer",
      "factory-mode": "factory mode could not be enabled through the web API",
      "no-chksvr": "factory mode enabled, but chkSvr did not start",
      "no-callback": "chkSvr answered, but the root command never called back",
      denied: "the router answered but gave no root access",
      other: "the check failed",
    }[r.reason];
    return {
      label: "seen",
      title: `[No access]: ${r.firmware}`,
      body: [
        `ZTE2WRT could not get access to a router with stock firmware \`${r.firmware}\`: ${why}.`,
        "",
        "Each comment below is one router that reported it anonymously. If this is your router, comment here or open an issue, so we can stay in touch.",
      ].join("\n"),
      comment: ["| Reason | ZTE2WRT | Date |", "|---|---|---|", `| ${r.reason} | ${md(r.tool_version)} | ${today()} |`].join("\n"),
    };
  }
  const fp = await fingerprint(r.partitions);
  const table = partitionTable(r.partitions);
  const untested = r.verdict === "untested";
  return {
    label: "seen",
    title: untested ? `[Untested firmware]: ${r.model}, ${r.firmware}` : `[New router]: ${r.firmware}`,
    body: [
      untested
        ? `ZTE2WRT found stock firmware \`${r.firmware}\` on a router whose flash layout matches the **${md(r.model)}** profile. This firmware isn't on the tested list yet.`
        : `ZTE2WRT found stock firmware \`${r.firmware}\` on a router whose flash layout matches no supported profile${r.closest ? ` (closest: ${md(r.closest)}, ${r.differences} differences)` : ""}.`,
      "",
      "Each comment below is one router that reported it anonymously. If this is your router, comment here or open an issue, so we can stay in touch.",
      "",
      `Partition table (layout \`${fp}\`):`,
      "",
      table,
    ].join("\n"),
    comment: [
      "| Layout | ZTE2WRT | Date |",
      "|---|---|---|",
      `| \`${fp}\` | ${md(r.tool_version)} | ${today()} |`,
      "",
      "<details><summary>Partition table</summary>",
      "",
      table,
      "",
      "</details>",
    ].join("\n"),
  };
}

// Finds the issue with this title and label, or opens it. Returns the issue and
// whether it was opened now.
async function issueFor(env, token, d) {
  for (let page = 1; page <= 10; page++) {
    const list = await gh(`/repos/${env.REPO}/issues?labels=${d.label}&state=all&per_page=100&page=${page}`, token);
    const hit = list.find((i) => i.title === d.title);
    if (hit) return [hit, false];
    if (list.length < 100) break;
  }
  const issue = await gh(`/repos/${env.REPO}/issues`, token, { method: "POST", body: JSON.stringify({ title: d.title, labels: [d.label], body: d.body }) });
  return [issue, true];
}

export default {
  async fetch(request, env) {
    const { pathname } = new URL(request.url);
    if (request.method !== "POST" || pathname !== "/report") return json({ error: "not found" }, 404);
    if (env.RATE_LIMITER) {
      const { success } = await env.RATE_LIMITER.limit({ key: request.headers.get("cf-connecting-ip") || "anonymous" });
      if (!success) return json({ error: "too many reports, try again later" }, 429);
    }
    let body;
    try {
      body = await request.json();
    } catch {
      return json({ error: "invalid JSON" }, 400);
    }
    const { report, error } = validate(body);
    if (error) return json({ error }, 400);
    try {
      const token = await githubToken(env);
      const d = await describe(report);
      const [issue, opened] = await issueFor(env, token, d);
      const comment = await gh(`/repos/${env.REPO}/issues/${issue.number}/comments`, token, {
        method: "POST", body: JSON.stringify({ body: d.comment }),
      });
      // Only a new issue is closed, so one reopened by hand stays open. The
      // report is already saved, so a failure here doesn't fail it.
      if (d.close && opened) {
        await gh(`/repos/${env.REPO}/issues/${issue.number}`, token, {
          method: "PATCH", body: JSON.stringify({ state: "closed", state_reason: "completed" }),
        }).catch((err) => console.error(`closing issue ${issue.number}: ${err.message}`));
      }
      return json({ issue_url: comment.html_url || issue.html_url });
    } catch (err) {
      return json({ error: String(err.message || err) }, 502);
    }
  },
};
