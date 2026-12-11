# Deploys the Telegram bot (cmd/bot) to the VPS: build for Linux, copy, restart the systemd service.
SSH_USER ?= ubuntu
SSH_HOST ?= 194.110.54.239
SSH_PORT ?= 22
REMOTE_ROOT ?= /opt/tg-client-digest
SUDO ?= sudo

SERVICE_NAME = tg-digest-bot.service
BINARY_NAME = bot
BUILD_PKG = ./cmd/bot

LOCAL_BINARY = bin/$(BINARY_NAME)
REMOTE_BINARY = $(REMOTE_ROOT)/$(BINARY_NAME)
REMOTE_TEMP = $(REMOTE_BINARY).new

.PHONY: deploy build status logs restart

# Do not put commas in remote commands: they would break $(call ...).
REMOTE_CMD = set -e; $(SUDO) systemctl stop $(SERVICE_NAME); chmod 755 $(REMOTE_TEMP); mv -f $(REMOTE_TEMP) $(REMOTE_BINARY); $(SUDO) systemctl start $(SERVICE_NAME); sleep 2; $(SUDO) systemctl --no-pager --full --lines=30 status $(SERVICE_NAME) || true; if systemctl is-active --quiet $(SERVICE_NAME); then echo OK: $(SERVICE_NAME) is active; else echo FAILED: $(SERVICE_NAME) is not active; exit 1; fi
STATUS_CMD = $(SUDO) systemctl --no-pager --full --lines=30 status $(SERVICE_NAME)
LOGS_CMD = $(SUDO) journalctl -u $(SERVICE_NAME) -n 100 --no-pager
RESTART_CMD = $(SUDO) systemctl restart $(SERVICE_NAME)

ifeq ($(OS),Windows_NT)
SCP_DEPLOY = powershell.exe -NoProfile -Command "$$ErrorActionPreference='Stop'; $$exe=@((Join-Path $$env:SystemRoot 'Sysnative\OpenSSH\scp.exe'),(Join-Path $$env:SystemRoot 'System32\OpenSSH\scp.exe')) | Where-Object { Test-Path $$_ } | Select-Object -First 1; if (-not $$exe) { $$exe=(Get-Command scp.exe -ErrorAction Stop).Source }; & $$exe -P $(SSH_PORT) '$(LOCAL_BINARY)' '$(SSH_USER)@$(SSH_HOST):$(REMOTE_TEMP)'; if ($$LASTEXITCODE -ne 0) { exit $$LASTEXITCODE }"
define ssh_run
powershell.exe -NoProfile -Command "$$ErrorActionPreference='Stop'; $$exe=@((Join-Path $$env:SystemRoot 'Sysnative\OpenSSH\ssh.exe'),(Join-Path $$env:SystemRoot 'System32\OpenSSH\ssh.exe')) | Where-Object { Test-Path $$_ } | Select-Object -First 1; if (-not $$exe) { $$exe=(Get-Command ssh.exe -ErrorAction Stop).Source }; & $$exe -p $(SSH_PORT) '$(SSH_USER)@$(SSH_HOST)' '$(1)'; if ($$LASTEXITCODE -ne 0) { exit $$LASTEXITCODE }"
endef
BUILD_CMD = powershell.exe -NoProfile -Command "$$null = New-Item -ItemType Directory -Force bin; $$env:GOOS='linux'; $$env:GOARCH='amd64'; $$env:CGO_ENABLED='0'; go build -o $(LOCAL_BINARY) $(BUILD_PKG); exit $$LASTEXITCODE"
else
SCP_DEPLOY = scp -P $(SSH_PORT) "$(LOCAL_BINARY)" "$(SSH_USER)@$(SSH_HOST):$(REMOTE_TEMP)"
define ssh_run
ssh -p $(SSH_PORT) "$(SSH_USER)@$(SSH_HOST)" "$(1)"
endef
BUILD_CMD = mkdir -p bin && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o $(LOCAL_BINARY) $(BUILD_PKG)
endif

# make deploy   - build, upload and restart the bot
# make status   - show the service status on the server
# make logs     - show the last 100 log lines
# make restart  - restart the service without uploading
deploy: build
	$(SCP_DEPLOY)
	$(call ssh_run,$(REMOTE_CMD))

build:
	$(BUILD_CMD)

status:
	$(call ssh_run,$(STATUS_CMD))

logs:
	$(call ssh_run,$(LOGS_CMD))

restart:
	$(call ssh_run,$(RESTART_CMD))