#!/bin/sh
# NDM serializes these callbacks. Never start the VPN or contact its provider here.
[ -e /tmp/sota-entware/policy-owned ] && [ ! -e /tmp/sota-entware/stopping ] || exit 0
exec /opt/libexec/sota/policy hook
