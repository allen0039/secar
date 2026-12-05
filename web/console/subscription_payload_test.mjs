// Runs the real subscriptionFormPayload source from app.js with DOM stubs so
// CI verifies the serialized JSON, not just the presence of source strings.
// Invoked by web/console_test.go when Node is available.
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import vm from "node:vm";

const here = dirname(fileURLToPath(import.meta.url));
const source = readFileSync(join(here, "app.js"), "utf8");
const start = source.indexOf("function subscriptionFormPayload()");
if (start < 0) throw new Error("subscriptionFormPayload not found");
let depth = 0;
let end = -1;
for (let index = source.indexOf("{", start); index < source.length; index++) {
  if (source[index] === "{") depth++;
  if (source[index] === "}") {
    depth--;
    if (depth === 0) {
      end = index + 1;
      break;
    }
  }
}
if (end < 0) throw new Error("subscriptionFormPayload braces did not close");
const functionSource = source.slice(start, end);

function bytesFromInput(value) {
  const number = Number(value);
  if (!Number.isFinite(number) || number <= 0) return 0;
  return Math.round(number * 1024 * 1024 * 1024);
}

function run(existing, snapshot, inputs = {}) {
  const baseline = existing ? { ...snapshot } : null;
  if (existing) baseline.name = existing.name;
  const context = {
    state: { editingSubscription: existing },
    q: (selector) => inputs[selector] || { value: "", checked: false },
    subscriptionFormSnapshot: () => snapshot,
    subscriptionFieldDirty: (key) => !baseline || baseline[key] !== snapshot[key],
    subscriptionCSV: (selector) => {
      const value = String((inputs[selector] || {}).value || "").trim();
      return value ? value.split(",").map((item) => item.trim()).filter(Boolean) : [];
    },
    subscriptionGBToBytes: bytesFromInput,
  };
  vm.createContext(context);
  return vm.runInContext(`(${functionSource})()`, context);
}

function assert(condition, message) {
  if (!condition) throw new Error(message);
}

const existingSync = {
  id: "sub-1",
  name: "旧名称",
  enabled: true,
  kind: "sehuatang_sync",
  source_id: "sehuatang",
  query: "",
  target_type: "source",
  target_value: "",
  conditions: { code_prefixes: ["ABC"], title_regex: "4K", codes: ["OLD-1"] },
  interval_minutes: 30,
  initial_mode: "all",
  max_pages: 2,
  auto_push: true,
  notify_telegram: false,
  state: "running",
  cursor: { page: 7 },
  last_run_at: "2026-01-01T00:00:00Z",
  next_run_at: "2026-01-02T00:00:00Z",
  delivery_target: "qbittorrent",
  save_path: "/downloads",
  skip_emby_existing: false,
  include_keywords: ["保留"],
  exclude_keywords: ["广告"],
  forums: ["103"],
  sources: ["sehuatang"],
  min_size_bytes: 123456789,
  max_size_bytes: 987654321,
  required_tier: 3,
  upgrade_enabled: true,
  upgrade_cutoff_tier: 4,
  upgrade_cleanup_mode: "keep",
  delay_hours: 12,
};

const syncSnapshot = {
  name: "新名称",
  kind: "sehuatang_sync",
  target_value: "",
  query: "",
  prefix: "ABC",
  sources: "sehuatang",
  forums: "103",
  include_keywords: "保留",
  exclude_keywords: "广告",
  title_regex: "4K",
  min_size: "0.1",
  max_size: "0.9",
  required_tier: "3",
  upgrade_enabled: "1",
  upgrade_cutoff: "4",
  delay_hours: "12",
  upgrade_cleanup_mode: "keep",
  interval: "30",
  initial_mode: "all",
  delivery_target: "qbittorrent",
  save_path: "/downloads",
  skip_emby: "0",
  auto_push: "1",
  notify: "0",
};

const renamed = run(existingSync, syncSnapshot, {
  "#subscription-prefix": { value: "ABC" },
  "#subscription-min-size": { value: "0.1" },
  "#subscription-max-size": { value: "0.9" },
});
assert(renamed.name === "新名称", "renamed subscription did not take the new name");
assert(renamed.query === "", `empty legacy board became ${JSON.stringify(renamed.query)}`);
assert(renamed.min_size_bytes === 123456789, "non-decimal minimum threshold was re-rounded");
assert(renamed.max_size_bytes === 987654321, "non-decimal maximum threshold was re-rounded");
assert(JSON.stringify(renamed.conditions) === JSON.stringify(existingSync.conditions),
  `digest conditions changed: ${JSON.stringify(renamed.conditions)}`);
for (const key of ["state", "cursor", "last_run_at", "next_run_at", "counts"]) {
  assert(!(key in renamed), `scheduler field ${key} leaked into a name-only save`);
}
assert(renamed.target_type === "source", `target_type changed to ${renamed.target_type}`);
assert(renamed.initial_mode === "all" && renamed.interval_minutes === 30,
  "unedited scheduling fields changed");
assert(renamed.enabled === true && renamed.max_pages === 2, "stored switches changed");
assert(renamed.upgrade_cleanup_mode === "keep" && renamed.delay_hours === 12,
  "unedited upgrade fields changed");

const created = run(null, { ...syncSnapshot, name: "新订阅", query: "103", title_regex: "", prefix: "" }, {
  "#subscription-prefix": { value: "" },
  "#subscription-min-size": { value: "0" },
  "#subscription-max-size": { value: "0" },
  "#subscription-upgrade-enabled": { checked: false },
  "#subscription-skip-emby": { checked: true },
  "#subscription-auto-push": { checked: false },
  "#subscription-notify": { checked: false },
});
assert(created.query === "" || created.query === "103", `new subscription query = ${created.query}`);
assert(created.query === "103", "new subscription did not use the default board id");
assert(created.enabled === true && created.max_pages === 1, "new subscription defaults are wrong");
assert(created.conditions && Object.keys(created.conditions).length === 0,
  `new subscription inherited conditions: ${JSON.stringify(created.conditions)}`);

const existingMovie = {
  id: "sub-2",
  name: "影片",
  enabled: true,
  kind: "movie",
  source_id: "avfan",
  query: "",
  target_type: "movie",
  target_value: "ABC-123",
  conditions: { codes: ["ABC-123", "ABC-123-C"], code_prefixes: ["ABC"] },
  interval_minutes: 60,
  initial_mode: "new",
  max_pages: 1,
};
const movieSnapshot = {
  name: "影片改名",
  kind: "movie",
  target_value: "ABC-123",
  query: "",
  prefix: "ABC",
  sources: "",
  forums: "",
  include_keywords: "",
  exclude_keywords: "",
  title_regex: "",
  min_size: "0",
  max_size: "0",
  required_tier: "0",
  upgrade_enabled: "0",
  upgrade_cutoff: "4",
  delay_hours: "0",
  upgrade_cleanup_mode: "default",
  interval: "60",
  initial_mode: "new",
  delivery_target: "auto",
  save_path: "",
  skip_emby: "1",
  auto_push: "0",
  notify: "0",
};
const movieRenamed = run(existingMovie, movieSnapshot, {
  "#subscription-prefix": { value: "ABC" },
  "#subscription-min-size": { value: "0" },
  "#subscription-max-size": { value: "0" },
});
assert(movieRenamed.name === "影片改名", "movie rename did not apply");
assert(JSON.stringify(movieRenamed.conditions?.codes) === JSON.stringify(["ABC-123", "ABC-123-C"]),
  `movie codes were rewritten: ${JSON.stringify(movieRenamed.conditions?.codes)}`);
assert(!("min_size_bytes" in movieRenamed) || movieRenamed.min_size_bytes === 0,
  "movie minimum threshold changed");
console.log("subscription payload serialization ok");
