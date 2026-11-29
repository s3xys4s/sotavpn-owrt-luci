// Export the actual browser downloads for the disposable CHR regression.
import assert from "node:assert/strict";
import {readFile} from "node:fs/promises";
import {setTimeout as delay} from "node:timers/promises";
import {chromium} from "playwright-core";

if (process.stdin.isTTY || process.stdout.isTTY)
  throw Error("Pipe private input JSON in and pipe the generated cases to a private test directory.");
let input = "";
for await (const chunk of process.stdin) input += chunk;
const config = JSON.parse(input.replace(/^\uFEFF/, ""));
const browser = await chromium.launch({channel:"chrome",headless:true});
try {
  const ctx = await browser.newContext({offline:true,acceptDownloads:true});
  const page = await ctx.newPage();
  await page.goto(new URL("../../docs/mikrotik-configurator.html", import.meta.url).href);
  const services = await page.locator("#preset option").evaluateAll(nodes => nodes.map(n=>n.value).filter(Boolean));
  assert.equal(services.length,5);
  const jobs = [
    {name:"full", mode:"all", boot:true, services:[]},
    ...services.map((service,i)=>({name:"service-"+i, mode:"list", boot:true, services:[service]})),
    {name:"combined", mode:"list", boot:false, services},
    ...["vless","hysteria2"].map(protocol=>({name:protocol,mode:"all",boot:true,services:[],protocol}))
  ];
  for (const job of jobs) {
    process.stderr.write("Exporting " + job.name + "\n");
    const values = {imageSource:"file",key:config.key,server:String(config.server),hwid:config.hwid,clients:"192.0.2.10/32",
      dns:"10.0.2.3",mode:job.mode,protocol:job.protocol||"auto",include:job.name==="combined"?"1.1.1.1/32\n*.example.com":"",
      exclude:job.name==="combined"?"www.example.com":""};
    await page.evaluate(values=>{
      for(const [id,value] of Object.entries(values)) {
        const element=document.getElementById(id);
        element.value=value; element.dispatchEvent(new Event("input",{bubbles:true}));
      }
    },values);
    await page.locator("#boot").setChecked(job.boot);
    for(const service of job.services) await page.locator("#preset").selectOption({label:service});
    const rules=await page.locator("#include").inputValue();
    await page.locator("button[type=submit]").click();
    assert.equal(await page.locator("#error").textContent(),"");
    const scripts={};
    for(const tab of ["check","install","start","stop","status","remove"]) {
      await page.locator("[data-tab="+tab+"]").click();
      const [download] = await Promise.all([page.waitForEvent("download"),page.locator("#download").click()]);
      assert.equal(download.suggestedFilename(),"sota-"+tab+".rsc");
      scripts[tab]=await readFile(await download.path(),"utf8");
      await download.delete();
      await delay(250);
    }
    assert.ok(scripts.install.includes("key=SOTA_ACCESS_KEY"));
    process.stdout.write(JSON.stringify({name:job.name,services:job.services,rules,scripts})+"\n");
  }
} finally { await browser.close(); }
