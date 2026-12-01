package api

import (
	"context"
	"errors"
	"testing"

	"github.com/twitchtv/twirp"

	apprunnerv1 "github.com/roflware/app-runner/internal/gen/apprunner/v1"
	"github.com/roflware/app-runner/internal/vm/vmtest"
)

func TestCreateVMMapsDiskBusAndSerial(t *testing.T) {
	manager, _, _ := vmtest.NewManager(t)
	service := NewService(Runtime{VMs: manager})
	created, err := service.CreateVM(context.Background(), &apprunnerv1.CreateVMRequest{
		Name: "lab", Cpus: 1, MemoryMib: 512,
		Disks: []*apprunnerv1.VMDiskSpec{
			{SizeGib: 10, Bus: apprunnerv1.DiskBus_DISK_BUS_NVME, Serial: "LAB-OS-0001"},
			{SizeGib: 10},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	disks := created.GetVirtualMachine().GetDisks()
	if disks[0].GetBus() != apprunnerv1.DiskBus_DISK_BUS_NVME || disks[0].GetSerial() != "LAB-OS-0001" {
		t.Fatalf("NVMe disk was not reported: %v", disks[0])
	}
	if disks[1].GetBus() != apprunnerv1.DiskBus_DISK_BUS_VIRTIO || disks[1].GetSerial() != "" {
		t.Fatalf("unspecified bus should be virtio: %v", disks[1])
	}

	_, err = service.AddVMDisk(context.Background(), &apprunnerv1.AddVMDiskRequest{
		Id: created.GetVirtualMachine().GetId(), Disk: &apprunnerv1.VMDiskSpec{SizeGib: 1, Bus: apprunnerv1.DiskBus(99)},
	})
	var twirpErr twirp.Error
	if !errors.As(err, &twirpErr) || twirpErr.Code() != twirp.InvalidArgument {
		t.Fatalf("unknown bus should be an invalid argument: %v", err)
	}
}

func TestCDROMRPCsCarryMediaURLs(t *testing.T) {
	manager, hypervisor, _ := vmtest.NewManager(t)
	service := NewService(Runtime{VMs: manager})
	created, err := service.CreateVM(context.Background(), &apprunnerv1.CreateVMRequest{
		Name: "lab", Cpus: 1, MemoryMib: 512,
		Cdroms: []*apprunnerv1.VMCDROMSpec{{Url: "http://media.example/install.iso"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	machine := created.GetVirtualMachine()
	if machine.GetCdroms()[0].GetUrl() != "http://media.example/install.iso" {
		t.Fatalf("created CD-ROM = %v", machine.GetCdroms()[0])
	}
	if _, err := service.StartVM(context.Background(), &apprunnerv1.StartVMRequest{Id: machine.GetId()}); err != nil {
		t.Fatal(err)
	}
	updated, err := service.UpdateVMCDROM(context.Background(), &apprunnerv1.UpdateVMCDROMRequest{
		Id: machine.GetId(), CdromId: machine.GetCdroms()[0].GetId(), Url: "https://media.example/other.iso",
	})
	if err != nil || updated.GetVirtualMachine().GetCdroms()[0].GetUrl() != "https://media.example/other.iso" ||
		hypervisor.ChangedMedia.URL != "https://media.example/other.iso" {
		t.Fatalf("live URL change = %v, %v", updated, err)
	}

	_, err = service.AddVMCDROM(context.Background(), &apprunnerv1.AddVMCDROMRequest{Id: machine.GetId(), Url: "ftp://media.example/a.iso"})
	var twirpErr twirp.Error
	if !errors.As(err, &twirpErr) || twirpErr.Code() != twirp.InvalidArgument || twirpErr.Meta("argument") != "url" {
		t.Fatalf("an ftp URL should be an invalid url argument: %v", err)
	}
}
