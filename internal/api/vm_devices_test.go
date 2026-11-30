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
