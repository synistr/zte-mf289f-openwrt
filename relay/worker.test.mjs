// Tests for the report relay with a fake GitHub API.
import assert from "node:assert/strict";
import { test } from "node:test";
import worker, { validate } from "./worker.js";

const good = { kind: "works", device_id: "mf286d", model: "ZTE MF286D", firmware: "BD_MF286DV1.0.0B21", openwrt_release: "25.12.6", tool_version: "1.1.1", warnings: 0, firmware_tested: false, multicore_tuning: false };
const env = { REPO: "o/r", GITHUB_TOKEN: "t" };
const post = (body) => worker.fetch(new Request("https://relay.test/report", { method: "POST", body: JSON.stringify(body) }), env);

function fakeGitHub(existing = [], { closeFails = false } = {}) {
  const calls = [];
  globalThis.fetch = async (url, init = {}) => {
    calls.push([init.method || "GET", url.replace("https://api.github.com", ""), init.body ? JSON.parse(init.body) : null]);
    const path = url.replace("https://api.github.com", "");
    const ok = (data) => new Response(JSON.stringify(data), { status: 200 });
    if (path.startsWith("/repos/o/r/issues?")) return ok(existing);
    if (path === "/repos/o/r/issues") return ok({ number: 9, html_url: "https://github.com/o/r/issues/9" });
    if (path.endsWith("/comments")) return ok({ html_url: `https://github.com${path.replace("/repos", "")}#c1` });
    if (init.method === "PATCH" && /^\/repos\/o\/r\/issues\/\d+$/.test(path)) return closeFails ? new Response("{}", { status: 403 }) : ok({});
    return new Response("{}", { status: 404 });
  };
  return calls;
}

test("the first report opens an issue, later ones only comment", async () => {
  let calls = fakeGitHub();
  let res = await post(good);
  assert.equal(res.status, 200);
  assert.match((await res.json()).issue_url, /issues\/9\/comments#c1|issues\/9/);
  const created = calls.find(([m, p]) => m === "POST" && p === "/repos/o/r/issues");
  assert.equal(created[2].title, "[Works]: ZTE MF286D, BD_MF286DV1.0.0B21");
  assert.deepEqual(created[2].labels, ["works"]);
  // A new works issue is closed as completed, after the comment.
  const close = calls.findIndex(([m]) => m === "PATCH");
  assert.equal(calls[close][1], "/repos/o/r/issues/9");
  assert.deepEqual(calls[close][2], { state: "closed", state_reason: "completed" });
  assert.ok(close > calls.findIndex(([m, p]) => m === "POST" && p.endsWith("/comments")));

  calls = fakeGitHub([{ number: 3, title: "[Works]: ZTE MF286D, BD_MF286DV1.0.0B21", html_url: "x" }]);
  res = await post(good);
  assert.equal(res.status, 200);
  assert.equal(calls.filter(([m, p]) => m === "POST" && p === "/repos/o/r/issues").length, 0);
  const comment = calls.find(([m, p]) => m === "POST" && p === "/repos/o/r/issues/3/comments");
  assert.match(comment[2].body, /\| 25\.12\.6 \| 1\.1\.1 \| healthy \| off \|/);
  // An existing issue keeps its state, even if it was reopened by hand.
  assert.equal(calls.filter(([m]) => m === "PATCH").length, 0);
});

test("a works report is kept when closing its new issue fails", async () => {
  const calls = fakeGitHub([], { closeFails: true });
  const res = await post(good);
  assert.equal(res.status, 200);
  assert.ok((await res.json()).issue_url);
  assert.equal(calls.filter(([m]) => m === "PATCH").length, 1);
});

test("anything but a well-formed success report is rejected before GitHub", async () => {
  const calls = fakeGitHub();
  for (const bad of [{ ...good, kind: "crash" }, { ...good, firmware: "x; rm -rf /" }, { ...good, model: "<script>" }, { ...good, openwrt_release: "latest" }, { ...good, warnings: -1 }]) {
    assert.equal((await post(bad)).status, 400, JSON.stringify(bad));
  }
  assert.equal(calls.length, 0);
  assert.equal(validate({ ...good, firmware: "" }).report.firmware, "unknown firmware");
  assert.equal((await worker.fetch(new Request("https://relay.test/other"), env)).status, 404);
});

const seen = {
  kind: "seen", verdict: "unsupported", tool_version: "1.2.0", firmware: "BD_MF287PROV1.0.0B04", closest: "mf289f", differences: 3,
  partitions: [{ mtd: "mtd0", name: "0:SBL1", size: 262144, erasesize: 65536 }, { mtd: "mtd12", name: "cfg-param", size: 2097152, erasesize: 131072 }],
};

test("an unknown router opens one seen issue with its partition table", async () => {
  let calls = fakeGitHub();
  let res = await post(seen);
  assert.equal(res.status, 200);
  const created = calls.find(([m, p]) => m === "POST" && p === "/repos/o/r/issues");
  assert.equal(created[2].title, "[New router]: BD_MF287PROV1.0.0B04");
  assert.deepEqual(created[2].labels, ["seen"]);
  assert.match(created[2].body, /closest: mf289f, 3 differences/);
  assert.match(created[2].body, /\| mtd12 \| cfg-param \| 2 MiB \| 128 KiB \|/);
  assert.equal(calls.filter(([m]) => m === "PATCH").length, 0, "seen issues stay open");

  calls = fakeGitHub([{ number: 5, title: "[New router]: BD_MF287PROV1.0.0B04", html_url: "x" }]);
  res = await post(seen);
  const comment = calls.find(([m, p]) => m === "POST" && p === "/repos/o/r/issues/5/comments");
  assert.match(comment[2].body, /^\| Layout \| ZTE2WRT \| Date \|/);
  assert.match(comment[2].body, /\| `[0-9a-f]{8}` \| 1\.2\.0 \|/);

  calls = fakeGitHub();
  await post({ ...seen, verdict: "untested", device_id: "mf286d", model: "ZTE MF286D", firmware: "BD_MF286DV1.0.0B21" });
  assert.equal(calls.find(([m, p]) => m === "POST" && p === "/repos/o/r/issues")[2].title, "[Untested firmware]: ZTE MF286D, BD_MF286DV1.0.0B21");
});

test("malformed seen reports are rejected before GitHub", async () => {
  const calls = fakeGitHub();
  const part = seen.partitions[0];
  for (const bad of [
    { ...seen, verdict: "maybe" },
    { ...seen, partitions: [] },
    { ...seen, partitions: Array(41).fill(part) },
    { ...seen, partitions: [{ ...part, name: "<img src=x>" }] },
    { ...seen, partitions: [{ ...part, mtd: "sda1" }] },
    { ...seen, partitions: [{ ...part, size: -1 }] },
    { ...seen, closest: "MF289F!" },
    { ...seen, verdict: "untested" },
  ]) {
    assert.equal((await post(bad)).status, 400, JSON.stringify(bad));
  }
  assert.equal(calls.length, 0);
});

test("a router without access opens a no-access issue with a coarse reason only", async () => {
  const cases = [
    ["denied", /gave no root access/],
    ["factory-mode", /factory mode could not be enabled/],
    ["no-chksvr", /chkSvr did not start/],
    ["no-callback", /never called back/],
    ["unreachable", /did not answer/],
    ["other", /check failed/],
  ];
  for (const [reason, wantBody] of cases) {
    const calls = fakeGitHub();
    const noAccess = { kind: "seen", verdict: "noaccess", tool_version: "1.2.4", firmware: "CR_VDFDEMF289FV1.0.0B11", reason };
    const res = await post(noAccess);
    assert.equal(res.status, 200, reason);
    const created = calls.find(([m, p]) => m === "POST" && p === "/repos/o/r/issues");
    assert.equal(created[2].title, "[No access]: CR_VDFDEMF289FV1.0.0B11");
    assert.deepEqual(created[2].labels, ["seen"]);
    assert.match(created[2].body, wantBody);
    const comment = calls.find(([m, p]) => m === "POST" && p.endsWith("/comments"));
    assert.match(comment[2].body, new RegExp(`\\| ${reason} \\| 1\\.2\\.4 \\|`));
    assert.equal(calls.filter(([m]) => m === "PATCH").length, 0, "no-access issues stay open");
  }

  const calls = fakeGitHub();
  const noAccess = { kind: "seen", verdict: "noaccess", tool_version: "1.2.2", firmware: "BD_MF287PROV1.0.0B04", reason: "denied" };
  for (const bad of [{ ...noAccess, reason: "192.168.0.1 refused" }, { ...noAccess, firmware: "" }, { ...noAccess, partitions: [{ mtd: "mtd0" }] }]) {
    assert.equal((await post(bad)).status, 400, JSON.stringify(bad));
  }
  assert.equal(calls.length, 0);
});
