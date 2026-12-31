# systemd deployment for gramsrv

These files are the hardened host units and journald cap used by
`gramsrvctl`. Install them on a host whose install tree lives in
`/opt/gramsrv`:

```sh
# ReadWritePaths targets must exist before systemd starts the units.
install -d -m0755 /opt/gramsrv/data
if [ ! -f /opt/gramsrv/.env ]; then
  install -m0600 /opt/gramsrv/.env.example /opt/gramsrv/.env
fi

install -Dm0644 deploy/systemd/gramsrv.service /etc/systemd/system/gramsrv.service
install -Dm0644 deploy/systemd/gramsrv-admin.service /etc/systemd/system/gramsrv-admin.service
install -Dm0644 deploy/systemd/journald.conf.d/gramsrv.conf /etc/systemd/journald.conf.d/gramsrv.conf
install -Dm0755 scripts/gramsrvctl.sh /usr/local/bin/gramsrvctl

systemctl daemon-reload
systemctl restart systemd-journald
systemctl enable --now gramsrv.service gramsrv-admin.service
```

If `TELESRV_IDENTITY_DIR` points outside `/opt/gramsrv/data`, add that
directory to `ReadWritePaths` in `gramsrv-admin.service` as well.

Recommended `.env` logging settings for a systemd host:

```env
TELESRV_LOG_LEVEL=info
TELESRV_LOG_FORMAT=journald
```

The unit already defaults `TELESRV_LOG_FORMAT=journald` when `.env` does not
set it; an explicit `.env` value overrides the unit default. `journald` mode
drops the process-local timestamp (journald already records one), writes a
compact one-line `<PRIORITY>LEVEL component caller message {...}` entry (the
leading syslog priority lets `journalctl -p` and `gramsrvctl logs --level` /
`errors` filter correctly), and keeps warning/error deduplication enabled.
`console` and `json` are also available.

Notes:

- `gramsrv.service` uses `Type=notify`; the binary sends `READY=1` once the
  MTProto listener is serving. If you roll back to an older binary that does
  not send `sd_notify`, you must switch the unit back to `Type=simple` (for
  example with a drop-in) before restarting or deploying: systemd waits for
  `READY=1` until `TimeoutStartSec` under `Type=notify`, and `gramsrvctl
  deploy`/`restart` cannot bypass that wait.
- The service units assume `docker.service` starts the Postgres/Redis
  containers. On a reboot `telesrv` retries Postgres/Redis connections for up
  to 30 seconds before failing, so a slow container start does not cause a
  failed restart. Once Postgres connects, schema migrations get a separate
  10-minute budget (and the unit allows `TimeoutStartSec=15min` for them), so
  a large index build or backfill is not cut off by the 30-second startup
  wait.
- `ReadWritePaths=/opt/gramsrv/data` lets the server write blobs, the RSA key,
  wallet state and seed state while leaving the binaries and `.env` read-only.
  `gramsrv-admin.service` may write only `/opt/gramsrv/.env`.
- `gramsrvctl` is a thin bash wrapper around `systemctl`/`journalctl`; it does
  not replace them. See `gramsrvctl help` for the command list.
