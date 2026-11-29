# RouterOS container development SDK. OpenWrt recipes remain under openwrt/.
.PHONY: build package test-core-boot lab-up deploy test measure-writes lab-down start stop status
PYTHON ?= python3
build:
	$(PYTHON) mikrotik/build.py
package: build
	$(PYTHON) mikrotik/package.py
test-core-boot:
	$(PYTHON) mikrotik/test_core_boot.py
lab-up:
	sh mikrotik/lab-vm.sh up
	$(PYTHON) mikrotik/router.py prepare
deploy start stop status:
	$(PYTHON) mikrotik/deploy.py $@
test:
	$(PYTHON) mikrotik/test_lab.py
measure-writes:
	$(PYTHON) mikrotik/measure_writes.py --require-zero
lab-down:
	$(PYTHON) mikrotik/router.py shutdown
	sh mikrotik/lab-vm.sh down
