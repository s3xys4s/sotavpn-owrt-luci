"""Install the browser downloads on a factory CHR without a provider subscription."""
import os
from pathlib import Path
import subprocess
import sys

from router import LAB, call, wait
from test_clean_install import BOX, CASES, CLIENT_NS, empty, run_download, upload


def main(archive):
    if (LAB != Path("/var/lib/sota-ci-clean-chr") and not LAB.name.startswith("sota-clean-chr-cfg")) or call(":put [/system/identity/get name]") != "sota-sdk":
        raise RuntimeError("requires a newly bootstrapped disposable CI guest")
    assert call(":put [:len [/container/find]]") == "0"
    call("/interface/bridge/add name=bridge")
    call("/interface/bridge/port/add bridge=bridge interface=ether2")
    call('/ip/address/set [find where address="192.0.2.1/24"] interface=bridge')
    call("/ip/dns/set allow-remote-requests=yes")
    call("/ip/firewall/filter/add chain=forward action=fasttrack-connection connection-state=established,related comment=base-fasttrack")
    call('/file/add name=keep.txt type=file contents="baseline"')
    exercise(archive)


def exercise(archive):
    wait(lambda: subprocess.run(["ip","netns","exec",CLIENT_NS,"ping","-c","1","-W","1","192.0.2.1"],
                                stdout=subprocess.DEVNULL).returncode==0,75)
    counter = ':put [/ip/firewall/mangle/get [find where chain="sota-policy" and action=mark-routing] packets]'
    ingress = ':put [/ip/firewall/mangle/get [find where chain="prerouting" and jump-target="sota-policy"] packets]'
    for case in ("full", "combined"):
        empty()
        upload(archive, "sota-routeros-arm64.tar")
        call('/file/add name=sota-vpn-layers type=directory')
        run_download(case, "check", success=False)
        assert call(':put [:len [/system/script/find where name="sota-install-owner"]]') == "0"
        call('/file/remove [find where name="sota-vpn-layers"]')
        if case=="full":
            call('/ip/address/add address=198.18.7.1/24 interface=bridge comment=ci-extra-subnet')
            assert "Multiple IPv4 subnets" in run_download(case, "check", success=False)
            assert call(':put [:len [/system/script/find where name="sota-install-owner"]]') == "0"
            call('/ip/address/remove [find where comment="ci-extra-subnet"]')
        run_download(case, "check")
        run_download(case, "install")
        try:
            wait(lambda: call(':put [:len [/file/find where name="sota-routeros-arm64.tar"]]') == ("0" if case=="full" else "1"),30)
            # A saved installer contains its key. A user file with a similar name must survive.
            upload(CASES/case/"sota-install.rsc", "sota-install.rsc")
            if case=="full": call('/file/add name=sota-stop.rsc type=file contents="user script"')
            for name in ("start","stop","status","servers","reconfigure","remove"):
                assert call(f':put [:len [/system/script/find where name="sota-{name}" and comment="sota-configurator-v1"]]')=="1"
            subnet=call(':put [/container/envs/get [find where list="sota-vpn-env" and key="SOTA_LAN_CIDR"] value]')
            assert subnet==("192.0.2.0/24" if case=="full" else "192.0.2.10/32"), subnet
            call("/system/script/run sota-start")
            wait(lambda: call(":put [/container/get " + BOX + " running]") == "true", 120)
            assert call(':put [:len [/ip/firewall/address-list/find where list="sota-paused"]]') == "1"
            assert "Container running:" in call("/system/script/run sota-status")
            if case == "combined":
                # The catalog process is already running. A nonempty server ID
                # exercises routing recovery without starting a provider session.
                server = '[/container/envs/find where list="sota-vpn-env" and key="SOTA_SERVER_ID"]'
                autostart = '[/container/envs/find where list="sota-vpn-env" and key="SOTA_AUTOSTART"]'
                scheduler = ':global sotaCfgManual; :set sotaCfgManual; :local boot [:parse [/system/scheduler/get [find where name="sota-on-boot"] on-event]]; $boot'
                assert call(':put [/file/get [find where name="sota-work/manual-mode"] contents]') == "start"
                call('/container/envs/set ' + server + ' value="13"')
                call(scheduler)
                assert call(':put [:len [/ip/firewall/address-list/find where list="sota-paused"]]') == "0"
                call('/container/envs/set ' + server + ' value=""')
            call("/system/script/run sota-stop")
            wait(lambda: call(":put [/container/get " + BOX + " stopped]") == "true", 90)
            if case == "combined":
                assert call(':put [/file/get [find where name="sota-work/manual-mode"] contents]') == "stop"
                call('/container/envs/set ' + autostart + ' value="1"')
                call(scheduler)
                assert call(":put [/container/get " + BOX + " stopped]") == "true"
                assert call(':put [:len [/ip/firewall/address-list/find where list="sota-paused"]]') == "1"
                call('/container/envs/set ' + autostart + ' value="0"')
            # Deliberately arm the installed mangle policy with the fixture container
            # stopped. Counters measure router classification without contacting Sota.
            call('/ip/firewall/address-list/remove [find where list="sota-paused" and dynamic=yes]')
            if case=="combined":
                assert call(':put [:len [/ip/dns/static/find where name="chatgpt.com" and address-list="sota-include"]]') == "1"
                assert call(':put [:len [/ip/firewall/address-list/find where list="sota-include" and address=91.108.56.0/22]]') == "1"
            for ip, marked in (("1.1.1.1", True), ("198.51.100.47", case=="full")):
                before=int(call(counter))
                before_input=int(call(ingress))
                subprocess.run(["ip","netns","exec",CLIENT_NS,"ping","-c","3","-i","0.35","-W","1",ip],
                               stdout=subprocess.DEVNULL, check=False)
                wait(lambda: int(call(ingress))>before_input,12)
                if marked: wait(lambda: int(call(counter))>before,12)
                assert (int(call(counter))>before)==marked, (case,ip,marked)
        finally:
            assert "Sota removed" in call("/system/script/run sota-remove",timeout=120)
        empty()
        wait(lambda: call(':put [:len [/file/find where name="sota-install.rsc"]]') == "0",30)
        assert call(':put [/file/get [find where name="sota-stop.rsc"] contents]') == "user script"
        assert call(':put [/file/get [find where name="keep.txt"] contents]') == "baseline"
        print("PASS factory CHR:",case,"install, start/stop, routing, full uninstall",flush=True)


if __name__=="__main__":
    os.umask(0o077)
    main(Path(sys.argv[1]))
