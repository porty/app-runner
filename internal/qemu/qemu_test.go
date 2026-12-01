package qemu

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/roflware/app-runner/internal/config"
	"github.com/roflware/app-runner/internal/serialconsole"
	"github.com/roflware/app-runner/internal/vm"
)

func newTestHypervisor(settings config.Config) *Hypervisor {
	return New(settings, serialconsole.New(settings.SerialSocketPath, nil))
}

func TestQEMUArgumentsUseRequiredVirtualisationProfile(t *testing.T) {
	settings := config.Default(t.TempDir())
	qemu := newTestHypervisor(settings)
	machine := vm.VirtualMachine{
		ID: "machine-id", Name: "test VM", CPUs: 4, MemoryMiB: 4096,
		Disks:  []vm.Disk{{ID: "d0", SizeGiB: 20}},
		CDROMs: []vm.CDROM{{ID: "c0", ISOName: "installer.iso"}},
		NICs:   []vm.NIC{{ID: "n0", Mode: vm.NetworkModeNAT, MACAddress: "52:54:00:11:22:33"}},
	}
	arguments := qemu.arguments(machine)
	if !slices.Contains(arguments, "virtio-rng-pci,rng=rng0") || !slices.Contains(arguments, "rng-random,id=rng0,filename=/dev/urandom") {
		t.Fatalf("VM has no virtio RNG for firmware network boot: %#v", arguments)
	}

	for _, expected := range []string{
		"q35,accel=kvm",
		"host",
		"virtio-vga",
		"file=" + settings.VMDiskPath("machine-id", "d0") + ",if=none,id=disk0,format=qcow2,cache=none",
		"virtio-blk-pci,drive=disk0,id=diskdev0,bootindex=0",
		"virtio-scsi-pci,id=scsi0,cmd_per_lun=1",
		"scsi-cd,drive=install,bus=scsi0.0,id=cdromdev0,bootindex=1",
		"user,id=net0",
		"virtio-net-pci,netdev=net0,mac=52:54:00:11:22:33,id=nicdev0,bootindex=2",
		"unix:" + settings.VNCSocketPath("machine-id"),
		"socket,id=serial0,path=" + settings.SerialSocketPath("machine-id") + ",server=on,wait=on",
		"chardev:serial0",
	} {
		if !slices.Contains(arguments, expected) {
			t.Errorf("QEMU arguments do not contain %q: %#v", expected, arguments)
		}
	}
}

func TestExecuteQMPNegotiatesAndSendsCommand(t *testing.T) {
	// QEMU can create its QMP socket a moment after the serial console
	// connects, so a socket that appears shortly after the call must work.
	for name, delay := range map[string]time.Duration{"socket ready": 0, "socket appears late": 150 * time.Millisecond} {
		t.Run(name, func(t *testing.T) { testExecuteQMP(t, delay) })
	}
}

func testExecuteQMP(t *testing.T, delay time.Duration) {
	socketPath := filepath.Join(t.TempDir(), "qmp.sock")
	serverResult := make(chan error, 1)
	go func() {
		time.Sleep(delay)
		listener, err := net.Listen("unix", socketPath)
		if err != nil {
			serverResult <- err
			return
		}
		defer listener.Close()
		connection, acceptErr := listener.Accept()
		if acceptErr != nil {
			serverResult <- acceptErr
			return
		}
		defer connection.Close()
		decoder := json.NewDecoder(connection)
		encoder := json.NewEncoder(connection)
		if encodeErr := encoder.Encode(map[string]any{"QMP": map[string]any{"version": map[string]any{}}}); encodeErr != nil {
			serverResult <- encodeErr
			return
		}
		for _, expected := range []string{"qmp_capabilities", "system_powerdown"} {
			var request map[string]string
			if decodeErr := decoder.Decode(&request); decodeErr != nil {
				serverResult <- decodeErr
				return
			}
			if request["execute"] != expected {
				serverResult <- fmt.Errorf("expected %s, got %s", expected, request["execute"])
				return
			}
			if encodeErr := encoder.Encode(map[string]any{"return": map[string]any{}}); encodeErr != nil {
				serverResult <- encodeErr
				return
			}
		}
		serverResult <- nil
	}()

	if err := executeQMP(socketPath, "system_powerdown"); err != nil {
		t.Fatalf("executeQMP returned an error: %v", err)
	}
	if err := <-serverResult; err != nil {
		t.Fatal(err)
	}
}

func TestQEMUArgumentsSupportMultipleNetworkInterfaces(t *testing.T) {
	settings := config.Default(t.TempDir())
	qemu := newTestHypervisor(settings)
	arguments := qemu.arguments(vm.VirtualMachine{ID: "machine-id", NICs: []vm.NIC{
		{ID: "n0", Mode: vm.NetworkModeBridge, BridgeName: "lab0", MACAddress: "52:54:00:00:00:01"},
		{ID: "n1", Mode: vm.NetworkModeNAT, MACAddress: "52:54:00:00:00:02"},
	}})

	for _, expected := range []string{
		"bridge,id=net0,br=lab0", "virtio-net-pci,netdev=net0,mac=52:54:00:00:00:01,id=nicdev0,bootindex=0",
		"user,id=net1", "virtio-net-pci,netdev=net1,mac=52:54:00:00:00:02,id=nicdev1,bootindex=1",
	} {
		if !slices.Contains(arguments, expected) {
			t.Fatalf("network argument %q is missing: %#v", expected, arguments)
		}
	}
}

func TestQEMUArgumentsOmitDevicesTheVMDoesNotHave(t *testing.T) {
	settings := config.Default(t.TempDir())
	arguments := newTestHypervisor(settings).arguments(vm.VirtualMachine{ID: "machine-id", Name: "bare"})
	for _, argument := range arguments {
		if strings.HasPrefix(argument, "file=") || strings.HasPrefix(argument, "virtio-net") || strings.HasPrefix(argument, "user,") || strings.HasPrefix(argument, "bridge,") {
			t.Fatalf("device-less VM received device argument %q: %#v", argument, arguments)
		}
	}
}

func TestQEMUArgumentsMountCloudInitISO(t *testing.T) {
	settings := config.Default(t.TempDir())
	qemu := newTestHypervisor(settings)
	arguments := qemu.arguments(vm.VirtualMachine{ID: "machine-id", CloudInit: vm.CloudInit{Enabled: true}})

	for _, expected := range []string{
		"file=" + settings.CloudInitISOPath("machine-id") + ",if=none,id=cloudinit,media=cdrom,readonly=on",
		"scsi-cd,drive=cloudinit,bus=scsi0.0,id=cloudinitdev",
	} {
		if !slices.Contains(arguments, expected) {
			t.Fatalf("cloud-init argument %q is missing: %#v", expected, arguments)
		}
	}
}

func TestQEMUCreatesLinkedQCow2Disk(t *testing.T) {
	qemuImg, err := exec.LookPath("qemu-img")
	if err != nil {
		t.Skip("qemu-img is not installed")
	}
	directory := t.TempDir()
	backingPath := filepath.Join(directory, "ubuntu.img")
	if output, err := exec.Command(qemuImg, "create", "-f", "qcow2", backingPath, "4G").CombinedOutput(); err != nil {
		t.Fatalf("create backing image: %s: %v", output, err)
	}
	settings := config.Default(directory)
	settings.QEMUImgBinary = qemuImg
	qemu := newTestHypervisor(settings)
	overlayPath := filepath.Join(directory, "overlay.qcow2")
	if err := qemu.CreateLinkedDisk(context.Background(), overlayPath, backingPath, 20); err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command(qemuImg, "info", "--output=json", overlayPath).CombinedOutput()
	if err != nil {
		t.Fatalf("inspect overlay: %s: %v", output, err)
	}
	var info struct {
		Format          string `json:"format"`
		VirtualSize     uint64 `json:"virtual-size"`
		BackingFilename string `json:"backing-filename"`
	}
	if err := json.Unmarshal(output, &info); err != nil {
		t.Fatal(err)
	}
	if info.Format != "qcow2" || info.VirtualSize != 20<<30 || info.BackingFilename != backingPath {
		t.Fatalf("unexpected linked overlay information: %#v", info)
	}
}

func TestQEMUArgumentsUsePersistentUEFIFirmware(t *testing.T) {
	settings := config.Default(t.TempDir())
	settings.UEFICodePath = "/firmware/OVMF_CODE.fd"
	qemu := newTestHypervisor(settings)
	arguments := qemu.arguments(vm.VirtualMachine{ID: "machine-id", Firmware: vm.FirmwareUEFI})
	for _, expected := range []string{
		"if=pflash,format=raw,unit=0,readonly=on,file=/firmware/OVMF_CODE.fd",
		"if=pflash,format=raw,unit=1,file=" + settings.VMUEFIVarsPath("machine-id"),
	} {
		if !slices.Contains(arguments, expected) {
			t.Fatalf("UEFI argument %q is missing: %#v", expected, arguments)
		}
	}
}

// bootIndexes returns the bootindex of every -device argument, keyed by the
// device's identifying prefix, and fails on duplicate indexes.
func bootIndexes(t *testing.T, arguments []string) map[string]int {
	t.Helper()
	indexes := map[string]int{}
	used := map[int]string{}
	for position, argument := range arguments {
		if strings.HasPrefix(argument, "bootindex=") || strings.Contains(argument, ",bootindex=") {
			if position == 0 || arguments[position-1] != "-device" {
				t.Fatalf("bootindex is only valid on -device arguments, found %q after %q", argument, arguments[position-1])
			}
			device, value, _ := strings.Cut(argument, ",bootindex=")
			var index int
			if _, err := fmt.Sscanf(value, "%d", &index); err != nil {
				t.Fatalf("malformed bootindex in %q: %v", argument, err)
			}
			if other, found := used[index]; found {
				t.Fatalf("bootindex %d is shared by %q and %q", index, other, device)
			}
			used[index] = device
			indexes[device] = index
		}
	}
	return indexes
}

func TestQEMUArgumentsOrderBootIndexesByIPMIBootDevice(t *testing.T) {
	settings := config.Default(t.TempDir())
	qemu := newTestHypervisor(settings)
	machine := vm.VirtualMachine{
		ID:     "machine-id",
		Disks:  []vm.Disk{{ID: "d0"}, {ID: "d1"}},
		CDROMs: []vm.CDROM{{ID: "c0", ISOName: "installer.iso"}, {ID: "c1"}},
		NICs: []vm.NIC{
			{ID: "n0", Mode: vm.NetworkModeBridge, BridgeName: "prov0", MACAddress: "52:54:00:00:00:01"},
			{ID: "n1", Mode: vm.NetworkModeNAT, MACAddress: "52:54:00:00:00:02"},
		},
		CloudInit: vm.CloudInit{Enabled: true},
	}
	disk0, disk1 := "virtio-blk-pci,drive=disk0,id=diskdev0", "virtio-blk-pci,drive=disk1,id=diskdev1"
	cdrom0, cdrom1 := "scsi-cd,drive=install,bus=scsi0.0,id=cdromdev0", "scsi-cd,id=cdromdev1,bus=scsi0.0"
	nic0, nic1 := "virtio-net-pci,netdev=net0,mac=52:54:00:00:00:01,id=nicdev0", "virtio-net-pci,netdev=net1,mac=52:54:00:00:00:02,id=nicdev1"
	for _, test := range []struct {
		name       string
		bootDevice uint8
		order      []string
	}{
		{"no override", 0, []string{disk0, disk1, cdrom0, cdrom1, nic0, nic1}},
		{"force PXE", 1, []string{nic0, nic1, disk0, disk1, cdrom0, cdrom1}},
		{"force hard drive", 2, []string{disk0, disk1, cdrom0, cdrom1, nic0, nic1}},
		{"force CD-ROM", 5, []string{cdrom0, cdrom1, disk0, disk1, nic0, nic1}},
		{"unsupported selector", 15, []string{disk0, disk1, cdrom0, cdrom1, nic0, nic1}},
	} {
		t.Run(test.name, func(t *testing.T) {
			machine.IPMI.BootDevice = test.bootDevice
			arguments := qemu.arguments(machine)
			indexes := bootIndexes(t, arguments)
			if len(indexes) != len(test.order) {
				t.Fatalf("expected %d boot devices, got %v", len(test.order), indexes)
			}
			for expected, device := range test.order {
				if index, found := indexes[device]; !found || index != expected {
					t.Errorf("%q has bootindex %d (present %v), want %d: %v", device, index, found, expected, indexes)
				}
			}
			for _, argument := range arguments {
				if strings.HasPrefix(argument, "order=") || strings.Contains(argument, ",order=") || strings.Contains(argument, "strict=") {
					t.Errorf("legacy boot order argument %q remains", argument)
				}
			}
			if !slices.Contains(arguments, "menu=on") {
				t.Errorf("boot menu argument is missing: %#v", arguments)
			}
			if !slices.Contains(arguments, "scsi-cd,drive=cloudinit,bus=scsi0.0,id=cloudinitdev") {
				t.Errorf("cloud-init seed should be attached without a bootindex: %#v", arguments)
			}
		})
	}
}

func TestQEMUArgumentsBootDisklessVMFromNetwork(t *testing.T) {
	settings := config.Default(t.TempDir())
	settings.UEFICodePath = "/firmware/OVMF_CODE.fd"
	qemu := newTestHypervisor(settings)
	for _, bootDevice := range []uint8{0, 1, 2, 5} {
		arguments := qemu.arguments(vm.VirtualMachine{
			ID: "machine-id", Firmware: vm.FirmwareUEFI, IPMI: vm.IPMIConfig{BootDevice: bootDevice},
			NICs: []vm.NIC{{ID: "n0", Mode: vm.NetworkModeBridge, BridgeName: "prov0", MACAddress: "52:54:00:00:00:01"}},
		})
		indexes := bootIndexes(t, arguments)
		if len(indexes) != 1 || indexes["virtio-net-pci,netdev=net0,mac=52:54:00:00:00:01,id=nicdev0"] != 0 {
			t.Fatalf("boot device %d: diskless VM should boot its NIC first: %v", bootDevice, indexes)
		}
	}
}

func TestIsRunningRequiresTheVMsOwnQEMUProcess(t *testing.T) {
	settings := config.Default(t.TempDir())
	qemu := newTestHypervisor(settings)
	socketPath := settings.QMPSocketPath("machine-id")
	// A process that merely exists (this test binary) is not the VM.
	if qemu.IsRunning(vm.VirtualMachine{ID: "machine-id", PID: os.Getpid()}) {
		t.Fatal("an unrelated live PID was treated as the VM's QEMU process")
	}
	// A process whose command line references the VM's QMP socket is.
	// A loop body stops the shell from exec-ing sleep directly, which would
	// drop the marker argument from the visible command line.
	command := exec.Command("sh", "-c", "while :; do sleep 1; done", "sh", "unix:"+socketPath+",server=on,wait=off")
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = command.Process.Kill(); _, _ = command.Process.Wait() })
	// Start returns before the kernel has finished publishing the new argv,
	// so give /proc a moment to reflect the exec.
	recognised := false
	for attempt := 0; attempt < 100 && !recognised; attempt++ {
		recognised = qemu.IsRunning(vm.VirtualMachine{ID: "machine-id", PID: command.Process.Pid})
		if !recognised {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if !recognised {
		t.Fatal("the VM's own process was not recognised as running")
	}
	if qemu.IsRunning(vm.VirtualMachine{ID: "other-machine", PID: command.Process.Pid}) {
		t.Fatal("a process serving another VM's socket was treated as this VM")
	}
	if qemu.IsRunning(vm.VirtualMachine{ID: "machine-id", PID: 0}) {
		t.Fatal("PID 0 was treated as running")
	}
}

// TestSetBootOrderAppliesAtNextReset drives a real QEMU (TCG, SeaBIOS) when
// one is installed: renumbering bootindex over QMP must change the firmware
// bootorder file from the next reset on, and Reset must return only after
// QEMU has performed the reset.
func TestSetBootOrderAppliesAtNextReset(t *testing.T) {
	binary, err := exec.LookPath("qemu-system-x86_64")
	if err != nil {
		t.Skip("qemu-system-x86_64 is not installed")
	}
	directory, err := os.MkdirTemp("", "qemu-boot")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	settings := config.Default(directory)
	settings.RunDir = directory
	hypervisor := newTestHypervisor(settings)
	machine := vm.VirtualMachine{
		ID:     "boot",
		Disks:  []vm.Disk{{ID: "d0"}},
		CDROMs: []vm.CDROM{{ID: "c0"}},
		NICs:   []vm.NIC{{ID: "n0", Mode: vm.NetworkModeNAT, MACAddress: "52:54:00:00:00:01"}},
	}
	debugLog := filepath.Join(directory, "firmware.log")
	command := exec.Command(binary,
		"-machine", "q35,accel=tcg", "-m", "128", "-nodefaults", "-display", "none", "-monitor", "none",
		"-chardev", "file,id=dbg,path="+debugLog, "-device", "isa-debugcon,iobase=0x402,chardev=dbg",
		"-drive", "if=none,id=disk0,driver=null-co", "-device", "virtio-blk-pci,drive=disk0,id="+diskDeviceID(0)+",bootindex=0",
		"-device", "virtio-scsi-pci,id=scsi0", "-device", "scsi-cd,bus=scsi0.0,id="+cdromDeviceID(0)+",bootindex=1",
		"-netdev", "user,id=net0", "-device", "virtio-net-pci,netdev=net0,id="+nicDeviceID(0)+",bootindex=2",
		"-qmp", "unix:"+settings.QMPSocketPath(machine.ID)+",server=on,wait=off",
	)
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = command.Process.Kill(); _ = command.Wait() })
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(settings.QMPSocketPath(machine.ID)); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("QEMU did not create its QMP socket")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Let the first boot print its (disk-first) order before the log is
	// cleared, so only the post-reset order can satisfy the check below.
	if first := firstBootEntry(t, debugLog); !strings.Contains(first, "scsi@1") {
		t.Fatalf("first boot entry at launch = %q, want the virtio disk", first)
	}
	machine.IPMI.BootDevice = ipmiBootForcePXE
	if err := hypervisor.SetBootOrder(machine); err != nil {
		t.Fatal(err)
	}
	// Applying the same order again must not trip QEMU's duplicate check.
	if err := hypervisor.SetBootOrder(machine); err != nil {
		t.Fatalf("reapplying the boot order: %v", err)
	}
	if err := os.Truncate(debugLog, 0); err != nil {
		t.Fatal(err)
	}
	if err := hypervisor.Reset(machine); err != nil {
		t.Fatal(err)
	}
	if first := firstBootEntry(t, debugLog); !strings.Contains(first, "ethernet") {
		t.Fatalf("first boot entry after reset = %q, want the NIC", first)
	}
}

// firstBootEntry waits for SeaBIOS to log its bootorder and returns the
// highest-priority entry.
func firstBootEntry(t *testing.T, debugLog string) string {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		contents, _ := os.ReadFile(debugLog)
		_, order, found := strings.Cut(string(contents), "boot order:\n")
		if first, _, complete := strings.Cut(order, "\n"); found && complete {
			return first
		}
	}
	t.Fatal("firmware did not log its boot order")
	return ""
}

func TestQEMUArgumentsAttachNVMeDisksWithSerials(t *testing.T) {
	settings := config.Default(t.TempDir())
	qemu := newTestHypervisor(settings)
	machine := vm.VirtualMachine{
		ID: "machine-id",
		Disks: []vm.Disk{
			{ID: "d0", Bus: vm.DiskBusNVMe, Serial: "LAB0S960"},
			{ID: "d1", Bus: vm.DiskBusVirtio, Serial: "VIRT-1"},
			{ID: "d2"},
			{ID: "d3", Bus: vm.DiskBusNVMe, Serial: "LAB1D7680"},
		},
		CDROMs: []vm.CDROM{{ID: "c0", ISOName: "installer.iso"}},
	}
	nvme0, virtio1, virtio2, nvme3 := "nvme,drive=disk0,id=diskdev0,serial=LAB0S960", "virtio-blk-pci,drive=disk1,id=diskdev1,serial=VIRT-1",
		"virtio-blk-pci,drive=disk2,id=diskdev2", "nvme,drive=disk3,id=diskdev3,serial=LAB1D7680"
	cdrom := "scsi-cd,drive=install,bus=scsi0.0,id=cdromdev0"
	arguments := qemu.arguments(machine)
	if !slices.Contains(arguments, "file="+settings.VMDiskPath("machine-id", "d3")+",if=none,id=disk3,format=qcow2,cache=none") {
		t.Errorf("NVMe disk image is not attached as a qcow2 drive: %#v", arguments)
	}
	for bootDevice, order := range map[uint8][]string{
		0: {nvme0, virtio1, virtio2, nvme3, cdrom},
		2: {nvme0, virtio1, virtio2, nvme3, cdrom},
		5: {cdrom, nvme0, virtio1, virtio2, nvme3},
	} {
		machine.IPMI.BootDevice = bootDevice
		indexes := bootIndexes(t, qemu.arguments(machine))
		for expected, device := range order {
			if index, found := indexes[device]; !found || index != expected {
				t.Errorf("boot device %d: %q has bootindex %d (present %v), want %d: %v", bootDevice, device, index, found, expected, indexes)
			}
		}
	}
}

func TestQEMUArgumentsStreamCDROMMediaFromURLs(t *testing.T) {
	settings := config.Default(t.TempDir())
	qemu := newTestHypervisor(settings)
	arguments := qemu.arguments(vm.VirtualMachine{ID: "machine-id", CDROMs: []vm.CDROM{
		{ID: "c0", URL: "http://10.0.0.5:8080/install.iso"},
		{ID: "c1", URL: "HTTPS://media.example/a,b.iso?x=1"},
	}})
	for _, expected := range []string{
		"file.driver=http,file.url=http://10.0.0.5:8080/install.iso,file.readahead=4194304,file.timeout=30,format=raw,if=none,id=install,media=cdrom,readonly=on",
		"file.driver=https,file.url=HTTPS://media.example/a,,b.iso?x=1,file.readahead=4194304,file.timeout=30,file.sslverify=off,format=raw,if=none,id=cdrom1,media=cdrom,readonly=on",
		"scsi-cd,drive=install,bus=scsi0.0,id=cdromdev0,bootindex=0",
		"scsi-cd,drive=cdrom1,bus=scsi0.0,id=cdromdev1,bootindex=1",
	} {
		if !slices.Contains(arguments, expected) {
			t.Errorf("QEMU arguments do not contain %q: %#v", expected, arguments)
		}
	}
}

func TestTailBufferKeepsTheLastLine(t *testing.T) {
	buffer := &tailBuffer{limit: 64}
	_, _ = buffer.Write([]byte("qemu: first problem\n"))
	_, _ = buffer.Write([]byte("qemu: -drive install: CURL: Couldn't connect\n\n"))
	if got := buffer.lastLine(); got != "qemu: -drive install: CURL: Couldn't connect" {
		t.Fatalf("lastLine = %q", got)
	}
	_, _ = buffer.Write(bytes.Repeat([]byte("x"), 100))
	if len(buffer.data) != 64 {
		t.Fatalf("buffer kept %d bytes, want its 64 byte limit", len(buffer.data))
	}
}

// startQEMUWithCDROM launches a minimal paused QEMU with one empty SCSI
// CD-ROM and returns a hypervisor and VM wired to its QMP socket.
func startQEMUWithCDROM(t *testing.T, extra ...string) (*Hypervisor, vm.VirtualMachine) {
	t.Helper()
	binary, err := exec.LookPath("qemu-system-x86_64")
	if err != nil {
		t.Skip("qemu-system-x86_64 is not installed")
	}
	directory, err := os.MkdirTemp("", "qemu-media")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	settings := config.Default(directory)
	settings.RunDir = directory
	machine := vm.VirtualMachine{ID: "media", Name: "media", CDROMs: []vm.CDROM{{ID: "c0"}}}
	arguments := append([]string{
		"-machine", "q35,accel=tcg", "-m", "128", "-nodefaults", "-display", "none", "-monitor", "none", "-S",
		"-device", "virtio-scsi-pci,id=scsi0",
	}, extra...)
	arguments = append(arguments, "-qmp", "unix:"+settings.QMPSocketPath(machine.ID)+",server=on,wait=off")
	command := exec.Command(binary, arguments...)
	var stderr strings.Builder
	command.Stderr = &stderr
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = command.Process.Kill(); _ = command.Wait() })
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(settings.QMPSocketPath(machine.ID)); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("QEMU did not create its QMP socket: %s", stderr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	return newTestHypervisor(settings), machine
}

func insertedMedia(t *testing.T, hypervisor *Hypervisor, machine vm.VirtualMachine) (string, string) {
	t.Helper()
	session, err := openQMP(hypervisor.qmpSocket(machine.ID), 3*time.Second, "")
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	raw, err := session.execute("query-block", nil)
	if err != nil {
		t.Fatal(err)
	}
	var devices []struct {
		QDev     string `json:"qdev"`
		Inserted *struct {
			NodeName string `json:"node-name"`
			File     string `json:"file"`
		} `json:"inserted"`
	}
	if err := json.Unmarshal(raw, &devices); err != nil {
		t.Fatal(err)
	}
	for _, device := range devices {
		if strings.Contains(device.QDev, cdromDeviceID(0)) {
			if device.Inserted == nil {
				return "", ""
			}
			return device.Inserted.NodeName, device.Inserted.File
		}
	}
	t.Fatalf("CD-ROM device not found in %s", raw)
	return "", ""
}

func namedNodes(t *testing.T, hypervisor *Hypervisor, machine vm.VirtualMachine) []string {
	t.Helper()
	session, err := openQMP(hypervisor.qmpSocket(machine.ID), 3*time.Second, "")
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	raw, err := session.execute("query-named-block-nodes", map[string]any{"flat": true})
	if err != nil {
		t.Fatal(err)
	}
	var nodes []struct {
		NodeName string `json:"node-name"`
	}
	if err := json.Unmarshal(raw, &nodes); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, node := range nodes {
		if strings.HasPrefix(node.NodeName, urlMediaNodePrefix) {
			names = append(names, node.NodeName)
		}
	}
	return names
}

func mediaServer(t *testing.T) *httptest.Server {
	t.Helper()
	image := make([]byte, 1<<20)
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/missing.iso" {
			http.NotFound(response, request)
			return
		}
		http.ServeContent(response, request, "install.iso", time.Time{}, bytes.NewReader(image))
	}))
	t.Cleanup(server.Close)
	return server
}

func TestChangeCDROMMediaStreamsURLsIntoARunningVM(t *testing.T) {
	server := mediaServer(t)
	hypervisor, machine := startQEMUWithCDROM(t, "-device", "scsi-cd,bus=scsi0.0,id="+cdromDeviceID(0))

	if err := hypervisor.ChangeCDROMMedia(machine, "c0", vm.MediaSource{URL: server.URL + "/first.iso"}); err != nil {
		t.Fatal(err)
	}
	node, file := insertedMedia(t, hypervisor, machine)
	if !strings.HasPrefix(node, urlMediaNodePrefix) || !strings.Contains(file, "/first.iso") {
		t.Fatalf("inserted media = %q (%q), want the first URL", node, file)
	}
	if err := hypervisor.ChangeCDROMMedia(machine, "c0", vm.MediaSource{URL: server.URL + "/second.iso"}); err != nil {
		t.Fatal(err)
	}
	if _, file = insertedMedia(t, hypervisor, machine); !strings.Contains(file, "/second.iso") {
		t.Fatalf("inserted media = %q, want the second URL", file)
	}
	if nodes := namedNodes(t, hypervisor, machine); len(nodes) != 1 {
		t.Fatalf("replaced URL nodes were not released: %v", nodes)
	}

	// An image the server cannot provide fails before the drive changes.
	err := hypervisor.ChangeCDROMMedia(machine, "c0", vm.MediaSource{URL: server.URL + "/missing.iso"})
	if err == nil || !strings.Contains(err.Error(), "missing.iso") {
		t.Fatalf("a missing image should fail the change: %v", err)
	}
	if _, file = insertedMedia(t, hypervisor, machine); !strings.Contains(file, "/second.iso") {
		t.Fatalf("a failed change replaced the media with %q", file)
	}

	iso := filepath.Join(t.TempDir(), "local.iso")
	if err := os.WriteFile(iso, make([]byte, 2048), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := hypervisor.ChangeCDROMMedia(machine, "c0", vm.MediaSource{Path: iso}); err != nil {
		t.Fatal(err)
	}
	if _, file = insertedMedia(t, hypervisor, machine); file != iso {
		t.Fatalf("inserted media = %q, want the local ISO", file)
	}
	if nodes := namedNodes(t, hypervisor, machine); len(nodes) != 0 {
		t.Fatalf("URL node outlived its media: %v", nodes)
	}
	if err := hypervisor.ChangeCDROMMedia(machine, "c0", vm.MediaSource{URL: server.URL + "/third.iso"}); err != nil {
		t.Fatal(err)
	}
	if err := hypervisor.ChangeCDROMMedia(machine, "c0", vm.MediaSource{}); err != nil {
		t.Fatal(err)
	}
	if node, _ = insertedMedia(t, hypervisor, machine); node != "" {
		t.Fatalf("eject left %q inserted", node)
	}
	if nodes := namedNodes(t, hypervisor, machine); len(nodes) != 0 {
		t.Fatalf("ejected URL node was not released: %v", nodes)
	}
}

func TestQEMUOpensURLMediaAtLaunch(t *testing.T) {
	server := mediaServer(t)
	settings := config.Default(t.TempDir())
	drive := newTestHypervisor(settings).cdromDrive(vm.CDROM{URL: server.URL + "/boot.iso"}, "install")
	hypervisor, machine := startQEMUWithCDROM(t, "-drive", drive, "-device", "scsi-cd,drive=install,bus=scsi0.0,id="+cdromDeviceID(0))
	if _, file := insertedMedia(t, hypervisor, machine); !strings.Contains(file, "/boot.iso") {
		t.Fatalf("launch media = %q, want the URL", file)
	}
}

func TestChangeCDROMMediaAcceptsSelfSignedHTTPS(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		http.ServeContent(response, request, "install.iso", time.Time{}, bytes.NewReader(make([]byte, 1<<20)))
	}))
	t.Cleanup(server.Close)
	hypervisor, machine := startQEMUWithCDROM(t, "-device", "scsi-cd,bus=scsi0.0,id="+cdromDeviceID(0))
	if err := hypervisor.ChangeCDROMMedia(machine, "c0", vm.MediaSource{URL: server.URL + "/secure.iso"}); err != nil {
		t.Fatal(err)
	}
	if _, file := insertedMedia(t, hypervisor, machine); !strings.Contains(file, "/secure.iso") {
		t.Fatalf("inserted media = %q, want the HTTPS URL", file)
	}
}

func TestQEMUIgnoresLegacyModeCDOverridesOnUEFIFirmware(t *testing.T) {
	settings := config.Default(t.TempDir())
	qemu := newTestHypervisor(settings)
	disk, cdrom := "nvme,drive=disk0,id=diskdev0,serial=LAB-OS-0001", "scsi-cd,drive=install,bus=scsi0.0,id=cdromdev0"
	for _, test := range []struct {
		name     string
		firmware vm.Firmware
		mode     vm.BootMode
		first    string
	}{
		{"UEFI firmware, Legacy override", vm.FirmwareUEFI, vm.BootModeLegacy, disk},
		{"UEFI firmware, UEFI override", vm.FirmwareUEFI, vm.BootModeUEFI, cdrom},
		{"UEFI firmware, IPMI override without a mode", vm.FirmwareUEFI, vm.BootModeUnset, cdrom},
		{"BIOS firmware, Legacy override", vm.FirmwareBIOS, vm.BootModeLegacy, cdrom},
	} {
		machine := vm.VirtualMachine{
			ID: "machine-id", Firmware: test.firmware,
			Disks:  []vm.Disk{{ID: "d0", Bus: vm.DiskBusNVMe, Serial: "LAB-OS-0001"}},
			CDROMs: []vm.CDROM{{ID: "c0", URL: "http://media.example/install.iso"}},
			IPMI:   vm.IPMIConfig{BootDevice: vm.BootDeviceCDROM, BootMode: test.mode, BootTarget: "UsbCd"},
		}
		if indexes := bootIndexes(t, qemu.arguments(machine)); indexes[test.first] != 0 {
			t.Errorf("%s: first boot device should be %q: %v", test.name, test.first, indexes)
		}
	}
}

// QEMU's curl driver stalls guest reads intermittently with its default
// 256 KiB readahead, so URL media always carries an explicit readahead
// and request timeout, both at launch and when inserted live.
func TestURLMediaUsesConfiguredReadaheadAndTimeout(t *testing.T) {
	settings := config.Default(t.TempDir())
	settings.URLMedia = config.URLMedia{ReadaheadKiB: 8192, TimeoutSeconds: 45}
	qemu := newTestHypervisor(settings)
	drive := qemu.cdromDrive(vm.CDROM{URL: "http://media.example/a.iso"}, "install")
	if !strings.Contains(drive, ",file.readahead=8388608,file.timeout=45,") {
		t.Fatalf("launch drive lacks readahead and timeout: %q", drive)
	}
	node := qemu.curlBlockdev("https://media.example/a.iso")
	if node["readahead"] != 8388608 || node["timeout"] != 45 || node["sslverify"] != false || node["driver"] != "https" {
		t.Fatalf("live blockdev = %#v", node)
	}
	if defaults := config.Default("").URLMedia; defaults.ReadaheadBytes() != 4<<20 || defaults.TimeoutSeconds != 30 {
		t.Fatalf("URL media defaults = %+v", defaults)
	}
}

func TestQEMUAcceptsURLMediaTuningAtLaunchAndLive(t *testing.T) {
	server := mediaServer(t)
	settings := config.Default(t.TempDir())
	drive := newTestHypervisor(settings).cdromDrive(vm.CDROM{URL: server.URL + "/boot.iso"}, "install")
	hypervisor, machine := startQEMUWithCDROM(t, "-drive", drive, "-device", "scsi-cd,drive=install,bus=scsi0.0,id="+cdromDeviceID(0))
	if _, file := insertedMedia(t, hypervisor, machine); !strings.Contains(file, "/boot.iso") {
		t.Fatalf("launch media = %q", file)
	}
	if err := hypervisor.ChangeCDROMMedia(machine, "c0", vm.MediaSource{URL: server.URL + "/live.iso"}); err != nil {
		t.Fatal(err)
	}
	// QEMU validates but does not report these weak curl options, so
	// acceptance is what can be checked here.
	if _, file := insertedMedia(t, hypervisor, machine); !strings.Contains(file, "/live.iso") {
		t.Fatalf("live media = %q", file)
	}
}
