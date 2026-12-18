// Browser entry point.
import { createApp } from "./app.mjs";

createApp({
  document,
  window,
  localStorage: (() => { try { return window.localStorage; } catch { return null; } })(),
  navigator,
  fetch: window.fetch.bind(window),
  EventSource: window.EventSource,
  FormData: window.FormData,
  setTimeout: window.setTimeout.bind(window),
  clearTimeout: window.clearTimeout.bind(window),
  setInterval: window.setInterval.bind(window),
  clearInterval: window.clearInterval.bind(window),
  confirm: window.confirm.bind(window),
});
