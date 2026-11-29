"""Check the installed RouterOS dialog over a real SSH terminal using fixture keys."""
import io
import os
import subprocess
from pexpect.fdpexpect import fdspawn

from router import call, ssh_command


def check_key_dialog():
    entry = '[find where list="sota-vpn-env" and key="SOTA_ACCESS_KEY"]'
    current = lambda: call(":put [/container/envs/get " + entry + " value]")
    original = "ci-fixture"
    replacement = 'fixture-"$key\\2'
    if current() != original:
        raise RuntimeError("requires an installation with the disposable fixture key")

    def dialog(typed, confirmation, expected):
        args = ssh_command(reuse=False)
        args[1] = "-tt"
        args[-1] = "admin+ct@127.0.0.1"
        proc = subprocess.Popen(args, env=dict(os.environ, TERM="dumb"), stdin=subprocess.PIPE,
                                stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)
        terminal = fdspawn(proc.stdout, encoding="utf-8", codec_errors="replace", timeout=45)
        output = io.StringIO()
        terminal.logfile_read = output
        def send(text):
            proc.stdin.write(text.encode())
            proc.stdin.flush()
        try:
            terminal.expect(r"\[admin@[^\]]+\][^>\r\n]*>")
            send("/system/script/run sota-reconfigure\r")
            for label in ("Server ID (auto/number)", "Protocol (auto/vless/hysteria2)", "Start on boot (0/1)"):
                terminal.expect_exact(label)
                send("\r")
            terminal.expect_exact("New subscription key (hidden, Enter to keep):")
            send(typed+"\r")
            if confirmation:
                terminal.expect_exact("Subscription key will be replaced")
                terminal.expect_exact("Save changes?")
                send(confirmation+"\r")
            terminal.expect_exact(expected)
            for key in (original, replacement):
                if key in output.getvalue():
                    raise AssertionError("terminal exposed a fixture subscription key")
        finally:
            proc.kill()
            proc.wait()
            proc.stdin.close()
            proc.stdout.close()

    dialog("", None, "No changes")
    dialog(replacement, "n", "Cancelled")
    assert current() == original
    dialog(replacement + "x\x7f", "y", "Saved.")
    assert current() == replacement
    dialog(replacement, None, "No changes")
    dialog(original, "y", "Saved.")
    assert current() == original
    print("PASS hidden subscription key input, Enter, cancel, confirmation and backspace",flush=True)


if __name__ == "__main__":
    check_key_dialog()
