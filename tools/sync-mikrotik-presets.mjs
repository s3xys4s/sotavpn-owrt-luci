import {readFile, readdir, writeFile} from "node:fs/promises";

const presets = new URL("../cmd/panel/presets/", import.meta.url);
const page = new URL("../docs/mikrotik-configurator.html", import.meta.url);
const rows = [];
for (const file of (await readdir(presets)).filter(name => name.endsWith(".txt")).sort()) {
  const id = file.slice(0, -4);
  let rules = (await readFile(new URL(file, presets), "utf8")).replaceAll("\r\n", "\n").trim();
  // The Telegram source publishes both address families. RouterOS policy here is IPv4.
  if (id === "telegram") rules = rules.split("\n").filter(line => !line.includes(":")).join("\n");
  rows.push(JSON.stringify([id, rules]).replaceAll("<", "\\u003c"));
}
const html = await readFile(page, "utf8");
const slot = /(<script id="preset-data" type="application\/json">)[\s\S]*?(<\/script>)/;
if (!slot.test(html)) throw Error("Missing offline preset catalog");
const result = html.replace(slot, (_, start, end) => start + "\n[\n" + rows.join(",\n") + "\n]\n" + end);
if (process.argv.includes("--check")) {
  if (result !== html) throw Error("Run node tools/sync-mikrotik-presets.mjs to sync the LuCI snapshots");
} else if (result !== html) await writeFile(page, result);
