// Package ipmi exposes managed VMs as virtual BMCs over IPMI 2.0.
package ipmi

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/bougou/go-ipmi/pkg/bmc"
	"github.com/bougou/go-ipmi/pkg/hal"
	"github.com/bougou/go-ipmi/pkg/server"
	"github.com/bougou/go-ipmi/pkg/transport"
	"github.com/bougou/go-ipmi/pkg/transport/udp"
	"github.com/bougou/go-ipmi/pkg/types"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"

	"github.com/roflware/app-runner/internal/dhcp"
	"github.com/roflware/app-runner/internal/hostnet"
	"github.com/roflware/app-runner/internal/vm"
)

const Port = 623

// cipherSuites are the RMCP+ cipher suites the virtual BMC advertises and
// accepts, most preferred first. Suite 17 (RAKP-HMAC-SHA256, HMAC-SHA256-128,
// AES-CBC-128) is preferred; suite 3 (RAKP-HMAC-SHA1, HMAC-SHA1-96,
// AES-CBC-128) is the suite IPMI 2.0 requires BMCs to support and the one
// many clients and older ipmitool builds default to. Both are implemented end
// to end by the go-ipmi server; suites without authentication, integrity, or
// encryption remain unavailable.
var cipherSuites = []types.CipherSuiteID{types.CipherSuiteID17, types.CipherSuiteID3}

type endpoint struct {
	server     *server.Server
	redfish    *http.Server
	bridge     string
	address    netip.Addr
	prefixBits int
	username   string
	password   string
	running    bool
	lastError  string
}

// serves reports whether a running listener already matches the requested
// endpoint and credentials, in which case reconfiguring would only drop
// active sessions for no change.
func (r *endpoint) serves(config vm.IPMIConfig, address netip.Addr) bool {
	return r.running && r.bridge == config.BridgeName && r.address == address &&
		r.username == config.Username && r.password == config.Password
}

// Subnets reports the subnets App Runner manages on its bridges, through
// either managed DHCP or gateway-only mode.
type Subnets interface {
	// Range returns the bridge's managed subnet, if it has one.
	Range(bridge string) (dhcp.Range, bool)
	// EnsureGateway assigns the bridge's gateway address now rather than
	// when its first VM starts.
	EnsureGateway(bridge string) error
}

// Options adds a Redfish service to every virtual BMC. Without Redfish a
// BMC speaks only IPMI.
type Options struct {
	// Redfish builds the Redfish handler for a VM.
	Redfish func(vmID string) http.Handler
	// Certificate is presented by every BMC's HTTPS listener.
	Certificate tls.Certificate
	// RedfishPort is the TCP port the HTTPS listener binds on each BMC
	// address.
	RedfishPort int
}

type Manager struct {
	mu       sync.Mutex
	vms      *vm.Manager
	subnets  Subnets
	options  Options
	runtimes map[string]*endpoint
}

func NewManager(vms *vm.Manager, subnets Subnets, options Options) *Manager {
	return &Manager{vms: vms, subnets: subnets, options: options, runtimes: make(map[string]*endpoint)}
}

func (m *Manager) Configure(machine vm.VirtualMachine) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !machine.IPMI.Enabled {
		m.disableLocked(machine.ID)
		return nil
	}
	address, _ := netip.ParseAddr(machine.IPMI.Address)
	if runtime := m.runtimes[machine.ID]; runtime != nil && runtime.serves(machine.IPMI, address) {
		return nil
	}
	prefix, err := m.bridgePrefix(machine.IPMI.BridgeName, address)
	if err != nil {
		return err
	}
	managed, isManaged := m.managedRange(machine.IPMI.BridgeName, address)
	if err := validateBMCAddress(address, prefix, managed, isManaged); err != nil {
		return err
	}
	for id, runtime := range m.runtimes {
		if id != machine.ID && runtime.address == address {
			return fmt.Errorf("IPMI address %s is already used by another virtual machine", address)
		}
	}
	m.disableLocked(machine.ID)
	// Assign the gateway before the BMC address so the gateway is the
	// subnet's primary address. Linux deletes a primary address's
	// secondaries along with it unless promote_secondaries is set, so a
	// BMC address that went first would take the gateway with it when the
	// BMC is disabled.
	if isManaged {
		if err := m.subnets.EnsureGateway(machine.IPMI.BridgeName); err != nil {
			return fmt.Errorf("assign bridge gateway before the IPMI address: %w", err)
		}
	}
	if err := ensureAddress(machine.IPMI.BridgeName, prefix); err != nil {
		return err
	}
	connection, err := udp.Listen(net.JoinHostPort(address.String(), fmt.Sprint(Port)))
	if err != nil {
		_ = removeAddress(machine.IPMI.BridgeName, prefix)
		return fmt.Errorf("start IPMI listener: %w", err)
	}
	bmcServer, err := newBMCServer(machine.ID, &chassisHAL{manager: m.vms, vmID: machine.ID}, machine.IPMI.Username, machine.IPMI.Password, connection)
	if err != nil {
		_ = connection.Close()
		_ = removeAddress(machine.IPMI.BridgeName, prefix)
		return err
	}
	runtime := &endpoint{
		bridge: machine.IPMI.BridgeName, address: address, prefixBits: prefix.Bits(),
		username: machine.IPMI.Username, password: machine.IPMI.Password, running: true,
		server: bmcServer,
	}
	m.runtimes[machine.ID] = runtime
	// Redfish is an addition to the BMC: if its port is unavailable the BMC
	// keeps serving IPMI and reports why Redfish is missing.
	if m.options.Redfish != nil {
		redfishServer, err := m.startRedfish(machine.ID, address)
		if err != nil {
			runtime.lastError = err.Error()
			slog.Warn("Redfish service unavailable", "machine", machine.Name, "address", address, "error", err)
		} else {
			runtime.redfish = redfishServer
			slog.Info("Redfish service started", "machine", machine.Name, "address", address, "port", m.options.RedfishPort)
		}
	}
	go func() {
		err := runtime.server.Serve(context.Background())
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.runtimes[machine.ID] != runtime {
			return
		}
		runtime.running = false
		if err != nil && !errors.Is(err, context.Canceled) {
			runtime.lastError = err.Error()
			slog.Error("IPMI server stopped unexpectedly", "machine", machine.Name, "address", address, "error", err)
		}
	}()
	slog.Info("IPMI server started", "machine", machine.Name, "bridge", machine.IPMI.BridgeName, "address", address, "port", Port)
	return nil
}

// startRedfish serves the VM's Redfish service over HTTPS on the BMC
// address.
func (m *Manager) startRedfish(vmID string, address netip.Addr) (*http.Server, error) {
	listener, err := net.Listen("tcp", net.JoinHostPort(address.String(), fmt.Sprint(m.options.RedfishPort)))
	if err != nil {
		return nil, fmt.Errorf("start Redfish HTTPS listener: %w", err)
	}
	httpsServer := &http.Server{
		Handler:           m.options.Redfish(vmID),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		// Clients probing with plain HTTP or rejecting the self-signed
		// certificate are routine; keep their handshake errors out of
		// the log unless debugging.
		ErrorLog: slog.NewLogLogger(slog.Default().Handler(), slog.LevelDebug),
	}
	tlsListener := tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{m.options.Certificate}, MinVersion: tls.VersionTLS12})
	go func() {
		if err := httpsServer.Serve(tlsListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("Redfish server stopped unexpectedly", "address", address, "error", err)
		}
	}()
	return httpsServer, nil
}

// newBMCServer builds the RMCP+ (lanplus) BMC for one VM with a single
// administrator user. IPMI 1.5 sessions are disabled.
func newBMCServer(vmID string, hardware hal.HAL, username, password string, connection transport.PacketConn) (*server.Server, error) {
	var guid [16]byte
	copy(guid[:], []byte(vmID))
	device := bmc.New(bmc.DeviceInfo{
		DeviceID: 32, DeviceRevision: 1, FirmwareMajor: 1, FirmwareMinor: 0,
		IPMIVersion: 0x20, ManufacturerID: 0x00FFFFFF, ProductID: 1,
	}, guid, hardware)
	user, err := device.Users.Add(2, username)
	if err != nil {
		return nil, fmt.Errorf("configure IPMI user: %w", err)
	}
	user.SetPassword([]byte(password))
	user.Enabled = true
	user.ChannelAccess[1] = bmc.UserChannelAccess{MaxPrivilege: bmc.PrivilegeLevelAdministrator, Enabled: true}
	return server.NewServer(device, connection, server.WithCipherSuites(cipherSuites), server.WithV15Disabled()), nil
}

func (m *Manager) Disable(machine vm.VirtualMachine) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.disableLocked(machine.ID)
}

func (m *Manager) disableLocked(id string) {
	runtime := m.runtimes[id]
	if runtime == nil {
		return
	}
	delete(m.runtimes, id)
	_ = runtime.server.Close()
	if runtime.redfish != nil {
		_ = runtime.redfish.Close()
	}
	prefix := netip.PrefixFrom(runtime.address, runtime.prefixBits)
	if err := removeAddress(runtime.bridge, prefix); err != nil {
		slog.Warn("remove IPMI bridge address", "bridge", runtime.bridge, "address", runtime.address, "error", err)
	}
}

func (m *Manager) Status(id string) (bool, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	runtime := m.runtimes[id]
	if runtime == nil {
		return false, ""
	}
	return runtime.running, runtime.lastError
}

func (m *Manager) Reconcile(vms []vm.VirtualMachine) error {
	var result error
	for _, machine := range vms {
		if machine.IPMI.Enabled {
			if address, err := netip.ParseAddr(machine.IPMI.Address); err == nil {
				if prefix, prefixErr := m.bridgePrefix(machine.IPMI.BridgeName, address); prefixErr == nil {
					_ = removeAddress(machine.IPMI.BridgeName, prefix)
				}
			}
			if err := m.Configure(machine); err != nil {
				result = errors.Join(result, fmt.Errorf("restore IPMI for VM %s: %w", machine.Name, err))
			}
		}
	}
	return result
}

func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id := range m.runtimes {
		m.disableLocked(id)
	}
}

func (m *Manager) bridgePrefix(bridge string, address netip.Addr) (netip.Prefix, error) {
	link, err := hostnet.RequireBridge(bridge)
	if err != nil {
		return netip.Prefix{}, err
	}
	addresses, err := netlink.AddrList(link, netlink.FAMILY_V4)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("inspect bridge addresses: %w", err)
	}
	for _, existing := range addresses {
		if existing.IPNet == nil {
			continue
		}
		prefix, parseErr := netip.ParsePrefix(existing.IPNet.String())
		if parseErr == nil && prefix.Contains(address) {
			return netip.PrefixFrom(address, prefix.Bits()), nil
		}
	}
	if managed, found := m.managedRange(bridge, address); found {
		return netip.PrefixFrom(address, managed.Prefix.Bits()), nil
	}
	return netip.Prefix{}, fmt.Errorf("IPMI address %s is not within an IPv4 subnet configured for bridge %s", address, bridge)
}

// managedRange returns the bridge's App Runner-managed subnet when it
// contains address.
func (m *Manager) managedRange(bridge string, address netip.Addr) (dhcp.Range, bool) {
	if m.subnets == nil {
		return dhcp.Range{}, false
	}
	managed, found := m.subnets.Range(bridge)
	if !found || !managed.Prefix.Contains(address) {
		return dhcp.Range{}, false
	}
	return managed, true
}

// validateBMCAddress rejects addresses a BMC must not hold: the subnet's
// network and broadcast addresses, and, on a managed subnet, the gateway
// App Runner assigns to the bridge and the managed DHCP lease pool. prefix
// is the address with the subnet's prefix length.
func validateBMCAddress(address netip.Addr, prefix netip.Prefix, managed dhcp.Range, isManaged bool) error {
	if prefix.Bits() <= 30 {
		network := prefix.Masked().Addr()
		if address == network {
			return fmt.Errorf("IPMI address %s is the network address of %s", address, prefix.Masked())
		}
		if address == lastAddress(prefix.Masked()) {
			return fmt.Errorf("IPMI address %s is the broadcast address of %s", address, prefix.Masked())
		}
	}
	if !isManaged {
		return nil
	}
	if address == managed.Server {
		return fmt.Errorf("IPMI address %s is the gateway App Runner assigns to the bridge", address)
	}
	if managed.PoolStart.IsValid() && address.Compare(managed.PoolStart) >= 0 && address.Compare(managed.PoolEnd) <= 0 {
		return fmt.Errorf("IPMI address %s is inside the DHCP lease pool %s-%s", address, managed.PoolStart, managed.PoolEnd)
	}
	return nil
}

func lastAddress(prefix netip.Prefix) netip.Addr {
	bytes := prefix.Addr().As4()
	value := uint32(bytes[0])<<24 | uint32(bytes[1])<<16 | uint32(bytes[2])<<8 | uint32(bytes[3])
	value |= uint32(1)<<(32-prefix.Bits()) - 1
	return netip.AddrFrom4([4]byte{byte(value >> 24), byte(value >> 16), byte(value >> 8), byte(value)})
}

func ensureAddress(bridge string, prefix netip.Prefix) error {
	link, err := hostnet.RequireBridge(bridge)
	if err != nil {
		return err
	}
	all, err := netlink.AddrList(nil, netlink.FAMILY_V4)
	if err != nil {
		return fmt.Errorf("inspect IPMI address conflicts: %w", err)
	}
	for _, existing := range all {
		if existing.IP != nil && existing.IP.String() == prefix.Addr().String() {
			return fmt.Errorf("IPMI address %s is already assigned to a network interface", prefix.Addr())
		}
	}
	address, err := netlink.ParseAddr(prefix.String())
	if err != nil {
		return err
	}
	if err := netlink.AddrAdd(link, address); err != nil {
		return fmt.Errorf("assign IPMI address %s to bridge %s: %w", prefix.Addr(), bridge, err)
	}
	return nil
}

func removeAddress(bridge string, prefix netip.Prefix) error {
	link, err := hostnet.RequireBridge(bridge)
	if err != nil {
		return err
	}
	address, err := netlink.ParseAddr(prefix.String())
	if err != nil {
		return err
	}
	if err := netlink.AddrDel(link, address); err != nil && !errors.Is(err, unix.EADDRNOTAVAIL) {
		return err
	}
	return nil
}

type chassisHAL struct {
	manager *vm.Manager
	vmID    string
	mu      sync.Mutex
	bootAck types.BootOptionParam_BootInfoAcknowledge
}

func (h *chassisHAL) Chassis() hal.ChassisHAL { return h }
func (h *chassisHAL) Sensors() hal.SensorHAL  { return nil }
func (h *chassisHAL) Storage() hal.StorageHAL { return nil }
func (h *chassisHAL) Network() hal.NetworkHAL { return nil }
func (h *chassisHAL) GPIO() hal.GPIOHAL       { return nil }
func (h *chassisHAL) I2C() hal.I2CHAL         { return nil }
func (h *chassisHAL) Close() error            { return nil }

func (h *chassisHAL) PowerState(context.Context) (bool, error) {
	machine, err := h.manager.Get(h.vmID)
	return machine.Status == vm.StatusRunning || machine.Status == vm.StatusStopping, err
}
func (h *chassisHAL) SetPower(_ context.Context, on bool) error {
	machine, err := h.manager.Get(h.vmID)
	if err != nil {
		return err
	}
	if on {
		if machine.Status == vm.StatusRunning || machine.Status == vm.StatusStopping {
			return nil
		}
		_, err = h.manager.Start(h.vmID)
		return err
	}
	if machine.Status == vm.StatusStopped {
		return nil
	}
	_, err = h.manager.Stop(h.vmID, true, 0)
	return err
}
func (h *chassisHAL) PowerCycle(ctx context.Context) error {
	if err := h.SetPower(ctx, false); err != nil {
		return err
	}
	return h.SetPower(ctx, true)
}
func (h *chassisHAL) ColdReset(context.Context) error { return h.manager.Reset(h.vmID) }
func (h *chassisHAL) WarmReset(_ context.Context) error {
	_, err := h.manager.Stop(h.vmID, false, 0)
	return err
}
func (h *chassisHAL) Identify(context.Context, uint8) error        { return nil }
func (h *chassisHAL) IntrusionState(context.Context) (bool, error) { return false, nil }
func (h *chassisHAL) SetBootFlags(_ context.Context, flags *types.BootOptionParam_BootFlags) error {
	switch flags.BootDeviceSelector {
	case types.BootDeviceSelectorNoOverride, types.BootDeviceSelectorForcePXE,
		types.BootDeviceSelectorForceHardDrive, types.BootDeviceSelectorForceCDROM:
	default:
		return hal.ErrNotSupported
	}
	return h.manager.SetIPMIBootFlags(h.vmID, uint8(flags.BootDeviceSelector), flags.Persist, flags.BIOSBootType == types.BIOSBootTypeEFI)
}
func (h *chassisHAL) GetBootFlags(context.Context) (*types.BootOptionParam_BootFlags, error) {
	machine, err := h.manager.Get(h.vmID)
	if err != nil {
		return nil, err
	}
	// Report the firmware the VM actually boots with, so a client that asks
	// for an EFI boot (bootdev ... options=efiboot) reads back EFI.
	bootType := types.BIOSBootTypeLegacy
	if machine.Firmware == vm.FirmwareUEFI {
		bootType = types.BIOSBootTypeEFI
	}
	return &types.BootOptionParam_BootFlags{
		BootFlagsValid: machine.IPMI.BootDevice != 0, Persist: machine.IPMI.BootPersistent,
		BIOSBootType: bootType, BootDeviceSelector: types.BootDeviceSelector(machine.IPMI.BootDevice),
	}, nil
}
func (h *chassisHAL) SetBootInfoAcknowledge(_ context.Context, ack *types.BootOptionParam_BootInfoAcknowledge) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.bootAck = *ack
	return nil
}
func (h *chassisHAL) GetBootInfoAcknowledge(context.Context) (*types.BootOptionParam_BootInfoAcknowledge, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	ack := h.bootAck
	return &ack, nil
}
