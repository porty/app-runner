# App Runner

App Runner is a local control plane for running and managing virtual machines on a Linux host. It brings VM lifecycle, storage, console access, host networking, guest network services, and virtual IPMI into one browser-based interface.

The project is intended for a single operator who wants direct control of QEMU/KVM workloads without adopting a clustered virtualisation platform. It suits development hosts, labs, and small self-contained environments where the host is part of the system being managed and where transparent, local state is preferable to a separate database or collection of services.

App Runner is useful when VM management extends beyond starting a QEMU process. It keeps persistent VM definitions, exposes guest consoles without opening QEMU's VNC service to the network, reports whether the host is correctly prepared for bridge networking, and can manage the runtime network services needed by isolated or routed guest networks. Optional virtual BMC endpoints allow existing IPMI-aware tools to control managed VMs.

Its scope is deliberately smaller than infrastructure platforms such as Proxmox or cloud orchestration systems. App Runner is single-host and single-user, has no authentication boundary of its own, and currently manages x86-64 QEMU/KVM virtual machines only. Containers and other virtual-machine backends remain part of the broader project direction rather than the current implementation.

Some operations modify live host networking and therefore require elevated operating-system capabilities. Those changes are designed for an operator working locally: risky network mutations are temporary until confirmed, and managed DHCP, DNS, and NAT follow the workloads that need them. App Runner does not replace the host's persistent network manager.

The `app-runner` server executable contains both the management service and web interface. The companion `arcli` executable controls that same JSON Twirp API, making it suitable for scripts and terminals. Everything lives on the local filesystem under four directories relative to the working directory: `iso/` (installer ISOs and cloud images), `disk/` (VM disk images), `state/` (VM definitions, DHCP leases, firmware variables, generated cloud-init media, serial console logs, and recovery records), and `run/` (QMP, VNC, and serial sockets). Only `iso/` and `disk/` are exposed as browsable storage.

`make build` creates both binaries in `bin/`. By default the CLI connects to `http://127.0.0.1:8080`; use `--server` to target another listener:

```
bin/arcli vm list
bin/arcli --server http://host:8080 storage list
bin/arcli vm start vm-id
bin/arcli net status
```

`argui` is a Qt 6 desktop client for the same API, built separately with `make argui` because it needs cgo, the Qt 6 development packages, and QTermWidget 6 (`qt6-base-dev` and `libqtermwidget6-2-dev` on Debian and Ubuntu). It follows KDE conventions: a places sidebar for machines, bridges, storage roots, and cloud-init templates; a New Machine assistant; a settings dialog per machine; a console window per running machine with display and serial tabs that use plain HTTP upgrades rather than websockets; and Configure Bridge, DHCP lease, and storage upload dialogs. `bin/argui --server http://host:8080` targets another server, `--view storage:iso` opens at a place, and Settings → Auto Update chooses the refresh cadence.

Run `arcli --help` for its command groups. Successful commands write a table by default; pass `-o json` or `-o yaml` so their results can be piped to other tools. VM operations accept an ID or a name, `arcli vm address --wait 2m NAME` waits for a bridged VM's DHCP lease, and `arcli net leases BRIDGE` lists a bridge's leases. `arcli net bridge configure BRIDGE --dhcp [--nat] [--dns] [--auto-dns]` manages a bridge's guest network services; NAT and DNS stay off unless requested. `arcli net bridge configure BRIDGE --gateway-only --cidr CIDR [--nat]` instead gives the bridge only the range's first address as a gateway, with optional NAT, for networks where another DHCP server such as a provisioning service's serves guests; virtual BMC addresses can still be placed in that range. `arcli vm stop --force-after 60s NAME` asks the guest to shut down and forces it off if it is still running afterwards.

A virtual machine has zero or more disks, CD-ROM drives, and network interfaces; nothing is implied. `arcli vm create --name NAME --disk 20 --cdrom installer.iso --nic bridge:br0` creates a conventional installer VM, while `--disk 40:ubuntu.img` creates a linked overlay of a cloud image. Devices are managed afterwards with `arcli vm disk|cdrom|nic`.

Cloud-init support uses `xorriso` to generate per-VM NoCloud ISO images. The binary defaults to `xorriso` and can be changed with the `xorriso_binary` configuration setting or `-xorriso` command-line flag. Reusable user-data templates are stored privately in `state/cloud-init-templates.json`.

Every VM also has an emulated COM1 serial console. Linux cloud images commonly use it automatically; an installed Linux guest may need `console=tty0 console=ttyS0,115200n8` on its kernel command line and `serial-getty@ttyS0.service` enabled. App Runner keeps the graphical console available alongside serial, replays up to 1 MiB of serial output from the beginning of each run to a newly attached client, and permits one interactive serial client at a time. All serial output is also appended to `state/vms/VM-ID/serial.log`, which survives App Runner restarts; each VM start begins a new log and keeps the three earlier logs as `serial.log.1` (newest) to `serial.log.3`. A log that reaches 16 MiB is rotated the same way, so a VM keeps at most 64 MiB of serial logs. Logging never slows the console: if the disk falls behind, output is dropped from the log only and the gap is noted in it.

QCow2 cloud images can currently be stored in `iso/` with an `.img` or `.qcow2` extension. Disks created from them are linked qcow2 overlays, so the backing image must remain in place; such VMs default to UEFI firmware with a per-VM OVMF variable store. Common OVMF locations are detected automatically; `uefi_code_path` and `uefi_vars_path` override them when needed.

Disks are virtio by default. `--disk 960,nvme,serial=OS-0001` attaches an NVMe disk whose serial the guest sees in `/dev/disk/by-id`. CD-ROM media can also be an `http(s)://` URL, which QEMU streams on demand from any server that supports range requests. A virtual BMC serves a Redfish subset over HTTPS on its address next to IPMI, modelled on a Supermicro BMC, so bare-metal provisioning code can run against a VM. [Redfish lab](docs/redfish-lab.md) covers what it emulates, its deliberate quirks, and a worked example.

See [Architectural decisions](docs/architecture-decisions.md) for the constraints and tradeoffs that shape the project.
