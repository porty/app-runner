package ipmi

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bougou/go-ipmi/pkg/bmc"
	"github.com/bougou/go-ipmi/pkg/client"
	"github.com/bougou/go-ipmi/pkg/hal"
	"github.com/bougou/go-ipmi/pkg/transport/udp"
	"github.com/bougou/go-ipmi/pkg/types"

	"github.com/roflware/app-runner/internal/dhcp"
	"github.com/roflware/app-runner/internal/redfish"
	"github.com/roflware/app-runner/internal/vm"
	"github.com/roflware/app-runner/internal/vm/vmtest"
)

func TestVMIPMIHALPersistsSupportedBootFlags(t *testing.T) {
	manager, _, _ := vmtest.NewManager(t)
	machine, err := manager.Create(context.Background(), vmtest.InstallerOptions("boot-machine"))
	if err != nil {
		t.Fatal(err)
	}
	hardware := &chassisHAL{manager: manager, vmID: machine.ID}
	flags := &types.BootOptionParam_BootFlags{BootFlagsValid: true, Persist: true, BootDeviceSelector: types.BootDeviceSelectorForcePXE}
	if err := hardware.SetBootFlags(context.Background(), flags); err != nil {
		t.Fatal(err)
	}
	stored, err := hardware.GetBootFlags(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !stored.Persist || stored.BootDeviceSelector != types.BootDeviceSelectorForcePXE {
		t.Fatalf("unexpected stored boot flags: %#v", stored)
	}
	flags.BootDeviceSelector = types.BootDeviceSelectorForceBIOSSetup
	if err := hardware.SetBootFlags(context.Background(), flags); err != hal.ErrNotSupported {
		t.Fatalf("unsupported boot selector returned %v", err)
	}
}

func TestIPMIManagerLeavesUnchangedListenerAlone(t *testing.T) {
	manager := NewManager(nil, nil, Options{})
	config := vm.IPMIConfig{Enabled: true, BridgeName: "no-such-bridge", Address: "192.0.2.10", Username: "admin", Password: "secret"}
	manager.runtimes["machine-id"] = &endpoint{
		bridge: config.BridgeName, address: netip.MustParseAddr(config.Address), prefixBits: 24,
		username: config.Username, password: config.Password, running: true,
	}
	// Identical configuration returns before consulting the (absent) bridge.
	if err := manager.Configure(vm.VirtualMachine{ID: "machine-id", IPMI: config}); err != nil {
		t.Fatalf("unchanged configuration was not a no-op: %v", err)
	}
	if running, _ := manager.Status("machine-id"); !running {
		t.Fatal("unchanged configuration stopped the listener")
	}
	// A credential rotation must go through, which here fails on the missing bridge.
	rotated := config
	rotated.Password = "rotated"
	if err := manager.Configure(vm.VirtualMachine{ID: "machine-id", IPMI: rotated}); err == nil || !strings.Contains(err.Error(), "bridge") {
		t.Fatalf("changed configuration did not attempt reconfiguration: %v", err)
	}
}

func TestBMCPrefersCipherSuite17AndAcceptsSuite3(t *testing.T) {
	if len(cipherSuites) != 2 || cipherSuites[0] != types.CipherSuiteID17 || cipherSuites[1] != types.CipherSuiteID3 {
		t.Fatalf("cipher suites = %v, want 17 then 3", cipherSuites)
	}
	for _, suite := range cipherSuites {
		if !bmc.SupportedCipherSuite(suite) {
			t.Fatalf("cipher suite %d is not implemented by the go-ipmi server", suite)
		}
	}

	listener, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	bmcServer, err := newBMCServer("machine-id", &chassisHAL{}, "admin", "secret", udp.Wrap(listener, udp.WithReadTimeout(time.Second)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- bmcServer.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		_ = bmcServer.Close()
		<-served
	})
	port := listener.LocalAddr().(*net.UDPAddr).Port

	connect := func(suite types.CipherSuiteID) error {
		ipmiClient, err := client.NewClient("127.0.0.1", port, "admin", "secret")
		if err != nil {
			return err
		}
		ipmiClient.WithCipherSuiteID(suite).WithTimeout(2 * time.Second).WithRetry(0)
		if err := ipmiClient.Connect(ctx); err != nil {
			return err
		}
		defer ipmiClient.Close(ctx)
		_, err = ipmiClient.GetDeviceID(ctx)
		return err
	}
	for _, suite := range []types.CipherSuiteID{types.CipherSuiteID17, types.CipherSuiteID3} {
		if err := connect(suite); err != nil {
			t.Errorf("lanplus session with cipher suite %d failed: %v", suite, err)
		}
	}
	for _, suite := range []types.CipherSuiteID{types.CipherSuiteID0, types.CipherSuiteID2} {
		if err := connect(suite); err == nil {
			t.Errorf("lanplus session with unconfigured cipher suite %d was accepted", suite)
		}
	}
}

func TestBootFlagsReportTheVMFirmware(t *testing.T) {
	for _, firmware := range []vm.Firmware{vm.FirmwareBIOS, vm.FirmwareUEFI} {
		manager, _, _ := vmtest.NewManager(t)
		options := vmtest.InstallerOptions("boot-" + string(firmware))
		options.Firmware = firmware
		machine, err := manager.Create(context.Background(), options)
		if err != nil {
			t.Fatal(err)
		}
		hardware := &chassisHAL{manager: manager, vmID: machine.ID}
		requested := &types.BootOptionParam_BootFlags{BootFlagsValid: true, BIOSBootType: types.BIOSBootTypeEFI, BootDeviceSelector: types.BootDeviceSelectorForcePXE}
		if err := hardware.SetBootFlags(context.Background(), requested); err != nil {
			t.Fatal(err)
		}
		stored, err := hardware.GetBootFlags(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		want := types.BIOSBootType(firmware == vm.FirmwareUEFI)
		if stored.BIOSBootType != want || stored.BootDeviceSelector != types.BootDeviceSelectorForcePXE {
			t.Fatalf("%s VM reported boot flags %#v", firmware, stored)
		}
	}
}

func TestValidateBMCAddress(t *testing.T) {
	gatewayOnly, err := dhcp.ParseGatewayRange("172.22.0.4/30")
	if err != nil {
		t.Fatal(err)
	}
	managedDHCP, err := dhcp.ParseRange("192.168.100.0/24")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		address   string
		bits      int
		managed   dhcp.Range
		isManaged bool
		valid     bool
	}{
		// In a gateway-only /30 only one address is left for a BMC.
		{address: "172.22.0.4", bits: 30, managed: gatewayOnly, isManaged: true},
		{address: "172.22.0.5", bits: 30, managed: gatewayOnly, isManaged: true},
		{address: "172.22.0.6", bits: 30, managed: gatewayOnly, isManaged: true, valid: true},
		{address: "172.22.0.7", bits: 30, managed: gatewayOnly, isManaged: true},
		// Managed DHCP: the static range below the pool is available.
		{address: "192.168.100.1", bits: 24, managed: managedDHCP, isManaged: true},
		{address: "192.168.100.10", bits: 24, managed: managedDHCP, isManaged: true, valid: true},
		{address: "192.168.100.50", bits: 24, managed: managedDHCP, isManaged: true},
		{address: "192.168.100.254", bits: 24, managed: managedDHCP, isManaged: true},
		// A subnet App Runner does not manage only excludes network and broadcast.
		{address: "10.0.0.1", bits: 24, valid: true},
		{address: "10.0.0.0", bits: 24},
		{address: "10.0.0.255", bits: 24},
		{address: "10.0.0.1", bits: 31, valid: true},
	} {
		address := netip.MustParseAddr(test.address)
		err := validateBMCAddress(address, netip.PrefixFrom(address, test.bits), test.managed, test.isManaged)
		if (err == nil) != test.valid {
			t.Errorf("%s/%d: valid=%v, error %v", test.address, test.bits, test.valid, err)
		}
	}
}

func TestRedfishIsServedOverHTTPSWithTheStateCertificate(t *testing.T) {
	certificate, err := redfish.LoadOrCreateCertificate(filepath.Join(t.TempDir(), "redfish-tls.pem"))
	if err != nil {
		t.Fatal(err)
	}
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := probe.Addr().(*net.TCPAddr).Port
	_ = probe.Close()
	manager := NewManager(nil, nil, Options{
		RedfishPort: port, Certificate: certificate,
		Redfish: func(vmID string) http.Handler {
			return http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) { _, _ = response.Write([]byte(vmID)) })
		},
	})
	httpsServer, err := manager.startRedfish("vm-7", netip.MustParseAddr("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = httpsServer.Close() })
	leaf, err := x509.ParseCertificate(certificate.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	// Like BMC clients, accept the self-signed certificate and check it is
	// the one kept in state.
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	response, err := client.Get(fmt.Sprintf("https://127.0.0.1:%d/redfish/v1", port))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if string(body) != "vm-7" || response.TLS == nil || !bytes.Equal(response.TLS.PeerCertificates[0].Raw, leaf.Raw) {
		t.Fatalf("HTTPS response %q with TLS %v", body, response.TLS != nil)
	}
	if _, err := manager.startRedfish("vm-8", netip.MustParseAddr("127.0.0.1")); err == nil {
		t.Fatal("a second listener on the same address and port must fail")
	}
}

func TestIPMIBootFlagsShareTheRedfishBootMode(t *testing.T) {
	manager, _, _ := vmtest.NewManager(t)
	machine, err := manager.Create(context.Background(), vmtest.InstallerOptions("shared"))
	if err != nil {
		t.Fatal(err)
	}
	hardware := &chassisHAL{manager: manager, vmID: machine.ID}
	for _, test := range []struct {
		bootType types.BIOSBootType
		want     vm.BootMode
	}{{types.BIOSBootTypeEFI, vm.BootModeUEFI}, {types.BIOSBootTypeLegacy, vm.BootModeUnset}} {
		flags := &types.BootOptionParam_BootFlags{BootFlagsValid: true, BIOSBootType: test.bootType, BootDeviceSelector: types.BootDeviceSelectorForceCDROM}
		if err := hardware.SetBootFlags(context.Background(), flags); err != nil {
			t.Fatal(err)
		}
		stored, _ := manager.Get(machine.ID)
		// An IPMI CD-ROM override without a mode keeps working on UEFI
		// firmware; only Redfish's explicit Legacy mode is ignored.
		if stored.IPMI.BootMode != test.want || stored.IPMI.EffectiveBootDevice(vm.FirmwareUEFI) != vm.BootDeviceCDROM {
			t.Fatalf("boot type %v stored %#v", test.bootType, stored.IPMI)
		}
	}
}
