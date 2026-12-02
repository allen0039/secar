(() => {
  const key = "secar.theme";
  const allowed = new Set(["light", "dark", "system"]);
  let mode = "system";
  try {
    const saved = localStorage.getItem(key);
    if (allowed.has(saved)) mode = saved;
  } catch {
    mode = "system";
  }
  const media = window.matchMedia("(prefers-color-scheme: dark)");
  const getEffective = () => (mode === "system" ? (media.matches ? "dark" : "light") : mode);
  const apply = () => {
    const effective = getEffective();
    if (mode === "system") delete document.documentElement.dataset.theme;
    else document.documentElement.dataset.theme = mode;
    const meta = document.querySelector('meta[name="theme-color"]');
    if (meta) meta.setAttribute("content", effective === "dark" ? "#131412" : "#F5F4F0");
  };
  const setMode = (next) => {
    if (!allowed.has(next)) return;
    mode = next;
    try {
      if (next === "system") localStorage.removeItem(key);
      else localStorage.setItem(key, next);
    } catch {
      /* private mode may reject storage writes */
    }
    apply();
    window.dispatchEvent(new CustomEvent("secar:theme", { detail: next }));
  };
  const toggle = () => setMode(getEffective() === "dark" ? "light" : "dark");
  window.__secarTheme = { getMode: () => mode, getEffective, setMode, toggle };
  media.addEventListener("change", () => {
    if (mode !== "system") return;
    apply();
    window.dispatchEvent(new CustomEvent("secar:theme", { detail: mode }));
  });
  window.addEventListener("storage", (event) => {
    if (event.key !== key) return;
    mode = allowed.has(event.newValue) ? event.newValue : "system";
    apply();
    window.dispatchEvent(new CustomEvent("secar:theme", { detail: mode }));
  });
  apply();
})();
