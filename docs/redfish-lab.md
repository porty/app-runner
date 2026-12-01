# Redfish lab: a VM that stands in for a Supermicro server

App Runner can make a VM look enough like a Supermicro bare-metal server (BMC firmware 01.07.08.01, Redfish 1.22.2) for a provisioning agent's Redfish, virtual media, install, and wipe code to run against it unchanged. Three pieces make this work:

- **NVMe disks with serials.** A disk can attach to an NVMe controller with a chosen serial. The guest sees it in `/sys/class/nvme/*/serial`, `nvme list`, and `/dev/disk/by-id/nvme-QEMU_NVMe_Ctrl_<serial>`. Disks are still virtio by default.
- **CD-ROM media streamed from a URL.** A CD-ROM can hold an `http(s)://` URL instead of an ISO from `iso/`. QEMU's curl block driver reads it on demand as read-only raw data, the way a BMC streams virtual media.
- **A Redfish subset on the virtual BMC.** Every VM with IPMI enabled also serves Redfish over HTTPS on the same BMC address (TCP 443), using the same credentials.

## What is emulated

| Path | Methods | Notes |
|---|---|---|
| `/redfish`, `/redfish/v1` | GET | No credentials needed, as Redfish requires. `Vendor: Supermicro`, `RedfishVersion: 1.22.2` |
| `/redfish/v1/Systems`, `/Systems/1` | GET, PATCH | `PowerState`, and `Boot` is writable. Only the three override properties can be patched |
| `/Systems/1/Actions/ComputerSystem.Reset` | POST | `On`, `ForceOff`, `GracefulShutdown`, `GracefulRestart`, `ForceRestart`, `PowerCycle`, `FullPowerCycle`, `Nmi`, `ForceOn` |
| `/Systems/1/ResetActionInfo` | GET | |
| `/redfish/v1/Managers`, `/Managers/1` | GET | `FirmwareVersion: 01.07.08.01` |
| `/Managers/1/VirtualMedia`, `/VirtualMedia/VirtualMedia{1,2,3}` | GET | |
| `.../VirtualMediaN/Actions/VirtualMedia.InsertMedia`, `.../VirtualMedia.EjectMedia` | POST | `InsertMediaActionInfo` too |
| `/Managers/1/HostInterfaces`, `/HostInterfaces/1` | GET | Read-only, set from config |
| `/Managers/1/Oem/Supermicro/KCSInterface` | GET | Read-only, set from config |

Every other path returns 404. Authentication is HTTP Basic with the BMC's IPMI user. A missing or wrong login gets 401 with a `WWW-Authenticate: Basic` challenge. A known path with the wrong method gets 405 with `Allow`. Invalid input gets 400 with a standard Redfish `error` body (`Base.1.18.*` message IDs, with `@Message.ExtendedInfo`). Successful actions and PATCHes return 200 with a `Base.1.18.Success` message. Resources carry `@odata.id`, `@odata.type`, `@odata.etag`, and an `ETag` header. PATCH honours `If-Match` when it is sent (412 when stale) but does not require it.

The HTTPS certificate is self-signed. It is generated on first start and kept in `state/redfish-tls.pem` (mode 0600), so it stays the same across restarts. Clients need `-k` or the equivalent, as with most BMCs. The port is `redfish.port` (or `-redfish-port`). Binding it needs the same `CAP_NET_BIND_SERVICE` as IPMI's UDP 623. If the port can't be bound, the BMC keeps serving IPMI and shows the Redfish error in its status.

### Virtual media

Slot `VirtualMediaN` is the VM's Nth CD-ROM drive. Give the VM one empty CD-ROM per slot you plan to use. Inserting into a slot that has no drive behind it returns 400 `ActionNotSupported`.

`InsertMedia` accepts these properties:

- `Image` (required): an `http://` or `https://` URL with no credentials.
- `TransferProtocolType`: `HTTP` or `HTTPS`, matching the URL's scheme.
- `TransferMethod`: `Stream`.
- `Inserted` and `WriteProtected`: `true` if present.
- `UserName` and `Password`: must be empty or `null`.

Before anything changes, App Runner checks the URL with a byte-range request. A 404, a refused connection, or a server without range support (for example `python3 -m http.server`) fails the insert with a 400 that names the cause. On a running VM, the image is opened with `blockdev-add` and moved into the drive with the tray and medium QMP commands. QEMU's own fetch errors are reported the same way. Certificates are not verified (the slot reports `VerifyCertificate: false`).

#### QEMU's curl driver loses read completions

With QEMU 10.2.1 (Ubuntu `1:10.2.1+ds-1ubuntu3.3`) and libcurl 8.18.0, booting the Ubuntu 24.04.5 live-server ISO from an HTTP URL hangs intermittently. It typically stops after about 100–500 MiB, in early boot ("Timed out for waiting the udev queue being empty") or while starting services. The media server has answered every range request, and QEMU's HTTP connections sit idle with nothing queued, yet the guest's CD read never completes. The curl request timeout never fires, because curl considers the transfer finished.

The cause is a QEMU bug fixed upstream in commit `6f7b0a23a6ea` ("block/curl: fix concurrent completion handling", backported to 10.1.5). `curl_multi_check_completion` handled only the first finished transfer per wakeup, so when two reads completed together the second was never reported. The installed 10.2.1 package does not include that fix.

Two settings, both always applied, avoid it:

- **One command in flight per CD-ROM.** The virtio-scsi controller that every CD-ROM attaches to is `cmd_per_lun=1`. With one guest read outstanding, QEMU never has two transfers to complete together.
- **Explicit readahead and request timeout** on every curl node, at start (`-drive file.readahead=…,file.timeout=…`) and on live insertion (`blockdev-add`). With reads serialized, a 4 MiB readahead keeps streaming fast, and the timeout (QEMU's default is 5 s) turns a server that stops answering into guest I/O errors rather than a stall. Both are configurable:

  ```json
  "url_media": {"readahead_kib": 4096, "timeout_seconds": 30}
  ```

Tested with six standalone QEMU boots at a time, all streaming the same 3.8 GiB ISO from one local server:

| configuration | reached the installer |
|---|---|
| QEMU defaults (256 KiB readahead) | 0 of 2 |
| `readahead=4M` alone | 7 of 13 |
| `readahead=4M` + `cmd_per_lun=1` (what App Runner uses) | 11 of 11, in about 90 s, each reading about 2.2 GiB |

Readahead alone helps only because larger requests make simultaneous completions rarer. Once QEMU includes the upstream fix, `cmd_per_lun=1` can go. Larger readahead still makes streaming look less like a BMC, which fetches in smaller pieces.

A QEMU stuck like this may stop answering QMP and ignore SIGTERM. App Runner's force stop (`ForceOff`, `arcli vm stop --force`, the UI's force stop) sends SIGKILL, and a graceful stop with a deadline (`arcli vm stop --force-after`) now forces the VM off immediately if QMP cannot even deliver the shutdown request.

The same URL media is available outside Redfish: `arcli vm cdrom set VM CDROM_ID https://host/x.iso`, `--cdrom URL` on `vm create`, and the "Stream from URL" field in the web UI.

### Boot override

IPMI and Redfish share the boot override. `ipmitool chassis bootdev pxe|disk|cdrom` shows up in `Systems/1` `Boot`, and a Redfish PATCH changes what IPMI reports. `BootSourceOverrideTarget` advertises the real BMC's list (`None`, `Pxe`, `Floppy`, `Cd`, `Usb`, `Hdd`, `BiosSetup`, `UsbCd`, `Diags`, `UefiBootNext`). Only `None`, `Pxe`, `Hdd`, `Cd`, and `UsbCd` can be set; the others return 400. `Once` applies to the next power-on or BMC reset and then clears to `Disabled`/`None`. `Continuous` stays. The NVMe controllers take part in boot ordering exactly as virtio disks do.

### Host interface and KCS

These two resources report how the host OS could reach the BMC in-band. The agent's health check reads them, so they are set in `app-runner.json`. The default is "secured":

```json
"redfish": {
  "kcs_privilege": "Operator",
  "host_interface": {
    "interface_enabled": false,
    "credential_bootstrapping": {"enabled": false, "enable_after_reset": false, "role_id": "Administrator"}
  }
}
```

"Wide open" is the most permissive combination: Administrator over KCS and the host interface handing out Administrator credentials:

```json
"redfish": {
  "kcs_privilege": "Administrator",
  "host_interface": {
    "interface_enabled": true,
    "credential_bootstrapping": {"enabled": true, "enable_after_reset": true, "role_id": "Administrator"}
  }
}
```

`kcs_privilege` is one of `Administrator`, `Operator`, `User`, `Callback`, `Disabled`. The setting applies to every BMC and takes effect on restart. App Runner does not actually provide a host interface NIC or in-band IPMI. These resources only report what is configured.

## Deliberate quirks

- **`BootSourceOverrideMode` defaults to `Legacy`, and a `Cd`/`UsbCd` override only works with `UEFI`.** These VMs boot OVMF. A CD-ROM override requested with mode `Legacy` is accepted and read back, but the firmware boots as if no override were set. The mode persists after a `Once` override clears, as on the real BMC. (BIOS-firmware VMs are not affected.)

  This makes a client that forgets `"BootSourceOverrideMode": "UEFI"` boot the wrong thing, but only once the disks hold a bootable OS (any deploy after the first install). In that case the VM boots the old OS and a check like "the new host key answers" fails, as it would on hardware. **On blank disks the lab still ends up in the installer.** OVMF tries the disks and fails, then boots the inserted CD: first through the boot order, and when the CD is left out of the boot order (tried with `-boot strict=on`), through UEFI platform recovery, which boots any removable medium with `\EFI\BOOT\BOOTX64.EFI` after network boot times out. Whether the Supermicro firmware does the same with blank disks is unknown; check it in the supervised boot test. To catch the mistake on a fresh lab VM, look for the override having taken effect rather than for a failed install. OVMF logs `BdsDxe: failed to load ... NVMe` before `loading ... CD-ROM` in `state/vms/ID/serial.log` when the override was ignored.
- **A slot remembers its last image.** After `EjectMedia` the slot shows `Inserted: false` but keeps `Image`, `ImageName`, `TransferProtocolType: HTTP`, and `TransferMethod: Stream`, like `VirtualMedia1` in the probe.
- **Inserting over inserted media fails** with 409 `ResourceInUse`; eject first. Ejecting an empty slot succeeds.

## Differences from the real hardware

- **No GPUs**, and the processor, memory, and identifiers are the VM's. `SerialNumber` and `UUID` are made up from the VM ID.
- **`UsbCd` and `Cd` are the same device**, a SCSI CD-ROM on virtio-scsi. The target name is only remembered so it reads back as set. How the real firmware treats them differently is not modelled.
- **Streaming speed is not representative.** QEMU fetches over the host network with 256 KiB readahead, much faster than a BMC's ASPEED data path. Measure install time on the hardware.
- **The disk model is `QEMU NVMe Ctrl`**, so by-id names read `nvme-QEMU_NVMe_Ctrl_<serial>`. Match on the serial, not the model. NVMe enumeration order is not stable in the lab either: one run listed `nvme0` as the second disk created.
- **No sessions** (`SessionService`), accounts, roles, `Chassis`, BIOS settings, Secure Boot, `UefiBootNext`/`BootNext`, `Decommission`, or `Manager.Reset`. There is no per-account privilege model: the single BMC user can do everything.
- **IPMI requests without the EFI flag carry no mode.** `ipmitool chassis bootdev cdrom` keeps working on UEFI VMs as it always has, and Redfish then reports the mode as `Legacy`. Only a Redfish client that explicitly asks for `Legacy` gets the quirk. `options=efiboot` records `UEFI`.
- **Reset mapping:** `GracefulRestart` is a hard reset (QEMU has no ACPI reboot request). `PowerCycle`/`FullPowerCycle` force the VM off and start it again, or just start it if it is off. `GracefulRestart`, `ForceRestart`, and `Nmi` return 409 while the system is off. `On`/`ForceOn` on a running system and `ForceOff`/`GracefulShutdown` on a stopped one succeed without doing anything. `Nmi` uses QMP `inject-nmi`. `GracefulShutdown` presses the ACPI power button, so it only works with a guest that handles it, as on hardware. Alpine's live ISO, for one, ignores it.
- **Credentials for media** (`UserName`/`Password`) are rejected rather than passed to the media server.
- **Unreachable media blocks power-on.** QEMU cannot start with an inserted URL it cannot open, so powering on a VM whose media server has gone away fails with the reason. Real hardware would power on and skip the media.

## Worked example

This runs on a host where App Runner has its usual capabilities (`make sudodev` or `setcap` as in the Makefile). It assumes a management bridge `mgmt0` with a subnet App Runner can place a BMC address in (here `10.77.0.0/24`), and an ISO server that supports range requests. Most do; `python3 -m http.server` doesn't. Any static server works, for example `caddy file-server --listen :8000 --root /srv/iso` or nginx.

Create a VM with three NVMe disks: a small OS disk and two equal data disks. qcow2 is sparse, so these take almost no space until written. Add one empty CD-ROM for `VirtualMedia1`, and give it a BMC:

```sh
bin/arcli vm create --name metal1 --cpus 2 --memory 4096 --firmware uefi \
  --disk 894,nvme,serial=LAB-OS-0001 \
  --disk 1788,nvme,serial=LAB-DATA-0001 \
  --disk 1788,nvme,serial=LAB-DATA-0002 \
  --cdrom "" --nic bridge:br0
bin/arcli vm ipmi metal1 --enabled --bridge mgmt0 --address 10.77.0.10 --username ADMIN --password lab-secret
```

Drive it through Redfish:

```sh
BMC=https://10.77.0.10; AUTH="-u ADMIN:lab-secret"

# Insert the installer, streamed from HTTP.
curl -sk $AUTH -H 'Content-Type: application/json' -X POST \
  $BMC/redfish/v1/Managers/1/VirtualMedia/VirtualMedia1/Actions/VirtualMedia.InsertMedia \
  -d '{"Image":"http://10.77.0.1:8000/ubuntu-24.04.3-live-server-amd64.iso",
       "TransferProtocolType":"HTTP","TransferMethod":"Stream","Inserted":true,"WriteProtected":true}'

# One-time boot from the virtual CD. Without "UEFI" the override is ignored.
curl -sk $AUTH -H 'Content-Type: application/json' -X PATCH $BMC/redfish/v1/Systems/1 \
  -d '{"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"UsbCd","BootSourceOverrideMode":"UEFI"}}'

# Power cycle (powers on if it is off).
curl -sk $AUTH -H 'Content-Type: application/json' -X POST \
  $BMC/redfish/v1/Systems/1/Actions/ComputerSystem.Reset -d '{"ResetType":"PowerCycle"}'

# The override has been consumed; the media stays inserted until ejected.
curl -sk $AUTH $BMC/redfish/v1/Systems/1 | jq '{PowerState, Boot: (.Boot | del(."BootSourceOverrideTarget@Redfish.AllowableValues"))}'
curl -sk $AUTH -H 'Content-Type: application/json' -X POST \
  $BMC/redfish/v1/Managers/1/VirtualMedia/VirtualMedia1/Actions/VirtualMedia.EjectMedia -d '{}'
```

In the guest, `ls -l /dev/disk/by-id/ | grep nvme-QEMU` lists `nvme-QEMU_NVMe_Ctrl_LAB-OS-0001`, `..._LAB-DATA-0001`, and `..._LAB-DATA-0002`. The serial console (`state/vms/ID/serial.log`) shows OVMF's `BdsDxe: loading Boot000N "UEFI QEMU QEMU CD-ROM"` for the virtual media boot.
