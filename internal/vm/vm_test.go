package vm

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/roflware/app-runner/internal/cloudinit"
	"github.com/roflware/app-runner/internal/config"
	"github.com/roflware/app-runner/internal/validate"
)

type memoryVMStore struct {
	vms []VirtualMachine
}

type fakeVMNetworkLifecycle struct {
	prepared []string
	released []string
	err      error
}

func (l *fakeVMNetworkLifecycle) Prepare(vm VirtualMachine) error {
	l.prepared = append(l.prepared, vm.ID)
	return l.err
}

func (l *fakeVMNetworkLifecycle) Release(vm VirtualMachine) {
	l.released = append(l.released, vm.ID)
}

func (s *memoryVMStore) Load() ([]VirtualMachine, error) {
	return slices.Clone(s.vms), nil
}

func (s *memoryVMStore) Save(vms []VirtualMachine) error {
	s.vms = slices.Clone(vms)
	return nil
}

type fakeHypervisor struct {
	running      map[int]bool
	nextPID      int
	gracefulStop bool
	gracefulErr  error
	forcedStop   bool
	reset        bool
	bootOrders   []uint8
	bootOrderErr error
	onExit       func(int, error)
	changedCDROM string
	changedMedia MediaSource
	linkedSource string
}

func newFakeHypervisor() *fakeHypervisor {
	return &fakeHypervisor{running: map[int]bool{}, nextPID: 1200}
}

func (h *fakeHypervisor) CreateDisk(_ context.Context, path string, _ uint32) error {
	return os.WriteFile(path, []byte("qcow2"), 0o600)
}

func (h *fakeHypervisor) CreateLinkedDisk(_ context.Context, path, backingPath string, _ uint32) error {
	h.linkedSource = backingPath
	return os.WriteFile(path, []byte("linked qcow2"), 0o600)
}

func (h *fakeHypervisor) Start(_ VirtualMachine, onExit func(int, error)) (int, error) {
	h.nextPID++
	h.running[h.nextPID] = true
	h.onExit = onExit
	return h.nextPID, nil
}

func (h *fakeHypervisor) IsRunning(vm VirtualMachine) bool {
	return h.running[vm.PID]
}

func (h *fakeHypervisor) GracefulStop(vm VirtualMachine) error {
	h.gracefulStop = true
	return h.gracefulErr
}

func (h *fakeHypervisor) ForceStop(vm VirtualMachine) error {
	h.forcedStop = true
	delete(h.running, vm.PID)
	if h.onExit != nil {
		// QEMU's reaper reports the exit asynchronously, as the real hypervisor does.
		go h.onExit(vm.PID, errors.New("signal: killed"))
	}
	return nil
}

func (h *fakeHypervisor) Reset(VirtualMachine) error {
	h.reset = true
	return nil
}

func (h *fakeHypervisor) InjectNMI(VirtualMachine) error {
	return nil
}

func (h *fakeHypervisor) SetBootOrder(vm VirtualMachine) error {
	h.bootOrders = append(h.bootOrders, vm.IPMI.BootDevice)
	return h.bootOrderErr
}

func (h *fakeHypervisor) ChangeCDROMMedia(_ VirtualMachine, cdromID string, media MediaSource) error {
	h.changedCDROM = cdromID
	h.changedMedia = media
	return nil
}

func ptr[T any](value T) *T { return &value }

func testCapabilities() HostCapabilities {
	return HostCapabilities{QEMUAvailable: true, KVMAvailable: true}
}

// fakeProbeMediaURL accepts URLs on media.example and refuses the rest.
func fakeProbeMediaURL(_ context.Context, url string) error {
	if strings.Contains(url, "://media.example/") {
		return nil
	}
	return errors.New("connection refused")
}

func newTestVMManager(t *testing.T) (*Manager, *fakeHypervisor, config.Config) {
	t.Helper()
	workingDirectory := t.TempDir()
	settings := config.Default(workingDirectory)
	if err := config.PrepareDirectories(settings); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(settings.ISODir, "installer.iso"), []byte("iso"), 0o600); err != nil {
		t.Fatal(err)
	}
	hypervisor := newFakeHypervisor()
	manager, err := NewManager(ManagerOptions{
		Settings: settings, Store: &memoryVMStore{}, Hypervisor: hypervisor, Capabilities: testCapabilities,
		BridgeCapability: func(string) (bool, string) { return true, "" },
	})
	if err != nil {
		t.Fatal(err)
	}
	manager.newID = func() (string, error) { return "vm-id", nil }
	manager.probeMediaURL = fakeProbeMediaURL
	manager.now = func() time.Time { return time.Date(2026, 8, 19, 1, 2, 3, 0, time.UTC) }
	return manager, hypervisor, settings
}

// installerVMOptions describes a conventional VM: one disk, one installer
// CD-ROM, and one NAT interface.
func installerVMOptions(name string) CreateOptions {
	return CreateOptions{
		Name: name, CPUs: 2, MemoryMiB: 2048,
		Disks:  []DiskSpec{{SizeGiB: 20}},
		CDROMs: []CDROMSpec{{ISOName: "installer.iso"}},
		NICs:   []NICSpec{{Mode: NetworkModeNAT}},
	}
}

func bridgedVMOptions(name, bridge string) CreateOptions {
	options := installerVMOptions(name)
	options.NICs = []NICSpec{{Mode: NetworkModeBridge, BridgeName: bridge}}
	return options
}

func TestVMManagerLifecycle(t *testing.T) {
	manager, hypervisor, _ := newTestVMManager(t)
	vm, err := manager.Create(context.Background(), installerVMOptions("Development"))
	if err != nil {
		t.Fatalf("Create returned an error: %v", err)
	}
	if vm.Status != StatusStopped || vm.ID != "vm-id" || vm.Firmware != FirmwareBIOS {
		t.Fatalf("unexpected created VM: %#v", vm)
	}
	if len(vm.Disks) != 1 || len(vm.CDROMs) != 1 || len(vm.NICs) != 1 || vm.NICs[0].MACAddress == "" {
		t.Fatalf("created VM does not expose its devices: %#v", vm)
	}
	if _, err := os.Stat(manager.diskPath(vm.ID, vm.Disks[0])); err != nil {
		t.Fatalf("disk was not created: %v", err)
	}

	vm, err = manager.Start(vm.ID)
	if err != nil {
		t.Fatalf("Start returned an error: %v", err)
	}
	if vm.Status != StatusRunning || vm.PID == 0 {
		t.Fatalf("VM was not marked running: %#v", vm)
	}

	vm, err = manager.Stop(vm.ID, false, 0)
	if err != nil {
		t.Fatalf("graceful Stop returned an error: %v", err)
	}
	if !hypervisor.gracefulStop || vm.Status != StatusStopping {
		t.Fatalf("graceful stop was not requested: %#v", vm)
	}
	hypervisor.running[vm.PID] = false
	hypervisor.onExit(vm.PID, nil)

	vm, err = manager.Get(vm.ID)
	if err != nil || vm.Status != StatusStopped {
		t.Fatalf("VM did not transition to stopped: %#v, %v", vm, err)
	}
	if err := manager.Delete(vm.ID); err != nil {
		t.Fatalf("Delete returned an error: %v", err)
	}
	if _, err := manager.Get(vm.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted VM is still present: %v", err)
	}
}

func TestVMManagerAllowsVMsWithoutDevices(t *testing.T) {
	manager, _, _ := newTestVMManager(t)
	vm, err := manager.Create(context.Background(), CreateOptions{Name: "bare", CPUs: 1, MemoryMiB: 512})
	if err != nil {
		t.Fatalf("Create returned an error: %v", err)
	}
	if len(vm.Disks) != 0 || len(vm.CDROMs) != 0 || len(vm.NICs) != 0 {
		t.Fatalf("device-less VM gained implied devices: %#v", vm)
	}
	if _, err := manager.Start(vm.ID); err != nil {
		t.Fatalf("device-less VM could not start: %v", err)
	}
	if _, err := manager.Stop(vm.ID, true, 0); err != nil {
		t.Fatal(err)
	}
	if err := manager.Delete(vm.ID); err != nil {
		t.Fatal(err)
	}
}

func TestVMManagerCreatesCloudImageVMAsLinkedUEFIDisk(t *testing.T) {
	manager, hypervisor, settings := newTestVMManager(t)
	cloudImageDirectory := filepath.Join(settings.ISODir, "cloud")
	if err := os.MkdirAll(cloudImageDirectory, 0o750); err != nil {
		t.Fatal(err)
	}
	cloudImagePath := filepath.Join(cloudImageDirectory, "ubuntu.img")
	if err := os.WriteFile(cloudImagePath, []byte("backing qcow2"), 0o600); err != nil {
		t.Fatal(err)
	}
	manager.settings.UEFICodePath = filepath.Join(settings.StateDir, "OVMF_CODE.fd")
	manager.settings.UEFIVarsPath = filepath.Join(settings.StateDir, "OVMF_VARS.fd")
	if err := os.WriteFile(manager.settings.UEFICodePath, []byte("code"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manager.settings.UEFIVarsPath, []byte("vars"), 0o600); err != nil {
		t.Fatal(err)
	}

	vm, err := manager.Create(context.Background(), CreateOptions{
		Name: "ubuntu-cloud", CPUs: 2, MemoryMiB: 2048,
		Disks:     []DiskSpec{{SizeGiB: 20, SourceImage: "cloud/ubuntu.img"}},
		NICs:      []NICSpec{{Mode: NetworkModeNAT}},
		CloudInit: CloudInit{Enabled: true, UserData: "#cloud-config\n"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if hypervisor.linkedSource != cloudImagePath {
		t.Fatalf("linked backing path = %q, want %q", hypervisor.linkedSource, cloudImagePath)
	}
	if vm.Disks[0].SourceImage != "cloud/ubuntu.img" || vm.Firmware != FirmwareUEFI || len(vm.CDROMs) != 0 {
		t.Fatalf("unexpected cloud-image VM: %#v", vm)
	}
	contents, err := os.ReadFile(manager.uefiVars(vm.ID))
	if err != nil || string(contents) != "vars" {
		t.Fatalf("UEFI variable store = %q, %v", contents, err)
	}
	if _, err := manager.Start(vm.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Stop(vm.ID, true, 0); err != nil {
		t.Fatal(err)
	}
	if err := manager.Delete(vm.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(manager.uefiVars(vm.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted VM retained UEFI variables: %v", err)
	}
}

func TestVMManagerListsNestedCloudDiskImages(t *testing.T) {
	manager, _, settings := newTestVMManager(t)
	directory := filepath.Join(settings.ISODir, "ubuntu")
	if err := os.MkdirAll(directory, 0o750); err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string]string{"server.img": "img", "server.qcow2": "qcow2", "notes.txt": "ignored"} {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	images, err := manager.ListDiskImages()
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 2 || images[0].Name != "ubuntu/server.img" || images[1].Name != "ubuntu/server.qcow2" {
		t.Fatalf("unexpected disk images: %#v", images)
	}
}

func TestVMManagerRebootsOnlyRunningVMs(t *testing.T) {
	manager, hypervisor, _ := newTestVMManager(t)
	vm, err := manager.Create(context.Background(), installerVMOptions("reboot-vm"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Reboot(vm.ID); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("rebooting a stopped VM returned %v", err)
	}
	vm, err = manager.Start(vm.ID)
	if err != nil {
		t.Fatal(err)
	}
	vm, err = manager.Reboot(vm.ID)
	if err != nil {
		t.Fatalf("Reboot returned an error: %v", err)
	}
	if !hypervisor.reset || vm.Status != StatusRunning {
		t.Fatalf("running VM was not reset correctly: %#v", vm)
	}
}

func TestVMManagerManagesCloudInitISOThroughoutVMLifecycle(t *testing.T) {
	manager, _, _ := newTestVMManager(t)
	manager.buildCloudInitISO = func(_ context.Context, destination string, options cloudinit.ISOOptions) error {
		contents := strings.Join([]string{options.InstanceID, options.Hostname, options.UserData}, "\n")
		return os.WriteFile(destination, []byte(contents), 0o640)
	}
	options := installerVMOptions("cloud-vm")
	options.CloudInit = CloudInit{Enabled: true, UserData: "#cloud-config\npackages: [curl]\n"}
	vm, err := manager.Create(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	assertCloudInitISOContents(t, manager.cloudInitISO(vm.ID), "vm-id\ncloud-vm\n#cloud-config\npackages: [curl]\n")

	vm, err = manager.ConfigureCloudInit(context.Background(), vm.ID, CloudInit{Enabled: true, UserData: "#!/bin/sh\necho ready\n"})
	if err != nil {
		t.Fatal(err)
	}
	assertCloudInitISOContents(t, manager.cloudInitISO(vm.ID), "vm-id\ncloud-vm\n#!/bin/sh\necho ready\n")
	vm, err = manager.Update(vm.ID, Update{Name: ptr("renamed-cloud-vm")})
	if err != nil {
		t.Fatal(err)
	}
	assertCloudInitISOContents(t, manager.cloudInitISO(vm.ID), "vm-id\nrenamed-cloud-vm\n#!/bin/sh\necho ready\n")

	manager.newID = func() (string, error) { return "cloud-clone-id", nil }
	clone, err := manager.Clone(context.Background(), vm.ID, "cloud-vm-copy")
	if err != nil {
		t.Fatal(err)
	}
	if clone.CloudInit != vm.CloudInit {
		t.Fatalf("clone cloud-init configuration = %#v, want %#v", clone.CloudInit, vm.CloudInit)
	}
	assertCloudInitISOContents(t, manager.cloudInitISO(clone.ID), "cloud-clone-id\ncloud-vm-copy\n#!/bin/sh\necho ready\n")
	if err := manager.Delete(clone.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(manager.cloudInitISO(clone.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted clone retained its cloud-init ISO: %v", err)
	}

	vm, err = manager.Start(vm.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ConfigureCloudInit(context.Background(), vm.ID, CloudInit{Enabled: true, UserData: "changed"}); !errors.Is(err, ErrDeviceRunning) {
		t.Fatalf("changing cloud-init on a running VM returned %v", err)
	}
	if _, err := manager.Stop(vm.ID, true, 0); err != nil {
		t.Fatal(err)
	}
	vm, err = manager.ConfigureCloudInit(context.Background(), vm.ID, CloudInit{})
	if err != nil || vm.CloudInit.Enabled {
		t.Fatalf("disable cloud-init = %#v, %v", vm.CloudInit, err)
	}
	if _, err := os.Stat(manager.cloudInitISO(vm.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("disabled VM retained its cloud-init ISO: %v", err)
	}
}

func assertCloudInitISOContents(t *testing.T, path, expected string) {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil || string(contents) != expected {
		t.Fatalf("cloud-init ISO %s = %q, %v; want %q", path, contents, err, expected)
	}
}

func TestVMManagerClonesStoppedVMWithIndependentIdentityAndDisks(t *testing.T) {
	manager, _, settings := newTestVMManager(t)
	if err := os.WriteFile(filepath.Join(settings.ISODir, "tools.iso"), []byte("tools"), 0o600); err != nil {
		t.Fatal(err)
	}
	source, err := manager.Create(context.Background(), bridgedVMOptions("source-vm", "br0"))
	if err != nil {
		t.Fatal(err)
	}
	source, err = manager.Update(source.ID, Update{Description: ptr("Build template")})
	if err != nil {
		t.Fatal(err)
	}
	source, err = manager.AddDisk(context.Background(), source.ID, DiskSpec{SizeGiB: 5})
	if err != nil {
		t.Fatal(err)
	}
	source, err = manager.AddCDROM(source.ID, CDROMSpec{ISOName: "tools.iso"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manager.diskPath(source.ID, source.Disks[0]), []byte("system source"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manager.diskPath(source.ID, source.Disks[1]), []byte("data source"), 0o600); err != nil {
		t.Fatal(err)
	}
	manager.mu.Lock()
	manager.vms[manager.indexByID(source.ID)].IPMI = IPMIConfig{Enabled: true, Address: "192.0.2.10", Username: "admin", Password: "secret"}
	manager.mu.Unlock()
	manager.newID = func() (string, error) { return "clone-id", nil }
	manager.now = func() time.Time { return time.Date(2026, 8, 20, 2, 3, 4, 0, time.UTC) }

	clone, err := manager.Clone(context.Background(), source.ID, "source-vm-copy")
	if err != nil {
		t.Fatalf("Clone returned an error: %v", err)
	}
	if clone.ID != "clone-id" || clone.Name != "source-vm-copy" || clone.Status != StatusStopped {
		t.Fatalf("unexpected cloned VM identity: %#v", clone)
	}
	if len(clone.NICs) != 1 || clone.NICs[0].MACAddress == source.NICs[0].MACAddress || clone.NICs[0].ID == source.NICs[0].ID {
		t.Fatalf("clone did not receive a new interface identity: source=%#v clone=%#v", source.NICs, clone.NICs)
	}
	if clone.NICs[0].MACAddress != NICMACAddress(clone.ID, clone.NICs[0].ID) {
		t.Fatalf("clone MAC address is not derived from its identity: %#v", clone.NICs[0])
	}
	if clone.CreatedAt.Equal(source.CreatedAt) || clone.Description != source.Description || clone.CPUs != source.CPUs || clone.MemoryMiB != source.MemoryMiB {
		t.Fatalf("clone definition was not copied with a new timestamp: %#v", clone)
	}
	if clone.NICs[0].Mode != source.NICs[0].Mode || clone.NICs[0].BridgeName != source.NICs[0].BridgeName || clone.IPMI.Enabled {
		t.Fatalf("clone network identity was not reset correctly: %#v", clone)
	}
	if len(clone.Disks) != len(source.Disks) || clone.Disks[0].ID == source.Disks[0].ID || clone.Disks[1].ID == source.Disks[1].ID {
		t.Fatalf("clone disk definitions are incorrect: source=%#v clone=%#v", source.Disks, clone.Disks)
	}
	if len(clone.CDROMs) != len(source.CDROMs) || clone.CDROMs[0].ID == source.CDROMs[0].ID || clone.CDROMs[1].ISOName != "tools.iso" {
		t.Fatalf("clone CD-ROM definitions are incorrect: source=%#v clone=%#v", source.CDROMs, clone.CDROMs)
	}
	for index, expected := range []string{"system source", "data source"} {
		contents, err := os.ReadFile(manager.diskPath(clone.ID, clone.Disks[index]))
		if err != nil || string(contents) != expected {
			t.Fatalf("cloned disk %d = %q, %v; want %q", index, contents, err, expected)
		}
	}
	if err := os.WriteFile(manager.diskPath(clone.ID, clone.Disks[0]), []byte("changed clone"), 0o600); err != nil {
		t.Fatal(err)
	}
	sourceContents, err := os.ReadFile(manager.diskPath(source.ID, source.Disks[0]))
	if err != nil || string(sourceContents) != "system source" {
		t.Fatalf("clone disk is not independent of its source: %q, %v", sourceContents, err)
	}
	if _, err := manager.Clone(context.Background(), source.ID, "SOURCE-VM-COPY"); !errors.Is(err, ErrNameExists) {
		t.Fatalf("duplicate clone name returned %v", err)
	}
	if _, err := manager.Start(source.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Clone(context.Background(), source.ID, "running-copy"); !errors.Is(err, ErrCloneRunning) {
		t.Fatalf("cloning a running VM returned %v", err)
	}
}

func TestVMManagerRemovesPartialCloneWhenDiskCopyFails(t *testing.T) {
	manager, _, settings := newTestVMManager(t)
	source, err := manager.Create(context.Background(), installerVMOptions("source-vm"))
	if err != nil {
		t.Fatal(err)
	}
	source, err = manager.AddDisk(context.Background(), source.ID, DiskSpec{SizeGiB: 5})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(manager.diskPath(source.ID, source.Disks[1])); err != nil {
		t.Fatal(err)
	}
	manager.newID = func() (string, error) { return "clone-id", nil }

	if _, err := manager.Clone(context.Background(), source.ID, "source-copy"); err == nil {
		t.Fatal("clone unexpectedly succeeded with a missing source disk")
	}
	if leftovers, _ := filepath.Glob(filepath.Join(settings.DiskDir, "clone-id-*.qcow2")); len(leftovers) != 0 {
		t.Fatalf("partial disks were not cleaned up: %v", leftovers)
	}
	if _, err := os.Stat(settings.VMStateDir("clone-id")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial state directory was not cleaned up: %v", err)
	}
	vms, err := manager.List()
	if err != nil || len(vms) != 1 {
		t.Fatalf("partial clone metadata was retained: %#v, %v", vms, err)
	}
}

func TestVMManagerUpdatesSettingsAndDevices(t *testing.T) {
	manager, hypervisor, settings := newTestVMManager(t)
	if err := os.WriteFile(filepath.Join(settings.ISODir, "tools.iso"), []byte("iso"), 0o600); err != nil {
		t.Fatal(err)
	}
	vm, err := manager.Create(context.Background(), installerVMOptions("settings-vm"))
	if err != nil {
		t.Fatal(err)
	}
	nic := vm.NICs[0]
	vm, err = manager.UpdateNIC(vm.ID, nic.ID, NICSpec{Mode: NetworkModeBridge, BridgeName: "br0", MACAddress: "52:54:00:aa:bb:cc"})
	if err != nil || vm.NICs[0].Mode != NetworkModeBridge || vm.NICs[0].BridgeName != "br0" || vm.NICs[0].MACAddress != "52:54:00:aa:bb:cc" {
		t.Fatalf("network interface was not updated: %#v, %v", vm.NICs, err)
	}
	vm, err = manager.Start(vm.ID)
	if err != nil {
		t.Fatal(err)
	}
	vm, err = manager.Update(vm.ID, Update{Name: ptr("renamed-vm"), Description: ptr("Build worker"), CPUs: ptr(uint32(4)), MemoryMiB: ptr(uint32(4096))})
	if err != nil || vm.Name != "renamed-vm" || vm.Description != "Build worker" || vm.CPUs != 4 || vm.MemoryMiB != 4096 {
		t.Fatalf("settings were not persisted while running: %#v, %v", vm, err)
	}
	vm, err = manager.UpdateCDROM(vm.ID, vm.CDROMs[0].ID, CDROMSpec{ISOName: "tools.iso"})
	if err != nil || hypervisor.changedCDROM != vm.CDROMs[0].ID || hypervisor.changedMedia.Path != filepath.Join(settings.ISODir, "tools.iso") {
		t.Fatalf("live CD-ROM update was not applied: %#v, %v", hypervisor, err)
	}
	if _, err := manager.AddDisk(context.Background(), vm.ID, DiskSpec{SizeGiB: 5}); !errors.Is(err, ErrDeviceRunning) {
		t.Fatalf("adding a running disk returned %v", err)
	}
	if _, err := manager.UpdateNIC(vm.ID, nic.ID, NICSpec{Mode: NetworkModeNAT}); !errors.Is(err, ErrDeviceRunning) {
		t.Fatalf("changing a running NIC returned %v", err)
	}
	if _, err := manager.UpdateNIC(vm.ID, nic.ID, NICSpec{Mode: NetworkModeBridge, BridgeName: "br0", MACAddress: "52:54:00:aa:bb:cc"}); err != nil {
		t.Fatalf("saving an unchanged running NIC returned %v", err)
	}
	if _, err := manager.AddNIC(vm.ID, NICSpec{Mode: NetworkModeNAT}); !errors.Is(err, ErrDeviceRunning) {
		t.Fatalf("adding a NIC to a running VM returned %v", err)
	}
	if _, err := manager.Stop(vm.ID, true, 0); err != nil {
		t.Fatal(err)
	}
	vm, err = manager.AddDisk(context.Background(), vm.ID, DiskSpec{SizeGiB: 5})
	if err != nil || len(vm.Disks) != 2 {
		t.Fatalf("data disk was not added: %#v, %v", vm, err)
	}
	dataDisk := vm.Disks[1]
	if _, err := os.Stat(manager.diskPath(vm.ID, dataDisk)); err != nil {
		t.Fatalf("data disk file is missing: %v", err)
	}
	vm, err = manager.RemoveDisk(vm.ID, dataDisk.ID)
	if err != nil || len(vm.Disks) != 1 {
		t.Fatalf("data disk was not removed: %#v, %v", vm, err)
	}
	vm, err = manager.AddCDROM(vm.ID, CDROMSpec{})
	if err != nil || len(vm.CDROMs) != 2 || vm.CDROMs[1].ISOName != "" {
		t.Fatalf("empty CD-ROM was not added: %#v, %v", vm, err)
	}
	vm, err = manager.AddNIC(vm.ID, NICSpec{Mode: NetworkModeBridge, BridgeName: "br1"})
	if err != nil || len(vm.NICs) != 2 || vm.NICs[1].MACAddress == "" || vm.NICs[1].MACAddress == vm.NICs[0].MACAddress {
		t.Fatalf("second NIC was not added with its own MAC address: %#v, %v", vm.NICs, err)
	}
	if bridges := vm.Bridges(); !slices.Equal(bridges, []string{"br0", "br1"}) {
		t.Fatalf("bridges = %v, want [br0 br1]", bridges)
	}
	if _, err := manager.AddNIC(vm.ID, NICSpec{Mode: NetworkModeNAT, MACAddress: "52:54:00:AA:BB:CC"}); err == nil {
		t.Fatal("duplicate MAC address was accepted")
	}
	vm, err = manager.RemoveNIC(vm.ID, vm.NICs[0].ID)
	if err != nil || len(vm.NICs) != 1 || vm.NICs[0].BridgeName != "br1" {
		t.Fatalf("NIC was not removed: %#v, %v", vm.NICs, err)
	}
	vm, err = manager.RemoveDisk(vm.ID, vm.Disks[0].ID)
	if err != nil || len(vm.Disks) != 0 {
		t.Fatalf("last disk could not be removed: %#v, %v", vm.Disks, err)
	}
}

func TestVMManagerPersistsDefinitions(t *testing.T) {
	workingDirectory := t.TempDir()
	settings := config.Default(workingDirectory)
	if err := config.PrepareDirectories(settings); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(settings.ISODir, "installer.iso"), []byte("iso"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewJSONStore(settings.StateDir)
	hypervisor := newFakeHypervisor()
	options := ManagerOptions{Settings: settings, Store: store, Hypervisor: hypervisor, Capabilities: testCapabilities}
	manager, err := NewManager(options)
	if err != nil {
		t.Fatal(err)
	}
	manager.newID = func() (string, error) { return "persistent-id", nil }
	if _, err := manager.Create(context.Background(), bridgedVMOptions("Persistent", "br0")); err != nil {
		t.Fatal(err)
	}

	reloaded, err := NewManager(options)
	if err != nil {
		t.Fatal(err)
	}
	vms, err := reloaded.List()
	if err != nil || len(vms) != 1 || vms[0].ID != "persistent-id" || len(vms[0].NICs) != 1 || vms[0].NICs[0].BridgeName != "br0" {
		t.Fatalf("VM definition was not reloaded: %#v, %v", vms, err)
	}
}

func TestVMManagerRejectsUnavailableBridgeAtStart(t *testing.T) {
	manager, _, _ := newTestVMManager(t)
	manager.bridgeCapability = func(string) (bool, string) { return false, "bridge br0 is unavailable" }
	vm, err := manager.Create(context.Background(), bridgedVMOptions("bridge-vm", "br0"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Start(vm.ID); !errors.Is(err, ErrBridgeUnavailable) {
		t.Fatalf("expected bridge unavailable error, got %v", err)
	}
}

func TestVMManagerCoordinatesBridgeNetworkLifecycle(t *testing.T) {
	manager, _, _ := newTestVMManager(t)
	lifecycle := &fakeVMNetworkLifecycle{}
	manager.networkLifecycle = lifecycle
	vm, err := manager.Create(context.Background(), bridgedVMOptions("dhcp-vm", "br0"))
	if err != nil {
		t.Fatal(err)
	}
	if vm.NICs[0].MACAddress == "" {
		t.Fatal("created VM did not receive a stable MAC address")
	}
	if _, err := manager.Start(vm.ID); err != nil {
		t.Fatal(err)
	}
	if len(lifecycle.prepared) != 1 || lifecycle.prepared[0] != vm.ID {
		t.Fatalf("network was not prepared before start: %#v", lifecycle.prepared)
	}
	if _, err := manager.Stop(vm.ID, true, 0); err != nil {
		t.Fatal(err)
	}
	if len(lifecycle.released) != 1 || lifecycle.released[0] != vm.ID {
		t.Fatalf("network was not released after force stop: %#v", lifecycle.released)
	}
}

func TestVMManagerListsOnlyISOFiles(t *testing.T) {
	manager, _, settings := newTestVMManager(t)
	if err := os.WriteFile(filepath.Join(settings.ISODir, "README.txt"), []byte("ignore"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(settings.ISODir, "SECOND.ISO"), []byte("iso2"), 0o600); err != nil {
		t.Fatal(err)
	}

	images, err := manager.ListISOs()
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 2 || images[0].Name != "installer.iso" || images[1].Name != "SECOND.ISO" {
		t.Fatalf("unexpected ISO list: %#v", images)
	}
}

func TestVMManagerReportsSymlinkedISOTargetSize(t *testing.T) {
	manager, _, settings := newTestVMManager(t)
	targetPath := filepath.Join(t.TempDir(), "large-installer.iso")
	const targetSize = int64(128 * 1024 * 1024)
	if err := os.WriteFile(targetPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(targetPath, targetSize); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(targetPath, filepath.Join(settings.ISODir, "linked.iso")); err != nil {
		t.Fatal(err)
	}

	images, err := manager.ListISOs()
	if err != nil {
		t.Fatal(err)
	}
	linkedIndex := slices.IndexFunc(images, func(image ISOImage) bool { return image.Name == "linked.iso" })
	if linkedIndex == -1 {
		t.Fatalf("symlinked ISO is missing from the list: %#v", images)
	}
	if images[linkedIndex].SizeBytes != uint64(targetSize) {
		t.Fatalf("symlinked ISO size = %d, want target size %d", images[linkedIndex].SizeBytes, targetSize)
	}
}

func TestVMManagerRejectsNamesThatCannotBeDNSLabels(t *testing.T) {
	manager, _, _ := newTestVMManager(t)
	for _, name := range []string{"has spaces", "-leading", "trailing-", "under_score"} {
		_, err := manager.Create(context.Background(), installerVMOptions(name))
		var fieldErr *validate.FieldError
		if !errors.As(err, &fieldErr) || fieldErr.Field != "name" {
			t.Fatalf("invalid DNS name %q was not rejected as a name field error: %v", name, err)
		}
	}
}

func TestVMManagerRejectsInvalidDevices(t *testing.T) {
	manager, _, _ := newTestVMManager(t)
	for name, options := range map[string]CreateOptions{
		"oversized disk":       {Name: "a", CPUs: 1, MemoryMiB: 512, Disks: []DiskSpec{{SizeGiB: 4096}}},
		"missing cloud image":  {Name: "b", CPUs: 1, MemoryMiB: 512, Disks: []DiskSpec{{SizeGiB: 10, SourceImage: "missing.img"}}},
		"missing ISO":          {Name: "c", CPUs: 1, MemoryMiB: 512, CDROMs: []CDROMSpec{{ISOName: "missing.iso"}}},
		"bridge without name":  {Name: "d", CPUs: 1, MemoryMiB: 512, NICs: []NICSpec{{Mode: NetworkModeBridge}}},
		"unknown network mode": {Name: "e", CPUs: 1, MemoryMiB: 512, NICs: []NICSpec{{Mode: "vlan"}}},
		"multicast MAC":        {Name: "f", CPUs: 1, MemoryMiB: 512, NICs: []NICSpec{{Mode: NetworkModeNAT, MACAddress: "01:00:00:00:00:01"}}},
	} {
		_, err := manager.Create(context.Background(), options)
		var fieldErr *validate.FieldError
		if !errors.As(err, &fieldErr) {
			t.Errorf("%s was not rejected as a field error: %v", name, err)
		}
	}
	if vms, _ := manager.List(); len(vms) != 0 {
		t.Fatalf("rejected VMs were created: %#v", vms)
	}
}

func TestForceStopWaitsForExitBeforeRestart(t *testing.T) {
	manager, hypervisor, _ := newTestVMManager(t)
	vm, err := manager.Create(context.Background(), installerVMOptions("cycle"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Start(vm.ID); err != nil {
		t.Fatal(err)
	}
	stopped, err := manager.Stop(vm.ID, true, 0)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.Status != StatusStopped || stopped.PID != 0 || stopped.LastError != "" {
		t.Fatalf("forced stop should wait for the exit without recording an error: %#v", stopped)
	}
	if _, ok := manager.exits[vm.ID]; ok {
		t.Fatal("exit signal was not cleared")
	}
	restarted, err := manager.Start(vm.ID)
	if err != nil {
		t.Fatalf("restart after forced stop: %v", err)
	}
	if restarted.Status != StatusRunning || !hypervisor.IsRunning(restarted) {
		t.Fatalf("VM did not restart: %#v", restarted)
	}
}

func TestForceStopTimesOutWithoutExitCallback(t *testing.T) {
	manager, hypervisor, _ := newTestVMManager(t)
	manager.forceStopTimeout = 10 * time.Millisecond
	vm, err := manager.Create(context.Background(), installerVMOptions("stuck"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Start(vm.ID); err != nil {
		t.Fatal(err)
	}
	hypervisor.onExit = nil // the reaper never reports
	stopped, err := manager.Stop(vm.ID, true, 0)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.Status != StatusStopped || stopped.PID != 0 {
		t.Fatalf("forced stop should give up waiting and report stopped: %#v", stopped)
	}
}

func TestVMManagerStaysResponsiveWhileCloningDisks(t *testing.T) {
	manager, _, _ := newTestVMManager(t)
	source, err := manager.Create(context.Background(), installerVMOptions("template"))
	if err != nil {
		t.Fatal(err)
	}
	copying := make(chan struct{})
	release := make(chan struct{})
	manager.copyFile = func(ctx context.Context, sourcePath, destinationPath string) error {
		close(copying)
		<-release
		return copyFile(ctx, sourcePath, destinationPath)
	}
	manager.newID = func() (string, error) { return "clone-id", nil }
	cloneResult := make(chan error, 1)
	go func() {
		_, err := manager.Clone(context.Background(), source.ID, "template-copy")
		cloneResult <- err
	}()
	<-copying

	// The copy is in progress with the lock released: reads succeed, the
	// clone is not yet listed, and the source is protected from changes.
	vms, err := manager.List()
	if err != nil || len(vms) != 1 {
		t.Fatalf("List during clone = %#v, %v", vms, err)
	}
	if _, err := manager.Start(source.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("starting the clone source returned %v, want busy", err)
	}
	if err := manager.Delete(source.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("deleting the clone source returned %v, want busy", err)
	}
	if _, err := manager.Create(context.Background(), installerVMOptions("template-copy")); !errors.Is(err, ErrNameExists) {
		t.Fatalf("reusing the reserved clone name returned %v", err)
	}
	close(release)
	if err := <-cloneResult; err != nil {
		t.Fatalf("Clone returned an error: %v", err)
	}
	vms, err = manager.List()
	if err != nil || len(vms) != 2 {
		t.Fatalf("clone was not listed after completion: %#v, %v", vms, err)
	}
	if _, err := manager.Start(source.ID); err != nil {
		t.Fatalf("source remained busy after the clone finished: %v", err)
	}
}

func TestGracefulStopEscalatesToForceAfterTimeout(t *testing.T) {
	manager, hypervisor, _ := newTestVMManager(t)
	vm, err := manager.Create(context.Background(), installerVMOptions("stubborn"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Start(vm.ID); err != nil {
		t.Fatal(err)
	}
	stopping, err := manager.Stop(vm.ID, false, 20*time.Millisecond)
	if err != nil || stopping.Status != StatusStopping || hypervisor.forcedStop {
		t.Fatalf("graceful stop = %#v, %v (forced=%v)", stopping, err, hypervisor.forcedStop)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		current, err := manager.Get(vm.ID)
		if err != nil {
			t.Fatal(err)
		}
		if current.Status == StatusStopped {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("VM was not forced off after the shutdown timeout: %#v", current)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !hypervisor.forcedStop {
		t.Fatal("timeout expiry did not force the VM off")
	}

	// A guest that shuts down in time is never forced.
	hypervisor.forcedStop = false
	if _, err := manager.Start(vm.ID); err != nil {
		t.Fatal(err)
	}
	stopping, err = manager.Stop(vm.ID, false, 50*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	hypervisor.running[stopping.PID] = false
	hypervisor.onExit(stopping.PID, nil)
	time.Sleep(80 * time.Millisecond)
	if hypervisor.forcedStop {
		t.Fatal("a guest that exited before the deadline was still forced off")
	}
}

func TestVMManagerUpdateChangesOnlyPresentFields(t *testing.T) {
	manager, _, _ := newTestVMManager(t)
	vm, err := manager.Create(context.Background(), installerVMOptions("partial"))
	if err != nil {
		t.Fatal(err)
	}
	updated, err := manager.Update(vm.ID, Update{MemoryMiB: ptr(uint32(4096))})
	if err != nil || updated.MemoryMiB != 4096 || updated.Name != "partial" || updated.CPUs != vm.CPUs {
		t.Fatalf("partial update changed other fields: %#v, %v", updated, err)
	}
	if _, err := manager.Update(vm.ID, Update{CPUs: ptr(uint32(0))}); err == nil {
		t.Fatal("invalid CPU count was accepted")
	}
	if _, err := manager.Update(vm.ID, Update{}); err != nil {
		t.Fatalf("empty update returned %v", err)
	}
}

func TestVMManagerReportsLeasedAddressesPerInterface(t *testing.T) {
	manager, _, _ := newTestVMManager(t)
	manager.addresses = func(bridge, macAddress string) []string {
		if bridge == "br0" {
			return []string{"192.168.100.50"}
		}
		return nil
	}
	vm, err := manager.Create(context.Background(), bridgedVMOptions("leased", "br0"))
	if err != nil {
		t.Fatal(err)
	}
	vm, err = manager.AddNIC(vm.ID, NICSpec{Mode: NetworkModeNAT})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(vm.NICs[0].Addresses, []string{"192.168.100.50"}) || len(vm.NICs[1].Addresses) != 0 {
		t.Fatalf("addresses were not resolved per interface: %#v", vm.NICs)
	}
	listed, err := manager.List()
	if err != nil || !slices.Equal(listed[0].NICs[0].Addresses, []string{"192.168.100.50"}) {
		t.Fatalf("List did not resolve addresses: %#v, %v", listed, err)
	}
}

type fakeIPMIController struct {
	configured []VirtualMachine
	disabled   []VirtualMachine
}

func (c *fakeIPMIController) Configure(vm VirtualMachine) error {
	c.configured = append(c.configured, vm)
	return nil
}
func (c *fakeIPMIController) Disable(vm VirtualMachine)    { c.disabled = append(c.disabled, vm) }
func (c *fakeIPMIController) Status(string) (bool, string) { return true, "" }

func TestVMManagerConfiguresAndRetainsIPMICredentials(t *testing.T) {
	manager, _, _ := newTestVMManager(t)
	controller := &fakeIPMIController{}
	manager.ipmi = controller
	vm, err := manager.Create(context.Background(), installerVMOptions("ipmi-vm"))
	if err != nil {
		t.Fatal(err)
	}
	configured, err := manager.ConfigureIPMI(vm.ID, IPMIConfig{
		Enabled: true, BridgeName: "br0", Address: "192.168.50.2", Username: "admin", Password: "secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !configured.IPMI.Enabled || configured.IPMI.Password != "secret" || len(controller.configured) != 1 {
		t.Fatalf("unexpected IPMI configuration: %#v controller=%#v", configured.IPMI, controller)
	}
	configured, err = manager.ConfigureIPMI(vm.ID, IPMIConfig{
		Enabled: true, BridgeName: "br0", Address: "192.168.50.3", Username: "operator",
	})
	if err != nil {
		t.Fatal(err)
	}
	if configured.IPMI.Password != "secret" {
		t.Fatalf("blank password did not retain the credential: %#v", configured.IPMI)
	}
}

func TestValidateIPMIConfigRejectsInvalidEndpoint(t *testing.T) {
	err := validateIPMIConfig(IPMIConfig{Enabled: true, BridgeName: "br0", Address: "not-an-ip", Username: "admin", Password: "secret"})
	if err == nil {
		t.Fatal("invalid IPMI address was accepted")
	}
}

// A one-shot IPMI boot device applies to exactly one boot. QEMU keeps the
// boot order of the last reset, so after the boot that uses the override the
// running VM must be returned to its default order, or a guest-initiated
// reboot would boot from the override again.
func TestOneShotIPMIBootDeviceAppliesToOneBoot(t *testing.T) {
	const pxe = 1
	manager, hypervisor, _ := newTestVMManager(t)
	machine, err := manager.Create(context.Background(), installerVMOptions("node"))
	if err != nil {
		t.Fatal(err)
	}

	// Set while stopped: the launch uses it, then the order is restored.
	if err := manager.SetIPMIBootFlags(machine.ID, pxe, false, false); err != nil {
		t.Fatal(err)
	}
	if len(hypervisor.bootOrders) != 0 {
		t.Fatalf("boot order changed on a stopped VM: %v", hypervisor.bootOrders)
	}
	started, err := manager.Start(machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	if started.IPMI.BootDevice != 0 || !slices.Equal(hypervisor.bootOrders, []uint8{0}) {
		t.Fatalf("one-shot boot device survived the launch: device %d, orders %v", started.IPMI.BootDevice, hypervisor.bootOrders)
	}

	// Set while running: it is applied for the next reset, which uses it.
	hypervisor.bootOrders = nil
	if err := manager.SetIPMIBootFlags(machine.ID, pxe, false, false); err != nil {
		t.Fatal(err)
	}
	if err := manager.Reset(machine.ID); err != nil {
		t.Fatal(err)
	}
	reset, _ := manager.Get(machine.ID)
	if !hypervisor.reset || reset.IPMI.BootDevice != 0 || !slices.Equal(hypervisor.bootOrders, []uint8{pxe, 0}) {
		t.Fatalf("one-shot boot device across a reset: device %d, orders %v", reset.IPMI.BootDevice, hypervisor.bootOrders)
	}

	// A persistent device stays selected and is never reverted.
	hypervisor.bootOrders = nil
	if err := manager.SetIPMIBootFlags(machine.ID, pxe, true, false); err != nil {
		t.Fatal(err)
	}
	if err := manager.Reset(machine.ID); err != nil {
		t.Fatal(err)
	}
	persistent, _ := manager.Get(machine.ID)
	if persistent.IPMI.BootDevice != pxe || !slices.Equal(hypervisor.bootOrders, []uint8{pxe}) {
		t.Fatalf("persistent boot device: device %d, orders %v", persistent.IPMI.BootDevice, hypervisor.bootOrders)
	}

	hypervisor.bootOrderErr = errors.New("QMP unavailable")
	if err := manager.SetIPMIBootFlags(machine.ID, 2, false, false); err == nil {
		t.Fatal("a boot device that could not reach the running VM was reported as applied")
	}
}

func TestVMManagerCreatesNVMeDisksWithSerials(t *testing.T) {
	manager, _, _ := newTestVMManager(t)
	options := installerVMOptions("nvme")
	options.Disks = []DiskSpec{
		{SizeGiB: 894, Bus: DiskBusNVMe, Serial: " LAB-OS-0001 "},
		{SizeGiB: 1788, Bus: DiskBusNVMe, Serial: "LAB-DATA-0001"},
		{SizeGiB: 20, Bus: DiskBusNVMe},
		{SizeGiB: 20},
	}
	machine, err := manager.Create(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	disks := machine.Disks
	if disks[0].Bus != DiskBusNVMe || disks[0].Serial != "LAB-OS-0001" || disks[1].Serial != "LAB-DATA-0001" {
		t.Fatalf("NVMe disks lost their bus or serial: %#v", disks)
	}
	if disks[2].Serial == "" || len(disks[2].Serial) > validate.MaxDiskSerialLength || validate.DiskSerial(disks[2].Serial) != nil {
		t.Fatalf("an NVMe disk without a serial needs a valid generated one: %#v", disks[2])
	}
	if disks[3].Bus != DiskBusVirtio || disks[3].Serial != "" {
		t.Fatalf("disks default to virtio without a serial: %#v", disks[3])
	}

	machine, err = manager.AddDisk(context.Background(), machine.ID, DiskSpec{SizeGiB: 1788, Bus: DiskBusNVMe, Serial: "LAB-DATA-0002"})
	if err != nil || machine.Disks[4].Serial != "LAB-DATA-0002" {
		t.Fatalf("AddDisk did not attach an NVMe disk: %#v, %v", machine.Disks, err)
	}
	_, err = manager.AddDisk(context.Background(), machine.ID, DiskSpec{SizeGiB: 1, Bus: DiskBusNVMe, Serial: "lab-data-0002"})
	var fieldErr *validate.FieldError
	if !errors.As(err, &fieldErr) || fieldErr.Field != "serial" {
		t.Fatalf("a serial already used by the VM must be rejected: %v", err)
	}
}

func TestVMManagerRejectsInvalidDiskBusesAndSerials(t *testing.T) {
	manager, _, _ := newTestVMManager(t)
	for name, disks := range map[string][]DiskSpec{
		"unknown bus":       {{SizeGiB: 1, Bus: "ide"}},
		"serial with comma": {{SizeGiB: 1, Bus: DiskBusNVMe, Serial: "A,drive=x"}},
		"serial too long":   {{SizeGiB: 1, Bus: DiskBusNVMe, Serial: strings.Repeat("S", 21)}},
		"duplicate serials": {{SizeGiB: 1, Bus: DiskBusNVMe, Serial: "SAME"}, {SizeGiB: 1, Bus: DiskBusVirtio, Serial: "same"}},
	} {
		options := installerVMOptions("disks")
		options.Disks = disks
		_, err := manager.Create(context.Background(), options)
		var fieldErr *validate.FieldError
		if !errors.As(err, &fieldErr) {
			t.Errorf("%s was not rejected as a field error: %v", name, err)
		}
	}
}

func TestStoredDisksWithoutABusLoadAsVirtio(t *testing.T) {
	store := &memoryVMStore{vms: []VirtualMachine{{
		ID: "old", Name: "old", CPUs: 1, MemoryMiB: 512, Status: StatusStopped,
		Disks: []Disk{{ID: "d0", SizeGiB: 10}},
	}}}
	settings := config.Default(t.TempDir())
	manager, err := NewManager(ManagerOptions{Settings: settings, Store: store, Hypervisor: newFakeHypervisor(), Capabilities: testCapabilities})
	if err != nil {
		t.Fatal(err)
	}
	machine, err := manager.Get("old")
	if err != nil || machine.Disks[0].Bus != DiskBusVirtio || machine.Disks[0].Serial != "" {
		t.Fatalf("stored disk did not load as virtio: %#v, %v", machine.Disks, err)
	}
}

func TestVMManagerStreamsCDROMMediaFromURLs(t *testing.T) {
	manager, hypervisor, settings := newTestVMManager(t)
	options := installerVMOptions("stream")
	options.CDROMs = []CDROMSpec{{URL: " http://media.example/install.iso "}}
	machine, err := manager.Create(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if machine.CDROMs[0].URL != "http://media.example/install.iso" || machine.CDROMs[0].ISOName != "" || !machine.CDROMs[0].HasMedia() {
		t.Fatalf("CD-ROM URL was not stored: %#v", machine.CDROMs)
	}
	if _, err := manager.Start(machine.ID); err != nil {
		t.Fatal(err)
	}

	machine, err = manager.UpdateCDROM(machine.ID, machine.CDROMs[0].ID, CDROMSpec{URL: "https://media.example/other.iso"})
	if err != nil {
		t.Fatal(err)
	}
	if hypervisor.changedMedia != (MediaSource{URL: "https://media.example/other.iso"}) || machine.CDROMs[0].URL != "https://media.example/other.iso" {
		t.Fatalf("live URL change = %#v, drive %#v", hypervisor.changedMedia, machine.CDROMs[0])
	}
	machine, err = manager.UpdateCDROM(machine.ID, machine.CDROMs[0].ID, CDROMSpec{ISOName: "installer.iso"})
	if err != nil || machine.CDROMs[0].URL != "" || hypervisor.changedMedia != (MediaSource{Path: filepath.Join(settings.ISODir, "installer.iso")}) {
		t.Fatalf("switching to an ISO = %#v, %#v, %v", hypervisor.changedMedia, machine.CDROMs[0], err)
	}

	// A URL the server cannot stream is reported and changes nothing.
	hypervisor.changedMedia = MediaSource{}
	_, err = manager.UpdateCDROM(machine.ID, machine.CDROMs[0].ID, CDROMSpec{URL: "http://unreachable.example/x.iso"})
	if err == nil || !strings.Contains(err.Error(), "connection refused") || !strings.Contains(err.Error(), "unreachable.example") {
		t.Fatalf("an unreachable URL must fail with its cause: %v", err)
	}
	machine, _ = manager.Get(machine.ID)
	if hypervisor.changedMedia != (MediaSource{}) || machine.CDROMs[0].ISOName != "installer.iso" {
		t.Fatalf("a failed probe must leave the media alone: %#v", machine.CDROMs[0])
	}
}

func TestVMManagerRejectsInvalidCDROMMedia(t *testing.T) {
	manager, _, _ := newTestVMManager(t)
	for name, spec := range map[string]CDROMSpec{
		"both ISO and URL": {ISOName: "installer.iso", URL: "http://media.example/a.iso"},
		"file URL":         {URL: "file:///etc/passwd"},
		"credentials":      {URL: "https://user:pass@media.example/a.iso"},
		"relative":         {URL: "a.iso"},
	} {
		options := installerVMOptions("media")
		options.CDROMs = []CDROMSpec{spec}
		_, err := manager.Create(context.Background(), options)
		var fieldErr *validate.FieldError
		if !errors.As(err, &fieldErr) || fieldErr.Field != "url" {
			t.Errorf("%s was not rejected as a url field error: %v", name, err)
		}
	}
}

func TestStartReportsUnreachableMediaURLs(t *testing.T) {
	manager, _, _ := newTestVMManager(t)
	options := installerVMOptions("offline")
	options.CDROMs = []CDROMSpec{{URL: "http://offline.example/install.iso"}}
	machine, err := manager.Create(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Start(machine.ID); err == nil || !strings.Contains(err.Error(), "offline.example") {
		t.Fatalf("Start should report the unreachable media URL: %v", err)
	}
	if machine, _ = manager.Get(machine.ID); machine.Status != StatusStopped {
		t.Fatalf("VM started without its media: %#v", machine)
	}
}

func TestProbeMediaURLRequiresRangeRequests(t *testing.T) {
	image := bytes.Repeat([]byte("iso"), 1000)
	ranged := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		http.ServeContent(response, request, "install.iso", time.Time{}, bytes.NewReader(image))
	}))
	t.Cleanup(ranged.Close)
	whole := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		_, _ = response.Write(image)
	}))
	t.Cleanup(whole.Close)
	if err := probeMediaURL(context.Background(), ranged.URL+"/install.iso"); err != nil {
		t.Fatalf("a range-capable server was rejected: %v", err)
	}
	if err := probeMediaURL(context.Background(), whole.URL+"/install.iso"); err == nil || !strings.Contains(err.Error(), "range") {
		t.Fatalf("a server without range support must be rejected: %v", err)
	}
	missing := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(missing.Close)
	if err := probeMediaURL(context.Background(), missing.URL+"/install.iso"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("a missing image must report the status: %v", err)
	}
}

func TestGracefulStopWithDeadlineForcesAHungQEMU(t *testing.T) {
	manager, hypervisor, _ := newTestVMManager(t)
	vm, err := manager.Create(context.Background(), installerVMOptions("hung"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Start(vm.ID); err != nil {
		t.Fatal(err)
	}
	// A wedged QEMU no longer answers QMP.
	hypervisor.gracefulErr = errors.New("connect to QMP: i/o timeout")
	if _, err := manager.Stop(vm.ID, false, 0); err == nil || hypervisor.forcedStop {
		t.Fatalf("a graceful stop without a deadline must report the failure and not force: %v", err)
	}
	stopped, err := manager.Stop(vm.ID, false, time.Minute)
	if err != nil || !hypervisor.forcedStop || stopped.Status != StatusStopped {
		t.Fatalf("a graceful stop with a deadline must force a hung QEMU off: %#v, %v", stopped, err)
	}
}

func TestGracefulStopEscalatesToForceAfterTheDeadline(t *testing.T) {
	manager, hypervisor, _ := newTestVMManager(t)
	vm, err := manager.Create(context.Background(), installerVMOptions("ignores"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Start(vm.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Stop(vm.ID, false, 20*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		machine, _ := manager.Get(vm.ID)
		if machine.Status == StatusStopped && hypervisor.forcedStop {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("an ignored shutdown was not forced: %#v", machine)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
