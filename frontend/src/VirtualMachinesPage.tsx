import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import {
  Alert,
  Box,
  Button,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  IconButton,
  InputAdornment,
  Stack,
  Table,
  TableBody,
  TableCell,
  TableContainer,
  TableHead,
  TableRow,
  TextField,
  Tooltip,
  Typography,
} from '@mui/material'
import {
  AddRounded,
  ContentCopyOutlined,
  DeleteOutlineRounded,
  DnsOutlined,
  PlayArrowRounded,
  PowerSettingsNewRounded,
  SearchRounded,
  SettingsOutlined,
  StopRounded,
  TerminalRounded,
} from '@mui/icons-material'
import { Link } from 'react-router-dom'

import { cloneVM, deleteVM, listVMs, startVM, stopVM, type VirtualMachine, type VMStatus } from './api'
import { canAccessVMConsole } from './vmConsoleAccess'
import { copyText } from './clipboard'
import { FilterTabs, Inspector, KeyValues, KpiStrip, Mono, PageHeader, RowButton, Section, StatusDot, type DotTone } from './ui'
import { initialSelection, selectedVM } from './vmSelection'

const dnsLabelPattern = /^(?=.{1,63}$)[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?$/
const statusDetails: Record<VMStatus, { label: string; tone: DotTone }> = {
  VM_STATUS_UNSPECIFIED: { label: 'Unknown', tone: 'off' },
  VM_STATUS_STOPPED: { label: 'Stopped', tone: 'off' },
  VM_STATUS_RUNNING: { label: 'Running', tone: 'ok' },
  VM_STATUS_STOPPING: { label: 'Stopping', tone: 'warn' },
  VM_STATUS_ERROR: { label: 'Error', tone: 'error' },
}

const wideOnly = { display: { xs: 'none', xl: 'table-cell' } } as const

type StatusFilter = 'all' | 'running' | 'stopped' | 'error'

function matchesFilter(vm: VirtualMachine, filter: StatusFilter): boolean {
  switch (filter) {
    case 'running':
      return vm.status === 'VM_STATUS_RUNNING' || vm.status === 'VM_STATUS_STOPPING'
    case 'stopped':
      return vm.status === 'VM_STATUS_STOPPED'
    case 'error':
      return vm.status === 'VM_STATUS_ERROR' || Boolean(vm.last_error)
    default:
      return true
  }
}

export default function VirtualMachinesPage({ refreshInterval }: { refreshInterval: number | null }) {
  const [virtualMachines, setVirtualMachines] = useState<VirtualMachine[]>([])
  const [loading, setLoading] = useState(true)
  const [busyID, setBusyID] = useState('')
  const [error, setError] = useState('')
  // Kept apart from error so a failed background refresh never replaces
  // an operation error the user has not dismissed.
  const [loadError, setLoadError] = useState('')
  const [cloneSource, setCloneSource] = useState<VirtualMachine | null>(null)
  const [cloneName, setCloneName] = useState('')
  const [filter, setFilter] = useState<StatusFilter>('all')
  const [search, setSearch] = useState('')
  const [selectedID, setSelectedID] = useState('')
  const trimmedCloneName = cloneName.trim()
  const cloneNameExists = virtualMachines.some((vm) => vm.name.toLowerCase() === trimmedCloneName.toLowerCase())
  const cloneNameValid = dnsLabelPattern.test(trimmedCloneName) && !cloneNameExists
  const cloneBusy = cloneSource !== null && busyID === cloneSource.id

  const refresh = useCallback(async (showLoading = false) => {
    if (showLoading) setLoading(true)
    try {
      setVirtualMachines(await listVMs())
      setLoadError('')
    } catch (requestError) {
      setLoadError(requestError instanceof Error ? requestError.message : 'Unable to load virtual machines')
    } finally {
      if (showLoading) setLoading(false)
    }
  }, [])

  useEffect(() => {
    void refresh(true)
    if (refreshInterval === null) return
    const timer = window.setInterval(() => void refresh(), refreshInterval)
    return () => window.clearInterval(timer)
  }, [refresh, refreshInterval])

  const runOperation = async (id: string, operation: () => Promise<unknown>) => {
    setBusyID(id)
    setError('')
    try {
      await operation()
      await refresh()
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : 'The operation failed')
    } finally {
      setBusyID('')
    }
  }

  const removeVM = async (vm: VirtualMachine) => {
    if (!window.confirm(`Delete ${vm.name} and its disks? This cannot be undone.`)) return
    await runOperation(vm.id, () => deleteVM(vm.id))
  }

  const openClone = (vm: VirtualMachine) => {
    setCloneSource(vm)
    setCloneName(suggestCloneName(vm.name, virtualMachines))
    setError('')
  }

  const submitClone = async () => {
    if (!cloneSource) return
    setBusyID(cloneSource.id)
    setError('')
    try {
      await cloneVM(cloneSource.id, trimmedCloneName)
      setCloneSource(null)
      setCloneName('')
      await refresh()
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : 'Unable to clone the virtual machine')
    } finally {
      setBusyID('')
    }
  }

  const copyIPAddress = async (address: string) => {
    try {
      await copyText(address)
    } catch (copyError) {
      setError(copyError instanceof Error ? `Unable to copy IP address: ${copyError.message}` : 'Unable to copy IP address')
    }
  }

  const visible = useMemo(() => {
    const query = search.trim().toLowerCase()
    return virtualMachines.filter((vm) =>
      matchesFilter(vm, filter) &&
      (!query || vm.name.toLowerCase().includes(query) || (vm.description ?? '').toLowerCase().includes(query) ||
        (vm.nics ?? []).some((nic) => nic.mac_address.toLowerCase().includes(query) || (nic.addresses ?? []).some((address) => address.includes(query)))),
    )
  }, [virtualMachines, filter, search])
  const selected = selectedVM(visible, selectedID)
  useEffect(() => {
    const initial = initialSelection(visible, selectedID)
    if (initial !== selectedID) setSelectedID(initial)
  }, [visible, selectedID])

  const running = virtualMachines.filter((vm) => vm.status === 'VM_STATUS_RUNNING')
  const totalCPUs = virtualMachines.reduce((sum, vm) => sum + vm.cpus, 0)
  const runningCPUs = running.reduce((sum, vm) => sum + vm.cpus, 0)
  const totalMemory = virtualMachines.reduce((sum, vm) => sum + vm.memory_mib, 0)
  const runningMemory = running.reduce((sum, vm) => sum + vm.memory_mib, 0)
  const totalDisk = virtualMachines.reduce((sum, vm) => sum + diskTotal(vm), 0)
  const diskCount = virtualMachines.reduce((sum, vm) => sum + (vm.disks ?? []).length, 0)
  const bmcs = virtualMachines.filter((vm) => vm.ipmi?.enabled)
  const listeningBMCs = bmcs.filter((vm) => vm.ipmi?.running)

  return (
    <>
      <PageHeader
        title="Virtual machines"
        context={`${virtualMachines.length} guest${virtualMachines.length === 1 ? '' : 's'} on this host`}
        actions={<Button component={Link} to="/compute/virtual-machines/new" variant="contained" color="primary" startIcon={<AddRounded />}>New virtual machine</Button>}
      />
      <KpiStrip
        items={[
          { label: 'Guests', value: running.length, unit: `running of ${virtualMachines.length}`, meter: virtualMachines.length ? running.length / virtualMachines.length : 0 },
          { label: 'vCPU', value: totalCPUs, unit: 'allocated', detail: `${runningCPUs} in use by running guests` },
          { label: 'Memory', value: formatMemory(totalMemory), detail: `${formatMemory(runningMemory)} in use by running guests` },
          { label: 'Disks', value: totalDisk, unit: 'GiB', detail: `${diskCount} virtual disk${diskCount === 1 ? '' : 's'}` },
          { label: 'Virtual BMCs', value: bmcs.length, unit: 'enabled', detail: bmcs.length ? `${listeningBMCs.length} listening` : 'IPMI is off for every guest' },
        ]}
      />

      <Stack direction="row" spacing={1.5} sx={{ px: 2.5, py: 1.25, alignItems: 'center', flexWrap: 'wrap', rowGap: 1, borderBottom: 1, borderColor: 'divider' }}>
        <FilterTabs
          value={filter}
          onChange={setFilter}
          options={[
            { value: 'all', label: 'All', count: virtualMachines.length },
            { value: 'running', label: 'Running', count: virtualMachines.filter((vm) => matchesFilter(vm, 'running')).length },
            { value: 'stopped', label: 'Stopped', count: virtualMachines.filter((vm) => matchesFilter(vm, 'stopped')).length },
            { value: 'error', label: 'Errors', count: virtualMachines.filter((vm) => matchesFilter(vm, 'error')).length },
          ]}
        />
        <TextField
          placeholder="Filter by name, MAC or address"
          value={search}
          onChange={(event) => setSearch(event.target.value)}
          sx={{ ml: 'auto', width: { xs: '100%', sm: 260 } }}
          slotProps={{
            htmlInput: { 'aria-label': 'Filter virtual machines' },
            input: { startAdornment: <InputAdornment position="start"><SearchRounded sx={{ fontSize: 16 }} /></InputAdornment> },
          }}
        />
      </Stack>

      {error && <Alert severity="error" onClose={() => setError('')} sx={{ mx: 2.5, mt: 1.5 }}>{error}</Alert>}
      {loadError && <Alert severity="warning" sx={{ mx: 2.5, mt: 1.5 }}>Unable to refresh virtual machines: {loadError}</Alert>}

      <Box sx={{ display: 'flex', flexDirection: { xs: 'column', lg: 'row' }, flex: 1, minHeight: 0 }}>
        <TableContainer sx={{ flex: 1, minWidth: 0, borderRadius: 0 }}>
          <Table className="dense">
            <TableHead>
              <TableRow>
                <TableCell sx={{ pl: 2.5 }}>Guest</TableCell>
                <TableCell>Status</TableCell>
                <TableCell sx={wideOnly}>Firmware</TableCell>
                <TableCell align="right">vCPU</TableCell>
                <TableCell align="right">Memory</TableCell>
                <TableCell align="right">Disk</TableCell>
                <TableCell>Network</TableCell>
                <TableCell>Address</TableCell>
                <TableCell>IPMI</TableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {visible.map((vm) => {
                const status = statusDetails[vm.status] ?? statusDetails.VM_STATUS_UNSPECIFIED
                const nics = vm.nics ?? []
                const address = nics.flatMap((nic) => nic.addresses ?? [])[0]
                return (
                  <TableRow
                    key={vm.id}
                    hover
                    selected={selected?.id === vm.id}
                    onClick={() => setSelectedID(vm.id)}
                    sx={{ cursor: 'pointer' }}
                  >
                    <TableCell sx={{ pl: 2.5, maxWidth: 240, overflow: 'hidden', textOverflow: 'ellipsis' }} title={vm.description || undefined}>
                      <RowButton onClick={() => setSelectedID(vm.id)} aria-pressed={selected?.id === vm.id} aria-label={`Select ${vm.name}`}>
                        <Mono sx={{ fontWeight: 500 }}>{vm.name}</Mono>
                      </RowButton>
                      {vm.description && <Typography component="span" sx={{ fontSize: 12, color: 'text.secondary', ml: 1 }}>{vm.description}</Typography>}
                    </TableCell>
                    <TableCell><StatusDot tone={vm.last_error ? 'error' : status.tone} label={status.label} /></TableCell>
                    <TableCell sx={[wideOnly, { color: 'text.secondary' }]}>{firmwareLabel(vm)}</TableCell>
                    <TableCell align="right">{vm.cpus}</TableCell>
                    <TableCell align="right">{formatMemory(vm.memory_mib)}</TableCell>
                    <TableCell align="right">{diskTotal(vm) ? `${diskTotal(vm)} GiB` : '—'}</TableCell>
                    <TableCell>
                      {nics.length === 0 ? <Box component="span" sx={{ color: 'text.secondary' }}>None</Box> : nics.map((nic, index) => (
                        <Box component="span" key={nic.id}>
                          {index > 0 && ', '}
                          {nic.mode === 'NETWORK_MODE_BRIDGE' ? <Mono>{nic.bridge_name || 'missing'}</Mono> : 'User NAT'}
                        </Box>
                      ))}
                    </TableCell>
                    <TableCell>{address ? <Mono>{address}</Mono> : <Box component="span" sx={{ color: 'text.secondary' }}>—</Box>}</TableCell>
                    <TableCell>
                      {vm.ipmi?.enabled
                        ? <StatusDot tone={vm.ipmi.running ? 'ok' : 'error'} label={vm.ipmi.running ? 'Listening' : 'Down'} />
                        : <Box component="span" sx={{ color: 'text.secondary' }}>Off</Box>}
                    </TableCell>
                  </TableRow>
                )
              })}
              {!loading && virtualMachines.length === 0 && (
                <TableRow>
                  <TableCell colSpan={9} align="center" sx={{ py: 8, height: 'auto' }}>
                    <DnsOutlined sx={{ fontSize: 28, color: 'text.disabled' }} />
                    <Typography sx={{ fontSize: 13, mt: 1 }}>No virtual machines yet</Typography>
                    <Typography variant="body2" color="text.secondary">Create one from an installer ISO or a cloud image.</Typography>
                  </TableCell>
                </TableRow>
              )}
              {!loading && virtualMachines.length > 0 && visible.length === 0 && (
                <TableRow>
                  <TableCell colSpan={9} align="center" sx={{ py: 5, height: 'auto', color: 'text.secondary' }}>No guests match this filter.</TableCell>
                </TableRow>
              )}
            </TableBody>
          </Table>
        </TableContainer>

        {!selected && visible.length > 0 && (
          <Inspector>
            <Typography sx={{ fontSize: 13, color: 'text.secondary' }}>Select a guest to see its details and controls.</Typography>
          </Inspector>
        )}
        {selected && (
          <VMInspector
            vm={selected}
            busy={busyID === selected.id}
            onStart={() => void runOperation(selected.id, () => startVM(selected.id))}
            onStop={(force) => void runOperation(selected.id, () => stopVM(selected.id, force))}
            onClone={() => openClone(selected)}
            onDelete={() => void removeVM(selected)}
            onCopy={(address) => void copyIPAddress(address)}
          />
        )}
      </Box>

      <Dialog open={Boolean(cloneSource)} onClose={cloneBusy ? undefined : () => setCloneSource(null)} fullWidth maxWidth="sm">
        <DialogTitle>Clone {cloneSource?.name}</DialogTitle>
        <DialogContent>
          <Stack spacing={2.25} sx={{ mt: 1 }}>
            <Alert severity="info">
              All virtual disks will be fully copied. The clone receives new MAC addresses and starts with IPMI disabled. Guest hostnames, machine IDs, SSH keys, and static IP settings remain unchanged inside the copied disks.
            </Alert>
            <TextField
              label="New virtual machine name"
              autoFocus
              value={cloneName}
              onChange={(event) => setCloneName(event.target.value)}
              error={trimmedCloneName.length > 0 && !cloneNameValid}
              helperText={cloneNameExists ? 'A virtual machine with this name already exists.' : '1–63 letters, numbers, or interior hyphens; this name is also used by Auto DNS'}
            />
          </Stack>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setCloneSource(null)} disabled={cloneBusy}>Cancel</Button>
          <Button variant="contained" color="primary" onClick={() => void submitClone()} disabled={cloneBusy || !cloneNameValid}>{cloneBusy ? 'Cloning…' : 'Clone'}</Button>
        </DialogActions>
      </Dialog>
    </>
  )
}

function suggestCloneName(sourceName: string, virtualMachines: VirtualMachine[]): string {
  const names = new Set(virtualMachines.map((vm) => vm.name.toLowerCase()))
  for (let suffix = 1; suffix < 1000; suffix += 1) {
    const ending = suffix === 1 ? '-copy' : `-copy-${suffix}`
    const candidate = `${sourceName.slice(0, 63 - ending.length)}${ending}`
    if (!names.has(candidate.toLowerCase())) return candidate
  }
  return ''
}

function formatMemory(memoryMiB: number): string {
  if (memoryMiB < 1024) return `${memoryMiB} MiB`
  const gib = memoryMiB / 1024
  return `${Number.isInteger(gib) ? gib : gib.toFixed(1)} GiB`
}

interface VMInspectorProps {
  vm: VirtualMachine
  busy: boolean
  onStart: () => void
  onStop: (force: boolean) => void
  onClone: () => void
  onDelete: () => void
  onCopy: (address: string) => void
}

function VMInspector({ vm, busy, onStart, onStop, onClone, onDelete, onCopy }: VMInspectorProps) {
  const running = vm.status === 'VM_STATUS_RUNNING'
  const stopping = vm.status === 'VM_STATUS_STOPPING'
  const status = statusDetails[vm.status] ?? statusDetails.VM_STATUS_UNSPECIFIED
  const disks = vm.disks ?? []
  const cdroms = vm.cdroms ?? []
  const nics = vm.nics ?? []

  return (
    <Inspector>
      <Stack direction="row" spacing={1} sx={{ alignItems: 'center' }}>
        <Mono sx={{ fontSize: 15, fontWeight: 600 }}>{vm.name}</Mono>
        <Box sx={{ ml: 'auto', fontSize: 12.5 }}><StatusDot tone={status.tone} label={status.label} /></Box>
      </Stack>
      {vm.description && <Typography variant="body2" color="text.secondary" sx={{ mt: 0.25 }}>{vm.description}</Typography>}

      <Stack direction="row" spacing={0.75} sx={{ mt: 1.75, flexWrap: 'wrap', rowGap: 0.75 }}>
        {canAccessVMConsole(vm.status) && <Button component={Link} to={`/compute/virtual-machines/${vm.id}/console`} variant="contained" color="primary" startIcon={<TerminalRounded />}>Console</Button>}
        {!running && !stopping && <Button startIcon={<PlayArrowRounded />} disabled={busy} onClick={onStart}>Start</Button>}
        {running && <Button startIcon={<PowerSettingsNewRounded />} disabled={busy} onClick={() => onStop(false)}>Shut down</Button>}
        {(running || stopping) && <Button color="error" startIcon={<StopRounded />} disabled={busy} onClick={() => onStop(true)}>Force stop</Button>}
        <Button component={Link} to={`/compute/virtual-machines/${vm.id}/settings`} startIcon={<SettingsOutlined />} disabled={busy}>Settings</Button>
        {vm.status === 'VM_STATUS_STOPPED' && <Button startIcon={<ContentCopyOutlined />} disabled={busy} onClick={onClone}>Clone</Button>}
        {!running && !stopping && <Button color="error" startIcon={<DeleteOutlineRounded />} disabled={busy} onClick={onDelete}>Delete</Button>}
      </Stack>

      {vm.last_error && <Alert severity="error" sx={{ mt: 1.75 }}>{vm.last_error}</Alert>}

      <Box sx={{ mt: 2 }}>
        <KeyValues
          rows={[
            ['Resources', `${vm.cpus} vCPU · ${formatMemory(vm.memory_mib)}`],
            ['Firmware', firmwareLabel(vm)],
            ['Cloud-init', vm.cloud_init?.enabled ? 'NoCloud seed attached' : 'Off'],
            ['Created', formatDate(vm.created_at)],
            ['ID', <Mono muted>{vm.id}</Mono>],
          ]}
        />
      </Box>

      <Section title="Storage">
        {disks.length === 0 && cdroms.length === 0 && <Typography variant="body2" color="text.secondary">No disks or CD-ROM drives</Typography>}
        <Stack spacing={0.5}>
          {disks.map((disk, index) => (
            <DeviceLine key={disk.id} label={index === 0 ? 'Boot disk' : `Disk ${index}`} value={`${disk.size_gib} GiB`} detail={disk.source_image && <Mono muted>{disk.source_image}</Mono>} />
          ))}
          {cdroms.map((cdrom, index) => (
            <DeviceLine key={cdrom.id} label={`CD-ROM ${index}`} value={cdrom.iso_name ? <Mono>{cdrom.iso_name}</Mono> : <Box component="span" sx={{ color: 'text.secondary' }}>Empty</Box>} />
          ))}
        </Stack>
      </Section>

      <Section title="Network">
        {nics.length === 0 && <Typography variant="body2" color="text.secondary">No network interfaces</Typography>}
        <Stack spacing={0.75}>
          {nics.map((nic, index) => (
            <Box key={nic.id} sx={(theme) => ({ border: `1px solid ${theme.tokens.border}`, borderRadius: '7px', px: 1.5, py: 1 })}>
              <Stack direction="row" spacing={1} sx={{ alignItems: 'baseline', fontSize: 12.5 }}>
                <Box component="span" sx={{ color: 'text.secondary' }}>net{index}</Box>
                <Box component="span">{nic.mode === 'NETWORK_MODE_BRIDGE' ? <>Bridge <Mono>{nic.bridge_name || 'missing'}</Mono></> : 'User NAT'}</Box>
                <Mono muted sx={{ ml: 'auto', fontSize: 11.5 }}>{nic.mac_address}</Mono>
              </Stack>
              {(nic.addresses ?? []).map((address) => (
                <Stack key={address} direction="row" spacing={0.5} sx={{ alignItems: 'center', mt: 0.5 }}>
                  <Mono>{address}</Mono>
                  <Tooltip title="Copy IP address">
                    <IconButton aria-label={`Copy IP address ${address}`} onClick={() => onCopy(address)} sx={{ p: 0.25, '& svg': { fontSize: 13 } }}>
                      <ContentCopyOutlined />
                    </IconButton>
                  </Tooltip>
                </Stack>
              ))}
            </Box>
          ))}
        </Stack>
      </Section>

      {vm.ipmi?.enabled && (
        <Section title="Virtual BMC">
          <KeyValues
            rows={[
              ['State', <StatusDot tone={vm.ipmi.running ? 'ok' : 'error'} label={vm.ipmi.running ? 'Listening' : vm.ipmi.last_error || 'Not listening'} />],
              ['Endpoint', <Mono>{vm.ipmi.address}:{vm.ipmi.port || 623}</Mono>],
              ...(vm.ipmi.bridge_name ? [['Bridge', <Mono>{vm.ipmi.bridge_name}</Mono>] as [string, ReactNode]] : []),
              ...(vm.ipmi.username ? [['User', <Mono>{vm.ipmi.username}</Mono>] as [string, ReactNode]] : []),
            ]}
          />
        </Section>
      )}
    </Inspector>
  )
}

function DeviceLine({ label, value, detail }: { label: string; value: ReactNode; detail?: ReactNode }) {
  return (
    <Box sx={{ display: 'grid', gridTemplateColumns: '84px 1fr', columnGap: 1, fontSize: 12.5, py: 0.25 }}>
      <Box sx={{ color: 'text.secondary' }}>{label}</Box>
      <Box sx={{ minWidth: 0 }}>
        {value}
        {detail && <Box sx={{ fontSize: 11.5, overflowWrap: 'anywhere' }}>{detail}</Box>}
      </Box>
    </Box>
  )
}

function diskTotal(vm: VirtualMachine): number {
  return (vm.disks ?? []).reduce((sum, disk) => sum + disk.size_gib, 0)
}

function firmwareLabel(vm: VirtualMachine): string {
  return vm.firmware === 'VM_FIRMWARE_BIOS' ? 'BIOS' : vm.firmware === 'VM_FIRMWARE_UEFI' ? 'UEFI' : 'Automatic'
}

function formatDate(value: string): string {
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? '—' : date.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })
}
