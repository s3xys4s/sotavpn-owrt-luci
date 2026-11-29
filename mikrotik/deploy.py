"""Install and control the Sota container in the isolated SDK guest."""
import fcntl
import hashlib
import json
import os
import re
from pathlib import Path
import secrets
import subprocess
import tempfile

from router import CLIENT, LAB, PORT, call, share, wait

ROOT = Path(__file__).resolve().parents[1]
SELECT = '[find where name="sota-sdk"]'
RULE = '[find where comment="sota-sdk-client"]'
BOOT_NAME = "sota-sdk-boot"
BOOT_TAG = "sota-sdk: restore client policy"
BOOT_SELECTOR = f'name="{BOOT_NAME}" and comment="{BOOT_TAG}"'
RAM = "sota-sdk-ram"
LAYERS = "sota-sdk-layers"
OVERRIDE = "sota-sdk-override"
MARK = "sota-sdk-routing"
MARK_SELECTOR = f'[find where comment="{MARK}"]'
# The scheduler runs once. Until it has read the env, the default is fail-closed.
# A manual command issued during startup takes precedence for this boot.
BOOT_EVENT = (
    ':global sotaSdkManual; :if ($sotaSdkManual=true) do={:return}; '
    ':local e [/container/envs/find where list="sota-sdk" and key="SOTA_AUTOSTART"]; '
    ':if ([:len $e]=1) do={:if ([/container/envs/get $e value]="0") do={'
    f':if ([:len [/ip/firewall/address-list/find where list="{OVERRIDE}" and address={CLIENT}]]=0) '
    f'do={{/ip/firewall/address-list/add list={OVERRIDE} address={CLIENT} dynamic=yes}}; :return}}}}; '
    ':for attempt from=1 to=60 do={:if ($sotaSdkManual=true) do={:return}; '
    ':local c [/container/find where name="sota-sdk"]; '
    ':if ([:len $c]=1) do={'
    ':if ([/container/get $c running]) do={:return}; '
    ':if ([/container/get $c stopped]) do={:do {/container/start $c} on-error={}}}; '
    ':delay 1s}'
)


def ros_string(value):
    if any(ord(c)<32 or ord(c)>126 for c in value): raise ValueError("env values must be printable ASCII")
    return '"' + value.replace("\\","\\\\").replace('"','\\"').replace("$","\\$") + '"'


def configuration():
    names = ("SOTA_ACCESS_KEY","SOTA_SERVER_ID","SOTA_HWID","SOTA_MACHINE_ID","SOTA_PROTOCOL","SOTA_PROFILE_JSON","SOTA_AUTOSTART")
    env = {k:os.environ[k] for k in names if os.environ.get(k)}
    if os.getenv("SOTA_ENV_FILE"):
        path = Path(os.environ["SOTA_ENV_FILE"])
        if path.stat().st_mode & 0o077: raise ValueError("env JSON file must have mode 0600")
        env = {**json.loads(path.read_text()),**env}
    if set(env)-set(names) or any(not isinstance(v,str) for v in env.values()): raise ValueError("invalid Sota environment")
    env.setdefault("SOTA_AUTOSTART", "1")
    if env["SOTA_AUTOSTART"] not in ("0", "1"):
        raise ValueError("SOTA_AUTOSTART must be 0 or 1")
    if bool(env.get("SOTA_ACCESS_KEY"))==bool(env.get("SOTA_PROFILE_JSON")): raise ValueError("supply either a subscription or an encrypted test profile")
    if env.get("SOTA_PROTOCOL","auto") not in ("auto","vless","hysteria2"): raise ValueError("unsupported SOTA_PROTOCOL")
    if env.get("SOTA_ACCESS_KEY"):
        server = env.get("SOTA_SERVER_ID", "")
        if server != "auto" and not re.fullmatch(r"0|[1-9][0-9]{0,18}", server):
            raise ValueError("set SOTA_SERVER_ID to auto or a numeric ID")
        if not env.get("SOTA_HWID") and not env.get("SOTA_MACHINE_ID"):
            legacy = LAB / "hwid"
            if legacy.exists():
                env["SOTA_HWID"] = legacy.read_text().strip()
            else:
                env["SOTA_MACHINE_ID"] = call(":put [/system/license/get system-id]")
                if not env["SOTA_MACHINE_ID"]: raise ValueError("CHR system ID unavailable")
        if env.get("SOTA_HWID") and not re.fullmatch(r"[0-9a-fA-F]{64}",env["SOTA_HWID"]): raise ValueError("invalid HWID")
        if server != "auto" and int(server) >= 2**63: raise ValueError("server ID out of range")
    for value in env.values(): ros_string(value)
    env["SOTA_LAN_CIDR"]=CLIENT+"/32"
    return env


def upload_env(values):
    # Use encrypted SFTP. Secret values never appear in SSH process arguments or fetch URLs.
    with tempfile.TemporaryDirectory(dir=LAB) as temp:
        path = Path(temp)/"settings.rsc"
        path.write_text('/container/envs/remove [find where list="sota-sdk"]\n' + "".join(
            f"/container/envs/add list=sota-sdk key={name} value={ros_string(value)}\n" for name,value in values.items()))
        os.chmod(path,0o600)
        try:
            opts=["-o","BatchMode=yes","-o","IdentitiesOnly=yes","-o","StrictHostKeyChecking=yes",
                  "-o",f"UserKnownHostsFile={LAB}/known_hosts","-i",str(LAB/"admin_ed25519"),"-P",str(PORT)]
            subprocess.run(["sftp",*opts,"-b","-","admin@127.0.0.1"],input=f'put "{path}" {RAM}/sdk-env.rsc\n',
                           text=True,stdout=subprocess.DEVNULL,check=True)
            call(f"/import file-name={RAM}/sdk-env.rsc")
        finally: call(f'/file/remove [find where name="{RAM}/sdk-env.rsc"]')


def same_environment(values):
    # Compare the installed env without putting subscription values in SSH
    # arguments, returning them to stdout, or writing a temporary router file.
    nonce = secrets.token_hex(16)
    response = call(
        ':foreach e in=[/container/envs/find where list="sota-sdk"] do={'
        ':local k [/container/envs/get $e key]; :local v [/container/envs/get $e value]; '
        f':put ($k . "=" . [:convert from=raw to=hex transform=sha512 ("{nonce}" . $v)])}}'
    )
    expected = sorted(name + "=" + hashlib.sha512((nonce + value).encode()).hexdigest()
                      for name, value in values.items())
    return sorted(response.splitlines()) == expected


def configure_network(default_vpn):
    source_list = ("!" if default_vpn else "") + OVERRIDE
    entries = (
        ("/interface/bridge",'name="sota-net"', "name=sota-net"),
        ("/interface/veth",'name="sota-veth"', "name=sota-veth address=172.29.62.2/30 gateway=172.29.62.1"),
        ("/interface/bridge/port",'interface="sota-veth"', "bridge=sota-net interface=sota-veth"),
        ("/ip/address",'address="172.29.62.1/30"', "address=172.29.62.1/30 interface=sota-net"),
        ("/ip/firewall/filter",'comment="sota-sdk-loop"',f"chain=forward in-interface=sota-net src-address={CLIENT}/32 action=drop comment=sota-sdk-loop"),
        ("/routing/table",'name="sota-sdk"', "fib name=sota-sdk"),
        ("/ip/route",'comment="sota-sdk-next-hop"', "dst-address=0.0.0.0/0 gateway=172.29.62.2@main routing-table=sota-sdk comment=sota-sdk-next-hop"),
        ("/ip/route", 'comment="sota-sdk-no-wan"', "blackhole dst-address=0.0.0.0/0 routing-table=sota-sdk distance=254 comment=sota-sdk-no-wan"),
        ("/ip/firewall/mangle", f'comment="{MARK}"', f"chain=prerouting in-interface=ether2 src-address={CLIENT}/32 dst-address-type=!local src-address-list={source_list} action=mark-routing new-routing-mark=sota-sdk passthrough=no comment={MARK}"),
    )
    call("; ".join(f':if ([:len [{menu}/find where {selector}]]=0) do={{{menu}/add {arguments}}}'
                   for menu, selector, arguments in entries))


    changed = call(f":put [/ip/firewall/mangle/get {MARK_SELECTOR} src-address-list]") != source_list
    if changed:
        call(f"/ip/firewall/mangle/set {MARK_SELECTOR} src-address-list={source_list}")
    # Migrate the SDK's former per-client routing rule only after the mangle
    # policy and its terminal blackhole route are installed.
    if call(':put [/routing/rule/find where comment="sota-sdk-client"]'):
        call("/routing/rule/remove " + RULE)
        changed = True
    return changed


def prepare_ram_disk():
    disk = f'[find where slot="{RAM}"]'
    if not call(f':put [/disk/find where slot="{RAM}"]'):
        if call(f':put [/file/find where name="{RAM}"]'):
            raise RuntimeError("RAM disk name already in use")
        call(f"/disk/add type=tmpfs slot={RAM} tmpfs-max-size=32M")
    if call(f":put [/disk/get {disk} type]") != "tmpfs":
        raise RuntimeError("SDK container requires a tmpfs disk")
    wait(lambda: bool(call(f':put [/file/find where name="{RAM}" and type="disk"]')), 30)


def configure_boot():
    if call(":put [/system/device-mode/get scheduler]") != "true":
        return False
    selector = f'[find where {BOOT_SELECTOR}]'
    if not call(f':put [/system/scheduler/find where name="{BOOT_NAME}"]'):
        call(f'/system/scheduler/add name={BOOT_NAME} comment={ros_string(BOOT_TAG)} '
             f'start-time=startup interval=0 policy=read,write,test on-event={ros_string(BOOT_EVENT)}')
    elif not call(f':put [/system/scheduler/find where {BOOT_SELECTOR}]'):
        raise RuntimeError("SDK boot scheduler name is already in use")
    elif call(f":put [/system/scheduler/get {selector} on-event]") != BOOT_EVENT:
        call(f'/system/scheduler/set {selector} on-event={ros_string(BOOT_EVENT)}')

    return call(f":put [/system/scheduler/get {selector} disabled]") == "false"


def boot_enabled():
    value = call(':local e [/container/envs/find where list="sota-sdk" and key="SOTA_AUTOSTART"]; '
                 ':if ([:len $e]=0) do={:put "1"} else={:put [/container/envs/get $e value]}')
    if value not in ("0", "1"):
        raise RuntimeError("invalid installed SOTA_AUTOSTART")
    return value == "1"


def status():
    return call(f':local id [/container/find where name="sota-sdk"]; :if ([:len $id]=0) do={{:put "missing"}} else={{:if ([/container/get $id running]) do={{:put "running"}} else={{:if ([/container/get $id stopped]) do={{:put "stopped"}} else={{:put "transition"}}}}}}')


def policy_default():
    source_list = call(f":put [/ip/firewall/mangle/get {MARK_SELECTOR} src-address-list]")
    if source_list not in (OVERRIDE, "!" + OVERRIDE):
        raise RuntimeError("unexpected SDK routing policy")
    return source_list.startswith("!")


def runtime_enabled():
    base = policy_default()
    entry = call(f":put [/ip/firewall/address-list/find where list=\"{OVERRIDE}\" and address={CLIENT}]")
    return base != bool(entry)


def set_policy(enabled):
    # A dynamic address-list entry with no timer lasts until reboot. Neither
    # native autostart nor the mangle rule is modified by a runtime command.
    need_entry = enabled != policy_default()
    select = (f':local e [/ip/firewall/address-list/find where list="{OVERRIDE}" and address={CLIENT}]; '
              ':if ([:len $e]>0) do={:if (![/ip/firewall/address-list/get $e dynamic]) '
              'do={:error "SDK runtime override must be dynamic"}}; '
              ':global sotaSdkManual true; ')
    if need_entry:
        change = f':if ([:len $e]=0) do={{/ip/firewall/address-list/add list={OVERRIDE} address={CLIENT} dynamic=yes}}'
    else:
        change = ':if ([:len $e]>0) do={/ip/firewall/address-list/remove $e}'
    if call(select + change + '; :put "ok"') != "ok":
        raise RuntimeError("could not apply the runtime routing policy")


def set_enabled(enabled):
    set_policy(enabled)
    set_process(enabled)


def set_process(enabled):
    wanted = "running" if enabled else "stopped"
    action = "start" if enabled else "stop"
    # A previous interrupted command may have left the process transitioning.
    state = status()
    if state == "transition":
        wait(lambda: status() in ("running", "stopped"), 65)
        state = status()
    if state == "missing":
        raise RuntimeError("SDK container is missing")
    if state != wanted:
        call(f"/container/{action} {SELECT}")
        wait(lambda: status() == wanted, 65)


def start():
    set_enabled(True)


def stop():
    set_enabled(False)


def deploy():
    if call(":put [/system identity get name]")!="sota-sdk": raise RuntimeError("dedicated SDK router required")
    env=configuration()
    arch="arm64" if call(":put [/system resource get architecture-name]")=="arm64" else "amd64"
    archive=ROOT/"build"/"mikrotik"/f"sota-routeros-{arch}.tar"
    digest=hashlib.sha256(archive.read_bytes()).hexdigest()
    enabled = env["SOTA_AUTOSTART"] == "1"
    scheduled = configure_boot()
    policy_changed = configure_network(default_vpn=scheduled or enabled)
    exists=bool(call(':put [/container/find where name="sota-sdk"]'))
    tag="sota-sdk-"+digest[:16]
    upper = f"{RAM}/{tag}"
    replace_image = exists and (
        call(f":put [/container/get {SELECT} comment]") != tag
        or call(f":put [/container/get {SELECT} root-dir]").strip("/") != upper
        or call(f":put [/container/get {SELECT} layer-dir]").strip("/") != LAYERS
    )
    change_env = not same_environment(env)
    logging="yes" if os.getenv("SOTA_DEBUG")=="1" else "no"
    importing = not exists or replace_image
    prepare_ram_disk()
    stage = f"{RAM}/sdk-image.tar"
    try:
        if importing:
            # Discard only an interrupted transfer in our own RAM disk.
            call(f'/file/remove [find where name="{stage}"]')
            if int(call(f':put [/disk/get [find where slot="{RAM}"] free]')) < archive.stat().st_size:
                raise RuntimeError("insufficient RAM disk space for the OCI archive")
            with share(archive) as url:
                call(f'/tool fetch url="{url}" dst-path={stage}',timeout=400)
        if exists and (replace_image or change_env):
            set_process(False)  # Leave the client's saved routing policy intact.
        if change_env:
            upload_env(env)
        if replace_image:
            call("/container/remove "+SELECT)
            wait(lambda: not call(':put [/container/find where name="sota-sdk"]'))
        if importing:
            call(f"/container/add file={stage} interface=sota-veth name=sota-sdk envlist=sota-sdk root-dir={upper} layer-dir={LAYERS} dns=10.0.2.3 shm-size=16M tmpfs=/run/sota-core:256M:0700 logging={logging} start-on-boot=no comment={tag}")
            wait(lambda: status()=="stopped",160)
        elif call(f":put [/container/get {SELECT} logging]") != ("true" if logging=="yes" else "false"):
            call("/container/set "+SELECT+" logging="+logging)
    finally:
        if importing:
            call(f'/file/remove [find where name="{stage}"]')
    # With no startup scheduler, compile the env default into the native boot
    # flag and the empty-list policy once, when applying the configuration.
    native = enabled and not scheduled
    if call(f":put [/container/get {SELECT} start-on-boot]") != str(native).lower():
        call(f"/container/set {SELECT} start-on-boot={'yes' if native else 'no'}")
    if importing or change_env or policy_changed:
        set_policy(enabled)
    set_process(runtime_enabled())
    print("Container configured, runtime state: " + status(), flush=True)


if __name__=="__main__":
    import argparse
    parser=argparse.ArgumentParser()
    parser.add_argument("operation",choices=("deploy","start","stop","status"))
    args=parser.parse_args()
    os.umask(0o077)
    if args.operation=="status": print(status())
    else:
        with (LAB / "deployment.lock").open("a") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            {"deploy":deploy,"start":start,"stop":stop}[args.operation]()
