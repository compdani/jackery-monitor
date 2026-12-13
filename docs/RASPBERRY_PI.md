# Raspberry Pi deployment (64-bit Linux)

Use a 64-bit Raspberry Pi OS installation and Docker Compose. From the repository:

```sh
docker compose up -d --build
```

The image builds natively for the host architecture, including linux/arm64,
with a static Go binary (`CGO_ENABLED=0`). For an arm64 image built elsewhere:

```sh
docker buildx build --platform linux/arm64 --target go-runtime --load -t jackery-monitor-go:local .
```

The dashboard listens on port 8123 (override JACKERY_HTTP_PORT). Data remains
in the jackery-data volume. Existing Python JSON configuration/history still
requires migration; retain a copy and the original encryption key. Compose
uses `/data/.jackery-creds.key`. Do not initialize a replacement key for
existing encrypted data.

BLE uses tinygo Bluetooth's Linux BlueZ D-Bus adapter, without cgo. Enable the
host's Bluetooth service and adapter; Compose exposes `/var/run/dbus` read-only.
The image uses the host BlueZ service rather than running bluetoothd. Fleet
and inspector mounting in the Go application is still pending: compiling the
adapter does not establish that BLE features are operational. Hardware testing
must be done separately by the owner.

Backups are local PocketBase ZIP archives. Remote SMB/rsync/SSH backup and
network discovery are retired. Local scheduling, retention, and setup restore
remain migration work. Preserve the encryption key separately until verified
key-inclusive backup/recovery is implemented. Do not remove volumes during
updates (`docker compose down -v` deletes persistent data).

## Summarizing old energy history

Months older than last month can be saved as permanent hourly and daily
summaries. Start with the dry run, which saves nothing and prints each month's
totals:

```sh
docker compose exec jackery-monitor /app/jackery archive-energy --dir=/data/pb_data
```

Add `--apply` to save the summaries and use them for those months. After that,
readings in those months can't be corrected. Nothing is deleted.

## Thinning Siseli and Delta readings

The Siseli inverter and EcoFlow Delta report every few seconds. The server now
stores about one reading a minute for them, carrying the average power since the
previous stored reading, so energy totals stay the same. Live status, rules and
controllers still see every reading.

Readings saved before that change can be condensed the same way, once. Make a
backup first, then start with the dry run. It checks every day and changes
nothing:

```sh
docker compose exec jackery-monitor /app/jackery thin-samples --dir=/data/pb_data
```

It leaves the last full day and today alone (`--keep-days`), and any day whose
rebuilt totals would move by more than 20 Wh or 0.5%. Add `--apply` to thin the
readings. Stored charts and totals aren't rewritten.

The database reuses the freed space, but the file only shrinks after a vacuum.
That needs the app stopped and free disk about the size of the database, so
run the apply step this way instead:

```sh
docker compose stop jackery-monitor
docker compose run --rm jackery-monitor thin-samples --apply --vacuum --dir=/data/pb_data
docker compose start jackery-monitor
```
