import assert from "node:assert/strict";
import {spawn} from "node:child_process";
import fs from "node:fs/promises";
import {tmpdir} from "node:os";
import path from "node:path";
import {setTimeout as delay} from "node:timers/promises";

const page = new URL("../docs/mikrotik-configurator.html", import.meta.url).href;
const home = await fs.mkdtemp(path.join(tmpdir(), "sota-configurator-"));
const downloads = path.join(home, "downloads");
await fs.mkdir(downloads);
const binary = process.env.CHROME || (process.platform === "win32"
  ? "C:/Program Files/Google/Chrome/Application/chrome.exe" : "chromium");
const chrome = spawn(binary, ["--headless", "--disable-gpu", "--no-first-run", "--disable-extensions",
  "--disable-background-networking", "--remote-debugging-port=0", "--user-data-dir="+home, "about:blank"],
  {stdio:"ignore", windowsHide:true});
const exit = new Promise(resolve => {chrome.once("exit",resolve); chrome.once("error",resolve);});
let ws;
async function until(check) {
  for (let attempt=0; attempt<100; attempt++) {
    const result = await check();
    if (result) return result;
    await delay(100);
  }
  throw Error("Browser check timed out");
}
try {
  const port = await until(() => fs.readFile(path.join(home,"DevToolsActivePort"),"utf8")
    .then(text=>text.split("\n")[0],()=>false));
  const targets = await (await fetch("http://127.0.0.1:"+port+"/json/list")).json();
  ws = new WebSocket(targets.find(t=>t.type==="page").webSocketDebuggerUrl);
  await new Promise((resolve,reject)=>{ws.onopen=resolve;ws.onerror=reject;});
  let seq=0;
  const pending=new Map(), network=[];
  ws.onmessage = event=>{
    const msg=JSON.parse(event.data);
    if (msg.method==="Network.requestWillBeSent" && /^https?:/.test(msg.params.request.url)) network.push(msg.params.request.url);
    const finish=pending.get(msg.id);
    if (finish) { pending.delete(msg.id); finish(msg); }
  };
  async function send(method,params={}) {
    const id=++seq;
    const result=new Promise(resolve=>pending.set(id,resolve));
    ws.send(JSON.stringify({id,method,params}));
    const msg=await result;
    if (msg.error) throw Error(msg.error.message);
    return msg.result;
  }
  async function run(expression) {
    const result=await send("Runtime.evaluate",{expression,returnByValue:true,awaitPromise:true});
    if (result.exceptionDetails) throw Error(result.exceptionDetails.exception?.description || result.exceptionDetails.text);
    return result.result.value;
  }
  await send("Network.enable");
  await send("Network.emulateNetworkConditions",{offline:true,latency:0,downloadThroughput:0,uploadThroughput:0});
  await send("Browser.setDownloadBehavior",{behavior:"allow",downloadPath:downloads});
  await send("Page.navigate",{url:page});
  await until(()=>run('document.getElementById("preview")?.textContent.includes("Router prerequisites OK")'));
  const byId=id=>"document.getElementById("+JSON.stringify(id)+")";
  const set=(id,value)=>run(byId(id)+".value="+JSON.stringify(value)+";"+byId(id)+".dispatchEvent(new Event('input',{bubbles:true}))");
  const click=selector=>run("document.querySelector("+JSON.stringify(selector)+").click()");
  assert.ok(await run("document.querySelector('[data-tab=install]').disabled"));
  await click("[data-tab=stop]");
  assert.ok(await run(byId("preview")+".textContent.includes('SOTA_LAN_CIDR')"));
  await click("#language");
  assert.equal(await run("document.documentElement.lang"),"en");
  assert.equal(await run(byId("hwid")+".value"),"");
  const examples = byId("reconfigureExamples");
  assert.equal(await run(examples+".querySelector('summary').textContent"),"Reconfigure in WinBox");
  await run(examples+".open=false");
  for (const action of ["servers","reconfigure"]) {
    await click("[data-tab="+action+"]");
    const script=await run(byId("preview")+".textContent");
    assert.ok(!script.includes("/container/stop") && !script.includes("/container/start"));
    assert.ok(script.includes(action==="servers"?"/sota-ctl servers":"/terminal/ask"));
    if (action==="reconfigure") {
      assert.ok(await run(examples+".open"));
      await click("#reconfigureExamples details summary");
      const text = await run(examples+".innerText");
      assert.ok(text.includes("/system/script/run sota-reconfigure") && text.includes("3 -> auto"));
      assert.ok(text.includes("SOTA_PROTOCOL: auto -> vless"));
      for (const output of ["Save changes? [y/N]","Saved. Connection settings apply on the next container start.","No changes"])
        assert.ok(text.includes(output) && script.includes(output));
    }
  }
  assert.equal(await run("document.querySelectorAll('#preset option').length"),14);
  assert.equal(await run("document.querySelectorAll('#bypassPreset option').length"),2);
  await send("Emulation.setEmulatedMedia",{features:[{name:"prefers-color-scheme",value:"dark"}]});
  await until(()=>run("document.documentElement.dataset.theme==='dark'"));
  await click("#theme");
  assert.equal(await run("document.documentElement.dataset.theme"),"light");
  const key='qa-"$\\-fixture';
  await set("key",key); await set("server","42");
  await run(byId("settings")+".requestSubmit()");
  const automatic=await run(byId("preview")+".textContent");
  assert.ok(automatic.includes('url="https://s3xys4s.github.io/sotavpn-router/downloads/sota-routeros-arm64.tar"'));
  assert.ok(automatic.includes('key=SOTA_LAN_CIDR value=$lanCidr') && automatic.includes('check-certificate=yes'));
  for(const action of ["start","stop","servers","reconfigure","status","remove"])
    assert.ok(automatic.includes('/system/script/add name=sota-'+action+' '),action);
  await click("#autoClients"); assert.ok(!await run(byId("clients")+".disabled"));
  await set("imageSource","hub"); await set("mode","list");
  await run("document.getElementById('preset').value='telegram';document.getElementById('preset').dispatchEvent(new Event('change'))");
  assert.ok(await run(byId("includeChosen")+".textContent.includes('Telegram')"));
  await run("(()=>{const dt=new DataTransfer();dt.items.add(new File(['198.51.100.9/24\\n*.example.org'],'dest.txt'));const el=document.querySelector('[data-target=include]');el.files=dt.files;el.dispatchEvent(new Event('change'));})()");
  await until(()=>run(byId("include")+".value.includes('*.example.org')"));
  await set("exclude","api.example.org");
  await run(byId("settings")+".requestSubmit()");
  assert.ok(await run(byId("preview")+".textContent.includes('••••••••')"));
  assert.ok(!await run(byId("preview")+".textContent.includes('fixture')"));
  await click("#download");
  const rsc=await until(()=>fs.readFile(path.join(downloads,"sota-install.rsc"),"utf8").catch(()=>false));
  assert.ok(rsc.includes('key=SOTA_ACCESS_KEY value="'+key.replace(/[\\$"]/g,c=>"\\"+c)+'"'));
  await run("Object.defineProperty(navigator,'clipboard',{configurable:true,value:{writeText:async s=>{window.copiedScript=s}}})");
  await click("#copy");
  await until(()=>run("typeof window.copiedScript==='string'"));
  assert.equal(await run("window.copiedScript"),rsc);
  assert.ok(rsc.includes("address=198.51.100.0/24") && rsc.includes("address=91.108.56.0/22"));
  const fwdRows = script => script.split("\n").filter(row=>row.startsWith("/ip/dns/static/add "));
  assert.ok(fwdRows(rsc).length>=2 && fwdRows(rsc).every(row=>row.includes('type=FWD forward-to="sota-dns"')));
  assert.ok(rsc.indexOf('/ip/dns/forwarders/add name="sota-dns"')<rsc.indexOf("/ip/dns/static/add"));
  assert.ok(rsc.includes("doh-servers=$sotaDoh verify-doh-cert=[/ip/dns/get verify-doh-cert]") && rsc.includes("dns-servers=$sotaDns"));
  async function previewInstall() {
    await run(byId("settings")+".requestSubmit()");
    return run(byId("preview")+".textContent");
  }
  await set("forwarder","192.0.2.53");
  assert.ok((await previewInstall()).includes('/ip/dns/forwarders/add name="sota-dns" dns-servers=192.0.2.53'));
  await set("forwarder","branch-doh");
  const reused = await previewInstall();
  assert.ok(reused.includes('name="branch-doh" and disabled=no') && !reused.includes("/ip/dns/forwarders/add"));
  assert.ok(fwdRows(reused).length && fwdRows(reused).every(row=>row.includes('forward-to="branch-doh"')));
  await set("forwarder","999.0.1.1"); await previewInstall();
  assert.ok(await run("document.querySelector('[data-tab=install]').disabled"));
  await set("forwarder",""); await set("mode","all");
  const exceptionsOnly = await previewInstall();
  assert.ok(fwdRows(exceptionsOnly).some(row=>row.includes('forward-to="sota-dns"') && row.includes("address-list=sota-direct")));
  await set("exclude","192.0.2.0/24");
  const cidrsOnly = await previewInstall();
  assert.ok(!cidrsOnly.includes("/ip/dns/forwarders/add") && !fwdRows(cidrsOnly).length);
  await set("mode","list"); await set("exclude","api.example.org");
  await run("const yt=document.getElementById('preset');yt.value='youtube-domains';yt.dispatchEvent(new Event('change'))");
  const dnsCount = async () => Number((await run(byId("fwdCount")+".textContent")).replace(/\D/g,""));
  const compactCount = await dnsCount();
  assert.ok(compactCount > 0 && compactCount < 230);
  await click("#compactDomains");
  assert.ok((await dnsCount()) > 15000);
  await click("#compactDomains");
  await run("Array.from(document.querySelectorAll('#includeChosen button')).find(el=>el.textContent.includes('YouTube')).click()");
  // A wildcard never matches its apex. A pair can use the native suffix rule.
  await set("include","*.nest.test\na.nest.test\n*.x.nest.test\ncdn.test\n*.cdn.test\nkeep.shared.example");
  await set("exclude","block.nest.test");
  const nested = fwdRows(await previewInstall());
  assert.ok(nested.some(row=>row.includes('name="cdn.test" match-subdomain=yes')));
  assert.ok(nested.some(row=>row.includes("^.+[.]nest[.]test")) && !nested.some(row=>row.includes('name="nest.test"')));
  assert.ok(nested.some(row=>row.includes("block[.]nest[.]test") && row.includes("address-list=sota-direct")));
  assert.ok(nested.some(row=>row.includes('name="keep.shared.example"')) && !nested.some(row=>row.includes('name="a.nest.test"')));
  await set("include","*.example.org\n198.51.100.0/24"); await set("exclude","api.example.org");
  assert.ok(rsc.indexOf("/ip/dns/cache/flush")>rsc.lastIndexOf("/ip/dns/static/add"));
  assert.ok(rsc.indexOf("/ip/dns/cache/flush")<rsc.indexOf("jump-target=sota-policy",rsc.indexOf("/ip/dns/cache/flush")));
  assert.ok(rsc.indexOf("^api[.]example[.]org")<rsc.indexOf("^.+[.]example[.]org"));
  assert.match(rsc,/root-dir=sota-work\/root .*logging=no/);
  assert.ok(rsc.includes("tmpfs=/run/sota-core:256M:0700"));
  assert.ok(rsc.includes('remote-image="s3xys4s/sotavpn-routeros:latest"'));
  assert.ok(rsc.includes("key=SOTA_MACHINE_ID value=$machine") && !rsc.includes("key=SOTA_HWID value="));
  await set("server",""); await run(byId("settings")+".requestSubmit()");
  assert.ok((await run(byId("preview")+".textContent")).includes('key=SOTA_SERVER_ID value=""'));
  await set("server","auto"); await run(byId("settings")+".requestSubmit()");
  assert.ok((await run(byId("preview")+".textContent")).includes('key=SOTA_SERVER_ID value="auto"'));
  for (const invalid of ["automatic","-2","9223372036854775808"]) {
    await set("server",invalid); await run(byId("settings")+".requestSubmit()");
    assert.ok(await run("document.querySelector('[data-tab=install]').disabled"));
  }
  await set("server","42"); await set("hwid","a".repeat(64)); await run(byId("settings")+".requestSubmit()");
  assert.ok((await run(byId("preview")+".textContent")).includes('key=SOTA_HWID value="'+"a".repeat(64)+'"'));
  assert.ok(!rsc.includes("Upload the ARM64 .tar"));
  await set("repository","example/project:v2"); await run(byId("settings")+".requestSubmit()");
  assert.ok((await run(byId("preview")+".textContent")).includes('remote-image="example/project:v2"'));
  await set("repository","example/project; /system/reboot"); await run(byId("settings")+".requestSubmit()");
  assert.ok(await run("document.querySelector('[data-tab=install]').disabled"));
  await set("imageSource","file"); await run(byId("settings")+".requestSubmit()");
  assert.ok((await run(byId("preview")+".textContent")).includes('file="sota-routeros-arm64.tar"'));
  await click("#consume"); await run(byId("settings")+".requestSubmit()");
  assert.ok((await run(byId("preview")+".textContent")).includes('/file/remove [find where name="sota-routeros-arm64.tar"]'));
  await click("[data-tab=remove]");
  const uninstall=await run(byId("preview")+".textContent");
  assert.ok(uninstall.includes('/file/remove [find where name="sota-vpn-layers"]'));
  assert.ok(!uninstall.includes("sota-routeros-arm64.tar") && uninstall.includes("sota-install-owner"));
  await click("#legacyCleanup");
  assert.ok((await run(byId("preview")+".textContent")).includes('/file/remove [find where name="sota-image-layers"]'));
  await run("for(const id of ['youtube-domains','chatgpt-cidr4']){let el=document.getElementById('preset');el.value=id;el.dispatchEvent(new Event('change'))}");
  await run("let bypass=document.getElementById('bypassPreset');bypass.value='sota-ru';bypass.dispatchEvent(new Event('change'))");
  await run(byId("settings")+".requestSubmit()");
  assert.ok(await run(byId("copy")+".disabled && !document.getElementById('download').disabled"));
  assert.equal(await run(byId("error")+".textContent"),"");
  assert.ok(await run(byId("instruction")+".textContent.includes('/import')"));
  await set("mode","interface");
  for (const id of ["includeBox","excludeBox","manualClientBox","autoClientBox","lanBox","wanBox","forwarderBox"])
    assert.ok(await run(byId(id)+".hidden"),id);
  await set("clients","unused"); await set("lan",""); await set("wan","");
  await set("exclude","irrelevant / invalid rule"); await set("link","172.28.14.4/30");
  await run(byId("settings")+".requestSubmit()");
  assert.equal(await run(byId("error")+".textContent"),"");
  assert.ok(await run(byId("interfaceHint")+".textContent.includes('172.28.14.6')"));
  await click("#copy");
  const manual=await run("window.copiedScript");
  for (const token of ["/ip/route/add","/routing/table/add","/routing/rule/add","/ip/firewall/nat/add",
      "/ip/firewall/mangle/add","/ip/firewall/filter/add","/ip/firewall/address-list/add","/ip/dns/static/add","/ip/dns/forwarders/add","/ip/dns/cache/flush","Missing interface:"])
    assert.ok(!manual.includes(token),token);
  assert.match(manual,/key=SOTA_LAN_CIDR value="0\.0\.0\.0\/0"/);
  assert.ok(manual.includes('key=SOTA_ROUTE_MODE value="interface"') && manual.includes('address=172.28.14.6/30'));
  await set("clients","192.168.88.0/24"); await set("lan","bridge"); await set("wan","ether1");
  await set("link","172.29.63.0/30"); await set("exclude","api.example.org"); await set("mode","list");
  for (const side of ["include","exclude"]) {
    await run("while(document.querySelector('#"+side+"Chosen button')) document.querySelector('#"+side+"Chosen button').click()");
  }
  await click("#language");
  assert.equal(await run("document.documentElement.lang"),"ru");
  assert.equal(await run(examples+".querySelector('summary').textContent"),"Как перенастроить в WinBox");
  await set("server","9223372036854775808");
  await run(byId("settings")+".requestSubmit()");
  assert.ok(await run(byId("error")+".textContent.includes('ID')"));
  assert.ok(await run("document.querySelector('[data-tab=install]').disabled"));
  await send("Emulation.setDeviceMetricsOverride",{width:375,height:780,deviceScaleFactor:1,mobile:true});
  assert.ok(await run("document.documentElement.scrollWidth<=innerWidth"));
  assert.deepEqual(network,[]);
  console.log("PASS offline file, RU/EN, mobile, key handling, validation, TXT, presets, CIDR, exceptions and .rsc download");
} finally {
  ws?.close();chrome.kill();await exit;
  await fs.rm(home,{recursive:true,force:true,maxRetries:5,retryDelay:150});
}
