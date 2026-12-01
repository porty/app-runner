// Package qemu launches and controls QEMU/KVM processes for the VM
// manager and speaks QMP to them.
package qemu

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/roflware/app-runner/internal/config"
	"github.com/roflware/app-runner/internal/fsutil"
	"github.com/roflware/app-runner/internal/serialconsole"
	"github.com/roflware/app-runner/internal/vm"
)

type Hypervisor struct {
	settings config.Config
	serial   *serialconsole.Hub
}

func New(settings config.Config, serial *serialconsole.Hub) *Hypervisor {
	return &Hypervisor{settings: settings, serial: serial}
}

func (q *Hypervisor) CreateDisk(ctx context.Context, path string, sizeGiB uint32) error {
	command := exec.CommandContext(ctx, q.settings.QEMUImgBinary, "create", "-f", "qcow2", path, fmt.Sprintf("%dG", sizeGiB))
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w", string(output), err)
	}
	return nil
}

func (q *Hypervisor) CreateLinkedDisk(ctx context.Context, path, backingPath string, sizeGiB uint32) error {
	infoCommand := exec.CommandContext(ctx, q.settings.QEMUImgBinary, "info", "--output=json", backingPath)
	output, err := infoCommand.CombinedOutput()
	if err != nil {
		return fmt.Errorf("inspect cloud image with %s: %s: %w", q.settings.QEMUImgBinary, string(output), err)
	}
	var info struct {
		Format      string `json:"format"`
		VirtualSize uint64 `json:"virtual-size"`
	}
	if err := json.Unmarshal(output, &info); err != nil {
		return fmt.Errorf("decode cloud image information: %w", err)
	}
	if info.Format != "qcow2" {
		return fmt.Errorf("cloud image format is %q; qcow2 is required", info.Format)
	}
	requestedSize := uint64(sizeGiB) << 30
	if requestedSize < info.VirtualSize {
		minimumGiB := (info.VirtualSize + (1 << 30) - 1) >> 30
		return fmt.Errorf("requested disk size is smaller than the cloud image; use at least %d GiB", minimumGiB)
	}
	command := exec.CommandContext(ctx, q.settings.QEMUImgBinary,
		"create", "-f", "qcow2", "-F", "qcow2", "-b", backingPath, path, fmt.Sprintf("%dG", sizeGiB),
	)
	output, err = command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("create linked qcow2 disk: %s: %w", string(output), err)
	}
	return nil
}

func (q *Hypervisor) Start(machine vm.VirtualMachine, onExit func(int, error)) (int, error) {
	for _, socket := range []string{q.qmpSocket(machine.ID), q.vncSocket(machine.ID), q.serialSocket(machine.ID)} {
		if err := fsutil.RemoveIfExists(socket); err != nil {
			return 0, fmt.Errorf("remove stale runtime socket: %w", err)
		}
	}

	// A console session can outlive its QEMU process when App Runner
	// resumed it after a restart; end it so it cannot connect to the new
	// process's socket before the new session does.
	q.serial.Stop(machine.ID)
	command := exec.Command(q.settings.QEMUBinary, q.arguments(machine)...)
	command.Stdout = os.Stdout
	// Keep the end of QEMU's error output so an early exit, such as
	// streamed media failing to open, reports its cause.
	stderr := &tailBuffer{limit: 4096}
	command.Stderr = io.MultiWriter(os.Stderr, stderr)
	if err := command.Start(); err != nil {
		return 0, err
	}
	if err := q.serial.Start(machine.ID); err != nil {
		_ = command.Process.Kill()
		_, _ = command.Process.Wait()
		for _, socket := range []string{q.qmpSocket(machine.ID), q.vncSocket(machine.ID), q.serialSocket(machine.ID)} {
			_ = fsutil.RemoveIfExists(socket)
		}
		return 0, fmt.Errorf("connect serial console: %w", err)
	}
	go func() {
		err := command.Wait()
		q.serial.Stop(machine.ID)
		for _, socket := range []string{q.qmpSocket(machine.ID), q.vncSocket(machine.ID), q.serialSocket(machine.ID)} {
			_ = fsutil.RemoveIfExists(socket)
		}
		if err != nil {
			if message := stderr.lastLine(); message != "" {
				err = fmt.Errorf("%w: %s", err, message)
			}
		}
		onExit(command.Process.Pid, err)
	}()
	return command.Process.Pid, nil
}

// tailBuffer keeps the last limit bytes written to it.
type tailBuffer struct {
	mu    sync.Mutex
	limit int
	data  []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = append(b.data, p...)
	if len(b.data) > b.limit {
		b.data = append([]byte(nil), b.data[len(b.data)-b.limit:]...)
	}
	return len(p), nil
}

// lastLine returns the last non-empty line written.
func (b *tailBuffer) lastLine() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	lines := strings.Split(strings.TrimSpace(string(b.data)), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// IsRunning reports whether the VM's recorded PID is still the QEMU process
// started for it. A live PID alone is not enough: after a host reboot, or
// once the kernel reuses the number, it can belong to an unrelated process,
// so the command line must reference this VM's QMP socket.
func (q *Hypervisor) IsRunning(machine vm.VirtualMachine) bool {
	return processServesQMPSocket(machine.PID, q.qmpSocket(machine.ID))
}

func processServesQMPSocket(pid int, socketPath string) bool {
	if pid <= 0 {
		return false
	}
	contents, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return false
	}
	marker := "unix:" + socketPath
	for _, argument := range strings.Split(string(contents), "\x00") {
		if strings.HasPrefix(argument, marker) {
			return true
		}
	}
	return false
}

func (q *Hypervisor) GracefulStop(machine vm.VirtualMachine) error {
	return executeQMP(q.qmpSocket(machine.ID), "system_powerdown")
}

func (q *Hypervisor) ForceStop(machine vm.VirtualMachine) error {
	if machine.PID <= 0 {
		return nil
	}
	err := syscall.Kill(machine.PID, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

// Reset hard-resets the VM and returns once QEMU has performed the reset,
// which system_reset only requests, so a boot order changed afterwards
// cannot apply to the boot the reset starts.
func (q *Hypervisor) Reset(machine vm.VirtualMachine) error {
	return executeQMPCommands(q.qmpSocket(machine.ID), []qmpCommand{{name: "system_reset"}}, "RESET")
}

// ChangeCDROMMedia swaps a running VM's CD-ROM media. A URL is opened as a
// new read-only raw node over QEMU's curl driver and inserted into the
// drive, so its image is fetched on demand; opening it fails, before the
// drive is touched, when the server cannot stream the image. Nodes App
// Runner added for earlier URLs are released once they leave the drive.
// InjectNMI raises a non-maskable interrupt, as a BMC's diagnostic
// interrupt does.
func (q *Hypervisor) InjectNMI(machine vm.VirtualMachine) error {
	return executeQMP(q.qmpSocket(machine.ID), "inject-nmi")
}

func (q *Hypervisor) ChangeCDROMMedia(machine vm.VirtualMachine, cdromID string, media vm.MediaSource) error {
	deviceID := q.cdromDeviceIDFor(machine, cdromID)
	if deviceID == "" {
		return errors.New("CD-ROM device was not found")
	}
	session, err := openQMP(q.qmpSocket(machine.ID), mediaChangeTimeout, "")
	if err != nil {
		return err
	}
	defer session.Close()
	previous, err := session.insertedNode(deviceID)
	if err != nil {
		return err
	}
	switch {
	case media.URL != "":
		err = session.insertURL(deviceID, q.curlBlockdev(media.URL))
	case media.Path != "":
		_, err = session.execute("blockdev-change-medium", map[string]any{
			"id": deviceID, "filename": media.Path, "format": "raw", "read-only-mode": "retain",
		})
	default:
		_, err = session.execute("eject", map[string]any{"id": deviceID, "force": true})
	}
	if err != nil {
		return err
	}
	if strings.HasPrefix(previous, urlMediaNodePrefix) {
		if _, err := session.execute("blockdev-del", map[string]any{"node-name": previous}); err != nil {
			slog.Warn("release streamed CD-ROM media", "vm", machine.Name, "node", previous, "error", err)
		}
	}
	return nil
}

// mediaChangeTimeout bounds a live media change, which for a URL includes
// QEMU's own requests to the media server.
const mediaChangeTimeout = 30 * time.Second

// urlMediaNodePrefix names the block nodes App Runner adds for media URLs on
// running VMs; nodes QEMU created from the command line are released with
// the drive's medium and never carry it.
const urlMediaNodePrefix = "urlmedia-"

var urlMediaNodeSequence atomic.Uint64

// insertURL opens a curl protocol node as a new raw node and moves it into
// the drive.
func (s *qmpSession) insertURL(deviceID string, file map[string]any) error {
	node := fmt.Sprintf("%s%s-%d", urlMediaNodePrefix, deviceID, urlMediaNodeSequence.Add(1))
	if _, err := s.execute("blockdev-add", map[string]any{
		"driver": "raw", "node-name": node, "read-only": true, "file": file,
	}); err != nil {
		return fmt.Errorf("open %s: %w", file["url"], err)
	}
	for _, command := range []qmpCommand{
		{"blockdev-open-tray", map[string]any{"id": deviceID, "force": true}},
		{"blockdev-remove-medium", map[string]any{"id": deviceID}},
		{"blockdev-insert-medium", map[string]any{"id": deviceID, "node-name": node}},
		{"blockdev-close-tray", map[string]any{"id": deviceID}},
	} {
		if _, err := s.execute(command.name, command.arguments); err != nil {
			_, _ = s.execute("blockdev-del", map[string]any{"node-name": node})
			return err
		}
	}
	return nil
}

// curlBlockdev is the protocol node for a media URL, with the configured
// readahead and request timeout (see config.URLMedia). Certificates are not
// verified, as a BMC's virtual media does not verify them.
func (q *Hypervisor) curlBlockdev(url string) map[string]any {
	media := q.settings.URLMedia
	node := map[string]any{"driver": urlScheme(url), "url": url, "readahead": media.ReadaheadBytes(), "timeout": media.TimeoutSeconds}
	if urlScheme(url) == "https" {
		node["sslverify"] = false
	}
	return node
}

func urlScheme(url string) string {
	if strings.HasPrefix(strings.ToLower(url), "https:") {
		return "https"
	}
	return "http"
}

// insertedNode returns the node name of the medium in a drive, or "" when it
// is empty.
func (s *qmpSession) insertedNode(deviceID string) (string, error) {
	raw, err := s.execute("query-block", nil)
	if err != nil {
		return "", err
	}
	var devices []struct {
		QDev     string `json:"qdev"`
		Inserted *struct {
			NodeName string `json:"node-name"`
		} `json:"inserted"`
	}
	if err := json.Unmarshal(raw, &devices); err != nil {
		return "", fmt.Errorf("decode query-block: %w", err)
	}
	for _, device := range devices {
		if device.QDev == deviceID || device.QDev == peripheralPath(deviceID) || strings.HasPrefix(device.QDev, peripheralPath(deviceID)+"/") {
			if device.Inserted == nil {
				return "", nil
			}
			return device.Inserted.NodeName, nil
		}
	}
	return "", nil
}

func (q *Hypervisor) arguments(machine vm.VirtualMachine) []string {
	arguments := []string{
		"-name", machine.Name,
		"-machine", "q35,accel=kvm",
		"-cpu", "host",
		"-smp", strconv.FormatUint(uint64(machine.CPUs), 10),
		"-m", strconv.FormatUint(uint64(machine.MemoryMiB), 10),
		"-nodefaults",
		"-no-user-config",
		"-display", "none",
		"-monitor", "none",
		"-chardev", "socket,id=serial0,path=" + q.serialSocket(machine.ID) + ",server=on,wait=on",
		"-serial", "chardev:serial0",
		"-device", "virtio-vga",
		"-device", "qemu-xhci,id=usb",
		"-device", "usb-kbd,bus=usb.0",
		"-device", "usb-tablet,bus=usb.0",
	}
	if machine.Firmware == vm.FirmwareUEFI {
		arguments = append(arguments,
			"-drive", "if=pflash,format=raw,unit=0,readonly=on,file="+q.settings.UEFICodePath,
			"-drive", "if=pflash,format=raw,unit=1,file="+q.settings.VMUEFIVarsPath(machine.ID),
		)
	}
	boot := bootIndexBases(machine)
	for diskIndex, disk := range machine.Disks {
		driveID := "disk" + strconv.Itoa(diskIndex)
		arguments = append(arguments,
			"-drive", "file="+q.settings.VMDiskPath(machine.ID, disk.ID)+",if=none,id="+driveID+",format=qcow2,cache=none",
			"-device", diskDevice(disk, driveID, diskIndex)+bootIndex(boot.disk+diskIndex),
		)
	}
	arguments = append(arguments, "-device", cdromController)
	for cdromIndex, cdrom := range machine.CDROMs {
		driveID := cdromDriveID(cdromIndex)
		deviceID := cdromDeviceID(cdromIndex)
		if cdrom.ISOName != "" || cdrom.URL != "" {
			arguments = append(arguments, "-drive", q.cdromDrive(cdrom, driveID))
			arguments = append(arguments, "-device", "scsi-cd,drive="+driveID+",bus=scsi0.0,id="+deviceID+bootIndex(boot.cdrom+cdromIndex))
		} else {
			arguments = append(arguments, "-device", "scsi-cd,id="+deviceID+",bus=scsi0.0"+bootIndex(boot.cdrom+cdromIndex))
		}
	}
	if machine.CloudInit.Enabled {
		arguments = append(arguments,
			"-drive", "file="+q.settings.CloudInitISOPath(machine.ID)+",if=none,id=cloudinit,media=cdrom,readonly=on",
			"-device", "scsi-cd,drive=cloudinit,bus=scsi0.0,id=cloudinitdev",
		)
	}
	arguments = append(arguments, "-boot", "menu=on")
	for nicIndex, nic := range machine.NICs {
		netdevID := "net" + strconv.Itoa(nicIndex)
		if nic.Mode == vm.NetworkModeBridge {
			arguments = append(arguments, "-netdev", "bridge,id="+netdevID+",br="+nic.BridgeName)
		} else {
			arguments = append(arguments, "-netdev", "user,id="+netdevID)
		}
		arguments = append(arguments, "-device", "virtio-net-pci,netdev="+netdevID+",mac="+nic.MACAddress+",id="+nicDeviceID(nicIndex)+bootIndex(boot.nic+nicIndex))
	}
	// Recent OVMF builds refuse to start their network stack, and so skip
	// PXE entirely, without an entropy source; hosts that do not expose
	// RDRAND to the guest need a virtio RNG for network boot to work.
	arguments = append(arguments,
		"-object", "rng-random,id=rng0,filename=/dev/urandom",
		"-device", "virtio-rng-pci,rng=rng0",
	)
	return append(arguments,
		"-qmp", "unix:"+q.qmpSocket(machine.ID)+",server=on,wait=off",
		"-vnc", "unix:"+q.vncSocket(machine.ID),
	)
}

// cdromController is the virtio-scsi controller every CD-ROM attaches to.
// It lets the guest queue one command per device at a time. QEMU's curl
// block driver before upstream commit 6f7b0a23a6ea ("block/curl: fix
// concurrent completion handling", in QEMU 10.1.5 and later releases, but
// not in 10.2.1) handles only one finished transfer per wakeup, so when
// two of a URL drive's reads complete together the other is never
// reported and the guest hangs. With one command in flight there is never
// a second transfer to lose. CD-ROMs read sequentially and the curl
// readahead keeps them fast, so the limit costs little; disks are on
// their own controllers and are unaffected.
const cdromController = "virtio-scsi-pci,id=scsi0,cmd_per_lun=1"

// cdromDrive is the -drive value for a CD-ROM's media: an ISO file, or a
// URL streamed through QEMU's curl driver as read-only raw data with the
// same readahead and timeout as curlBlockdev. Commas in a URL are doubled,
// QEMU's escape for option values.
func (q *Hypervisor) cdromDrive(cdrom vm.CDROM, driveID string) string {
	if cdrom.URL == "" {
		return "file=" + q.settings.ISOPath(cdrom.ISOName) + ",if=none,id=" + driveID + ",media=cdrom,readonly=on"
	}
	media := q.settings.URLMedia
	drive := "file.driver=" + urlScheme(cdrom.URL) + ",file.url=" + strings.ReplaceAll(cdrom.URL, ",", ",,") +
		",file.readahead=" + strconv.Itoa(media.ReadaheadBytes()) + ",file.timeout=" + strconv.Itoa(media.TimeoutSeconds)
	if urlScheme(cdrom.URL) == "https" {
		drive += ",file.sslverify=off"
	}
	return drive + ",format=raw,if=none,id=" + driveID + ",media=cdrom,readonly=on"
}

// IPMI boot device selectors (IPMI 2.0 boot option parameter 5) that the
// virtual BMC stores in vm.IPMIConfig.BootDevice.
const (
	ipmiBootForcePXE       uint8 = 1
	ipmiBootForceHardDrive uint8 = 2
	ipmiBootForceCDROM     uint8 = 5
)

// bootIndexBase holds the first bootindex given to each class of bootable
// device; devices within a class are numbered consecutively from it.
type bootIndexBase struct {
	disk, cdrom, nic int
}

// bootIndexBases orders the VM's bootable devices for the selected IPMI boot
// device. QEMU builds the fw_cfg "bootorder" file that OVMF and SeaBIOS read
// only from per-device bootindex properties; the legacy -boot order= string
// never reaches it, so UEFI guests would otherwise ignore the BMC selector.
// Every device keeps an index so firmware can still fall back to the rest.
func bootIndexBases(machine vm.VirtualMachine) bootIndexBase {
	var base bootIndexBase
	disks, cdroms, nics := len(machine.Disks), len(machine.CDROMs), len(machine.NICs)
	switch machine.IPMI.EffectiveBootDevice(machine.Firmware) {
	case ipmiBootForcePXE:
		base.nic, base.disk, base.cdrom = 0, nics, nics+disks
	case ipmiBootForceCDROM:
		base.cdrom, base.disk, base.nic = 0, cdroms, cdroms+disks
	default: // no override and ipmiBootForceHardDrive
		base.disk, base.cdrom, base.nic = 0, disks, disks+cdroms
	}
	return base
}

func bootIndex(index int) string {
	return ",bootindex=" + strconv.Itoa(index)
}

// bootIndexesByPath maps the QOM path of every bootable device to the bootindex
// it gets for the VM's current IPMI boot device.
func bootIndexesByPath(machine vm.VirtualMachine) map[string]int {
	boot := bootIndexBases(machine)
	indexes := make(map[string]int)
	for index := range machine.Disks {
		indexes[peripheralPath(diskDeviceID(index))] = boot.disk + index
	}
	for index := range machine.CDROMs {
		indexes[peripheralPath(cdromDeviceID(index))] = boot.cdrom + index
	}
	for index := range machine.NICs {
		indexes[peripheralPath(nicDeviceID(index))] = boot.nic + index
	}
	return indexes
}

func peripheralPath(deviceID string) string {
	return "/machine/peripheral/" + deviceID
}

// SetBootOrder renumbers the bootindex of a running VM's devices for its
// current IPMI boot device. QEMU rebuilds the firmware's bootorder file on
// every system reset, so the new order applies from the next reset, whether
// the guest or the BMC triggers it; the boot in progress is unaffected.
// QEMU rejects a bootindex that another device holds, so every device is
// cleared first and then given its new index.
func (q *Hypervisor) SetBootOrder(machine vm.VirtualMachine) error {
	indexes := bootIndexesByPath(machine)
	paths := make([]string, 0, len(indexes))
	for path := range indexes {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	commands := make([]qmpCommand, 0, 2*len(paths))
	for _, path := range paths {
		commands = append(commands, qmpCommand{"qom-set", map[string]any{"path": path, "property": "bootindex", "value": -1}})
	}
	for _, path := range paths {
		commands = append(commands, qmpCommand{"qom-set", map[string]any{"path": path, "property": "bootindex", "value": indexes[path]}})
	}
	return executeQMPCommands(q.qmpSocket(machine.ID), commands, "")
}

func (q *Hypervisor) qmpSocket(id string) string {
	return q.settings.QMPSocketPath(id)
}

func (q *Hypervisor) vncSocket(id string) string {
	return q.settings.VNCSocketPath(id)
}

func (q *Hypervisor) serialSocket(id string) string {
	return q.settings.SerialSocketPath(id)
}

func executeQMP(socketPath, command string) error {
	return executeQMPCommand(socketPath, command, nil)
}

func executeQMPCommand(socketPath, command string, arguments map[string]any) error {
	return executeQMPCommands(socketPath, []qmpCommand{{command, arguments}}, "")
}

// dialQMP connects to a QMP socket, retrying briefly while it is missing or
// not yet accepting. QEMU creates its chardevs in command-line order and
// blocks on the serial socket first, so the QMP socket can appear a moment
// after Start has already connected the serial console.
func dialQMP(socketPath string) (net.Conn, error) {
	deadline := time.Now().Add(2 * time.Second)
	for {
		connection, err := net.DialTimeout("unix", socketPath, time.Until(deadline))
		if err == nil || time.Now().Add(qmpDialRetry).After(deadline) ||
			!(errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED)) {
			return connection, err
		}
		time.Sleep(qmpDialRetry)
	}
}

const qmpDialRetry = 20 * time.Millisecond

type qmpCommand struct {
	name      string
	arguments map[string]any
}

// qmpSession is one negotiated QMP connection. When event is set, the
// session notes whether QEMU emitted that event while commands ran.
type qmpSession struct {
	connection net.Conn
	decoder    *json.Decoder
	encoder    *json.Encoder
	event      string
	sawEvent   bool
}

func openQMP(socketPath string, timeout time.Duration, event string) (*qmpSession, error) {
	connection, err := dialQMP(socketPath)
	if err != nil {
		return nil, fmt.Errorf("connect to QMP: %w", err)
	}
	if err := connection.SetDeadline(time.Now().Add(timeout)); err != nil {
		_ = connection.Close()
		return nil, err
	}
	session := &qmpSession{
		connection: connection, event: event,
		decoder: json.NewDecoder(bufio.NewReader(connection)), encoder: json.NewEncoder(connection),
	}
	if err := waitForQMPResponse(session.decoder, "QMP"); err != nil {
		_ = connection.Close()
		return nil, fmt.Errorf("read QMP greeting: %w", err)
	}
	if err := session.encoder.Encode(map[string]string{"execute": "qmp_capabilities"}); err != nil {
		_ = connection.Close()
		return nil, err
	}
	if err := waitForQMPResponse(session.decoder, "return"); err != nil {
		_ = connection.Close()
		return nil, fmt.Errorf("enable QMP capabilities: %w", err)
	}
	return session, nil
}

func (s *qmpSession) Close() {
	_ = s.connection.Close()
}

// execute runs one command and returns its return value.
func (s *qmpSession) execute(name string, arguments map[string]any) (json.RawMessage, error) {
	request := map[string]any{"execute": name}
	if arguments != nil {
		request["arguments"] = arguments
	}
	if err := s.encoder.Encode(request); err != nil {
		return nil, err
	}
	result, seen, err := waitForQMPReturn(s.decoder, s.event)
	s.sawEvent = s.sawEvent || seen
	if err != nil {
		return nil, fmt.Errorf("execute QMP command %s: %w", name, err)
	}
	return result, nil
}

// executeQMPCommands runs commands in order over one QMP session, stopping at
// the first error. When event is set it then waits for QEMU to emit it.
func executeQMPCommands(socketPath string, commands []qmpCommand, event string) error {
	session, err := openQMP(socketPath, 3*time.Second, event)
	if err != nil {
		return err
	}
	defer session.Close()
	for _, command := range commands {
		if _, err := session.execute(command.name, command.arguments); err != nil {
			return err
		}
	}
	if event != "" && !session.sawEvent {
		if err := waitForQMPEvent(session.decoder, event); err != nil {
			return fmt.Errorf("wait for QMP event %s: %w", event, err)
		}
	}
	return nil
}

func cdromDriveID(index int) string {
	if index == 0 {
		return "install"
	}
	return "cdrom" + strconv.Itoa(index)
}

func cdromDeviceID(index int) string {
	return "cdromdev" + strconv.Itoa(index)
}

// diskDevice is the -device value, without its bootindex, for a disk: a
// virtio-blk controller or, for NVMe, a controller with a single namespace.
// Both keep the same device ID so boot ordering treats them alike. Serials
// are validated to contain no commas, so they need no escaping.
func diskDevice(disk vm.Disk, driveID string, index int) string {
	device := "virtio-blk-pci"
	if disk.Bus == vm.DiskBusNVMe {
		device = "nvme"
	}
	device += ",drive=" + driveID + ",id=" + diskDeviceID(index)
	if disk.Serial != "" {
		device += ",serial=" + disk.Serial
	}
	return device
}

func diskDeviceID(index int) string {
	return "diskdev" + strconv.Itoa(index)
}

func nicDeviceID(index int) string {
	return "nicdev" + strconv.Itoa(index)
}

func (q *Hypervisor) cdromDeviceIDFor(machine vm.VirtualMachine, id string) string {
	for index, cdrom := range machine.CDROMs {
		if cdrom.ID == id {
			return cdromDeviceID(index)
		}
	}
	return ""
}

// waitForQMPReturn reads until a command's return value, reporting whether
// the named event arrived first.
func waitForQMPReturn(decoder *json.Decoder, event string) (json.RawMessage, bool, error) {
	var seen bool
	for {
		response, err := readQMPMessage(decoder)
		if err != nil {
			return nil, seen, err
		}
		if result, found := response["return"]; found {
			return result, seen, nil
		}
		if event != "" && qmpEventName(response) == event {
			seen = true
		}
	}
}

func waitForQMPEvent(decoder *json.Decoder, event string) error {
	for {
		response, err := readQMPMessage(decoder)
		if err != nil {
			return err
		}
		if qmpEventName(response) == event {
			return nil
		}
	}
}

func readQMPMessage(decoder *json.Decoder) (map[string]json.RawMessage, error) {
	var response map[string]json.RawMessage
	if err := decoder.Decode(&response); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("QMP connection closed")
		}
		return nil, err
	}
	if qmpError, found := response["error"]; found {
		return nil, fmt.Errorf("QMP error: %s", qmpError)
	}
	return response, nil
}

func qmpEventName(response map[string]json.RawMessage) string {
	var name string
	if raw, found := response["event"]; found {
		_ = json.Unmarshal(raw, &name)
	}
	return name
}

func waitForQMPResponse(decoder *json.Decoder, expectedKey string) error {
	for {
		var response map[string]json.RawMessage
		if err := decoder.Decode(&response); err != nil {
			if errors.Is(err, io.EOF) {
				return errors.New("QMP connection closed")
			}
			return err
		}
		if qmpError, found := response["error"]; found {
			return fmt.Errorf("QMP error: %s", qmpError)
		}
		if _, found := response[expectedKey]; found {
			return nil
		}
	}
}
