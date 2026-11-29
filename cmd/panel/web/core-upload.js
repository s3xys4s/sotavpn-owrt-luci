export function coreUploadForm(locale, call, chunkSize) {
  const node = document.createElement("div");
  const file = document.createElement("input"), label = document.createElement("label");
  const verify = document.createElement("button"), apply = document.createElement("button");
  const status = document.createElement("p");
  const bind = (el, text) => locale.bind(el, text);
  file.type = "file"; file.accept = ".deb";
  const title=document.createElement("span");bind(title,"Пакет Sota Connect (.deb)");
  label.append(title,file);
  verify.type = apply.type = "button";
  bind(verify,"Загрузить и проверить"); bind(apply,"Применить ядро");
  verify.disabled = apply.disabled = true;
  status.setAttribute("role","status");
  let token = "";
  async function cancel() {
    if (!token) return;
    await call("core.cancel",{transfer:token});
    token="";
  }
  file.onchange = async () => {
    file.disabled=apply.disabled=verify.disabled=true;
    try { await cancel(); status.textContent=""; }
    catch(e) { status.textContent=locale.t(e.message); }
    finally { file.disabled=false; verify.disabled=!file.files.length; }
  };
  verify.onclick = async () => {
    const selected=file.files[0];
    file.disabled=verify.disabled=apply.disabled=true;
    try {
      await cancel();
      if (!selected.size || selected.size>128*1024*1024) throw Error(locale.t("Пакет должен быть не больше 128 МиБ"));
      for (let offset=0; offset<selected.size; offset+=chunkSize) {
        const bytes=new Uint8Array(await selected.slice(offset,offset+chunkSize).arrayBuffer());
        let binary="";
        for (const value of bytes) binary+=String.fromCharCode(value);
        const result=await call("core.part",{transfer:token,offset,chunk:btoa(binary),final:offset+bytes.length===selected.size});
        token=result.transfer;
        status.textContent=result.version ? locale.t("Версия ядра")+" "+result.version : Math.floor(100*(offset+bytes.length)/selected.size)+"%";
      }
      apply.disabled=false;
    } catch(e) {status.textContent=locale.t(e.message);}
    finally {file.disabled=false;verify.disabled=!apply.disabled;}
  };
  apply.onclick=async () => {
    file.disabled=verify.disabled=apply.disabled=true;
    try {status.textContent=locale.t(await call("core.apply",{transfer:token}));}
    catch(e){status.textContent=locale.t(e.message);}
    finally {file.disabled=verify.disabled=false;token="";}
  };
  node.append(label,verify,apply,status);
  return node;
}
