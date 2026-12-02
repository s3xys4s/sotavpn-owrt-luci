//go:build !entware

package main

const entwareBuild = false
const routerConfig = "/etc/sota/"
const routeRuntime = "/var/run/sota/"
const policyTool = "/usr/libexec/sota-policy"
const serviceTool = "/etc/init.d/sota"
