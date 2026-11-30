"""Install the browser downloads on a factory CHR without a provider subscription."""
import json
import os
from pathlib import Path
import subprocess
import sys

from router import LAB, call, wait
from test_clean_install import BOX, CASES, CLIENT_NS, ROUTER, empty, ns, run_download, upload

DNS_FIXTURE = "192.0.2.53"


def main(archive):
    if (LAB != Path("/var/lib/sota-ci-clean-chr") and not LAB.name.startswith("sota-clean-chr-cfg")) or call(":put [/system/identity/get name]") != "sota-sdk":
        raise RuntimeError("requires a newly bootstrapped disposable CI guest")
    assert call(":put [:len [/container/find]]") == "0"
    call("/interface/bridge/add name=bridge")
    call("/interface/bridge/port/add bridge=bridge interface=ether2")
    call('/ip/address/set [find where address="192.0.2.1/24"] interface=bridge')
    call("/ip/dns/set allow-remote-requests=yes")
    ns("ip", "addr", "add", DNS_FIXTURE+"/24", "dev", "lan0")
    call("/ip/dns/forwarders/add name=ci-user-dns dns-servers=10.0.2.3 verify-doh-cert=yes")
    call("/ip/firewall/filter/add chain=forward action=fasttrack-connection connection-state=established,related comment=base-fasttrack")
    call('/file/add name=keep.txt type=file contents="baseline"')
    call('/file/add name=ci-fallback type=directory')
    exercise(archive)
    interface_only(archive)
    assert call(':put [:len [/ip/dns/forwarders/find where name="ci-user-dns"]]') == "1"


def check_forwarded_queries():
    # The ordinary router DNS cannot return these fixture answers. Only the
    # forwarder installed by the browser points to this LAN resolver.
    records = [("chatgpt.com", "203.0.113.73", "sota-include"),
               ("new-edge.chatgpt.com", "203.0.113.76", "sota-include"),
               ("probe.example.com", "203.0.113.74", "sota-include"),
               ("www.example.com", "203.0.113.75", "sota-direct")]
    dns = subprocess.Popen(["ip", "netns", "exec", CLIENT_NS, "dnsmasq", "--keep-in-foreground",
                            "--conf-file=", "--pid-file=", "--no-resolv", "--no-hosts", "--bind-interfaces",
                            "--listen-address="+DNS_FIXTURE, "--local-ttl=120", "--log-queries", "--log-facility=-",
                            *["--host-record="+host+","+ip for host, ip, _ in records]])
    try:
        def answer(host, resolver):
            result = ns(sys.executable, str(Path(__file__).with_name("test_clean_install.py")), "dns", host, resolver)
            return json.loads(result)
        wait(lambda: answer(records[0][0], DNS_FIXTURE) == [records[0][1]], 15)
        for host, ip, target in records:
            print("Checking LAN DNS for", host, flush=True)
            wait(lambda: answer(host, ROUTER) == [ip], 25)
            other = "sota-direct" if target == "sota-include" else "sota-include"
            for name, count in [(target, "1"), (other, "0")]:
                assert call(f':put [:len [/ip/firewall/address-list/find where list="{name}" and address={ip} and dynamic=yes]]') == count, (host, name)
        print("PASS LAN DNS: explicit forwarder, exact name, wildcard and direct exception", flush=True)
    finally:
        dns.terminate()
        dns.wait(timeout=10)


def interface_only(archive):
    empty()
    upload(archive, "sota-routeros-arm64.tar")
    # These names can already belong to the administrator in manual routing mode.
    for name in ("sota-paused", "sota-include", "sota-direct"):
        call(f'/ip/firewall/address-list/add list={name} address=192.0.2.10 dynamic=yes')
    menus = ["/routing/table", "/routing/rule", "/ip/firewall/mangle", "/ip/firewall/filter",
             "/ip/firewall/nat", "/ip/firewall/address-list", "/ip/dns/static", "/ip/dns/forwarders"]
    def snapshot():
        return [call(f':put [:tostr [{menu}/find]]') for menu in menus]
    static_routes = ':put [:tostr [/ip/route/find where dynamic=no]]'
    before, routes = snapshot(), call(static_routes)
    run_download("interface", "check")
    run_download("interface", "install")
    try:
        call("/system/script/run sota-start")
        def in_container(command):
            return call('/container/shell '+BOX+' cmd="'+command+'" no-sh')
        wait(lambda: in_container("/sota status")=="waiting-for-server",120)
        assert snapshot()==before and call(static_routes)==routes
        assert "blackhole default" in in_container("/sbin/ip -4 route show table 21519")
        assert "172.29.63.2" in call("/system/script/run sota-status")
        # Make a deterministic endpoint inside the container. Only an explicit
        # administrator route should send this client probe to the container.
        probe = "198.18.0.77"
        in_container("/sbin/ip -4 address add "+probe+"/32 dev lo")
        call(f'/ip/route/add dst-address={probe}/32 gateway=172.29.63.2 comment=ci-manual-route')
        ns("ping","-c","2","-W","3",probe)
        call("/system/script/run sota-stop")
        wait(lambda: call(":put [/container/get "+BOX+" stopped]")=="true",90)
        call(':global sotaCfgManual; :set sotaCfgManual; :local boot [:parse [/system/scheduler/get [find where name="sota-on-boot"] on-event]]; $boot')
        assert snapshot()==before
    finally:
        assert "Sota removed" in call("/system/script/run sota-remove",timeout=120)
    assert snapshot()==before
    assert call(':put [:len [/ip/route/find where comment="ci-manual-route"]]')=="1"
    call('/ip/route/remove [find where comment="ci-manual-route"]')
    assert call(static_routes)==routes
    for name in ("sota-paused", "sota-include", "sota-direct"):
        call(f'/ip/firewall/address-list/remove [find where list="{name}"]')
    empty()
    print("PASS interface-only: explicit LAN route to the container, lifecycle and user rules preserved",flush=True)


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
            call('/ip/dns/set use-doh-server="https://resolver.test/dns-query" verify-doh-cert=yes')
        if case == "combined":
            call("/ip/dns/forwarders/add name=sota-dns dns-servers=10.0.2.3")
            assert "sota-dns already exists" in run_download(case, "check", success=False)
            call('/ip/dns/forwarders/remove [find where name="sota-dns"]')
            call("/ip/dns/set servers="+DNS_FIXTURE)
        run_download(case, "check")
        run_download(case, "install")
        try:
            if case == "combined":
                assert call(':put [:tostr [/ip/dns/forwarders/get [find where name="sota-dns"] dns-servers]]') == DNS_FIXTURE
                call('/ip/dns/set servers=10.0.2.3')
                check_forwarded_queries()
                assert call(':put [:len [/ip/dns/static/find where name="chatgpt.com" and match-subdomain=yes and forward-to="sota-dns"]]') == "1"
            else:
                fwd = '[/ip/dns/forwarders/find where name="sota-dns"]'
                assert call(f':put [:tostr [/ip/dns/forwarders/get {fwd} doh-servers]]') == "https://resolver.test/dns-query"
                # 7.24.6 omits the effective default yes from get/print.
                reference = '[/ip/dns/forwarders/find where name="ci-user-dns"]'
                assert call(f':put ([/ip/dns/forwarders/get {fwd} verify-doh-cert] = [/ip/dns/forwarders/get {reference} verify-doh-cert])') == "true"
                assert call(f':put [:len [/ip/dns/forwarders/get {fwd} dns-servers]]') == "0"
                call('/ip/dns/set use-doh-server=""')
            wait(lambda: call(':put [:len [/file/find where name="sota-routeros-arm64.tar"]]') == ("0" if case=="full" else "1"),30)
            # A saved installer contains its key. A user file with a similar name must survive.
            upload(CASES/case/"sota-install.rsc", "sota-install.rsc")
            if case=="full": call('/file/add name=sota-stop.rsc type=file contents="user script"')
            for name in ("start","stop","status","servers","reconfigure","update-core","import-core","remove"):
                assert call(f':put [:len [/system/script/find where name="sota-{name}" and comment="sota-configurator-v1"]]')=="1"
            if case=="full":
                from test_reconfigure import check_key_dialog
                check_key_dialog()
                assert call(':put ([/system/scheduler/get [find where name="sota-weekly-fallback"] interval] = 7d)')=="true"
                assert call(':put [/container/mounts/get [find where dst="/fallback"] mode]')=="ro"
                call("/system/script/run sota-weekly-fallback")
                assert not call('/file/print terse where name~"ci-fallback/sota-weekly"')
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
