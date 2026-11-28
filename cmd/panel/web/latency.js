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
