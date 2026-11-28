// Both status pages use the same sampling interval and discard late replies
// from a connection that has since stopped or switched server.
export function latencyDisplay(node, locale, read) {
  let session, generation = 0, next = 0;
  return async function update(state) {
    const key = state?.core?.core_state === 2 ? JSON.stringify([state.selected,state.protocol]) : null;
    if (key !== session) {
      session = key;
      generation++;
      next = 0;
      locale.bind(node, "—");
    }
    if (!key || document.hidden || Date.now() < next) return;
    next = Date.now() + 30000;
    const token = generation;
    let ms;
    try { ms = (await read()).latency_ms; } catch {}
    if (token === generation) locale.bind(node, Number.isFinite(ms) ? ms + " мс" : "Недоступен");
  };
}

export function serverPicker(select, locale, read) {
  let entries = [], key, generation = 0, inFlight = false, next = 0, timer;
  let samples = {};

  function draw() {
    entries.forEach((entry, i) => {
      const option = select.options[i];
      let label = entry.translate ? locale.t(entry.label) : entry.label;
      if (entry.ping) {
        const sample = samples[entry.value];
        let suffix = "…";
        if (sample === null) suffix = locale.t("нет ответа");
        else if (Number.isFinite(sample?.ms)) {
          suffix = sample.ms + locale.t(" мс") + (sample.method === "tcp" ? " (TCP)" : "");
        }
        label += " · " + suffix;
      }
      if (option.textContent !== label) option.textContent = label;
    });
  }

  async function refresh() {
    if (inFlight || !select.isConnected || document.hidden || Date.now() < next || !entries.some(e => e.ping)) return;
    clearTimeout(timer);
    const current = generation;
    inFlight = true;
    try {
      const report = await read();
      if (current !== generation) return;
      samples = report.servers || {};
      draw();
      if (report.running) timer = setTimeout(refresh, 850);
      else next = Date.now() + 5000;
    } catch {
      if (current === generation) {
        for (const entry of entries) if (entry.ping && samples[entry.value] === undefined) samples[entry.value] = null;
        draw();
        next = Date.now() + 5000;
      }
    } finally {
      if (current === generation) inFlight = false;
    }
  }
  for (const event of ["pointerdown", "focus", "keydown"]) select.addEventListener(event, refresh);

  function render(list) {
    const identity = JSON.stringify(list);
    if (identity !== key) {
      key = identity;
      entries = list;
      generation++;
      clearTimeout(timer);
      inFlight = false;
      next = 0;
      samples = {};
      select.replaceChildren(...entries.map(e => new Option("", e.value)));
      // Warm the native picker before it opens, including mobile OS pickers.
      timer = setTimeout(refresh, 0);
    }
    draw();
  }
  return {render, draw};
}
