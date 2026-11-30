import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import {
  Alert,
  AlertTitle,
  Box,
  Button,
  ButtonGroup,
  Checkbox,
  Chip,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  FormControlLabel,
  IconButton,
  LinearProgress,
  MenuItem,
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
  ArrowDownwardRounded,
  ArrowUpwardRounded,
  CableRounded,
  CheckCircleRounded,
  DeleteOutlineRounded,
  ErrorOutlineRounded,
  LinkOffRounded,
  RefreshRounded,
  SettingsEthernetRounded,
  WarningAmberRounded,
} from '@mui/icons-material'
import { Link } from 'react-router-dom'

import {
  applyNetworkChange,
  confirmNetworkChange,
  getNetworkingStatus,
  revertNetworkChange,
  type NetworkChangeRequest,
  type NetworkDiagnostic,
  type NetworkingStatus,
  type PendingNetworkChange,
} from './api'
import { monoFont } from './theme'
import { Mono, PageHeader, StatusDot } from './ui'

export default function NetworkingPage({ refreshInterval }: { refreshInterval: number | null }) {
  const [status, setStatus] = useState<NetworkingStatus | null>(null)
  const [error, setError] = useState('')
  // Kept apart from error so a failed background refresh never replaces
  // an operation error the user has not dismissed.
  const [loadError, setLoadError] = useState('')
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState(false)
  const [createOpen, setCreateOpen] = useState(false)
  const [bridgeName, setBridgeName] = useState('')
  const [attachBridge, setAttachBridge] = useState('')
  const [attachInterface, setAttachInterface] = useState('')
  const [migrateAddresses, setMigrateAddresses] = useState(true)

  const refresh = useCallback(async (showLoading = false) => {
    if (showLoading) setLoading(true)
    try {
      setStatus(await getNetworkingStatus())
      setLoadError('')
    } catch (requestError) {
      setLoadError(requestError instanceof Error ? requestError.message : 'Unable to inspect host networking')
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

  const apply = async (change: NetworkChangeRequest) => {
    setBusy(true)
    setError('')
    try {
      const pending = await applyNetworkChange(change)
      setStatus((current) => current ? { ...current, pending_change: pending } : current)
      setCreateOpen(false)
      setAttachBridge('')
      await refresh()
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : 'The network change failed')
    } finally {
      setBusy(false)
    }
  }

  const restoreMissingBridge = async (bridgeName: string) => {
    setBusy(true)
    setError('')
    try {
      // A restored bridge has no members or addresses, so it cannot interrupt
      // the current connection. Confirm it immediately instead of requiring
      // the generic rollback flow.
      const pending = await applyNetworkChange({ type: 'NETWORK_CHANGE_TYPE_CREATE_BRIDGE', bridge_name: bridgeName })
      setStatus(await confirmNetworkChange(pending.id))
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : `Unable to restore bridge ${bridgeName}`)
    } finally {
      setBusy(false)
    }
  }

  const confirm = async (pending: PendingNetworkChange) => {
    setBusy(true)
    try {
      setStatus(await confirmNetworkChange(pending.id))
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : 'Unable to confirm the network change')
    } finally {
      setBusy(false)
    }
  }

  const revert = async (pending: PendingNetworkChange) => {
    setBusy(true)
    try {
      setStatus(await revertNetworkChange(pending.id))
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : 'Unable to revert the network change')
    } finally {
      setBusy(false)
    }
  }

  const bridges = status?.bridges ?? []
  const interfaces = status?.interfaces ?? []
  const attachableInterfaces = interfaces.filter((networkInterface) => networkInterface.can_attach)
  const mutationsDisabled = busy || Boolean(status?.pending_change) || !status?.can_manage

  return (
    <>
      <PageHeader
        title="Networking"
        context={status ? `${bridges.length} bridge${bridges.length === 1 ? '' : 's'} · ${interfaces.length} host interfaces` : undefined}
        actions={
          <>
            <Button startIcon={<RefreshRounded />} onClick={() => void refresh(true)} disabled={loading}>Refresh</Button>
            <Button variant="contained" color="primary" startIcon={<AddRounded />} onClick={() => setCreateOpen(true)} disabled={mutationsDisabled}>
              Create bridge
            </Button>
          </>
        }
      />
      {status && <IdentitySummary status={status} />}

      <Box sx={{ p: 2.5, display: 'flex', flexDirection: 'column', gap: 1.5 }}>
        {status?.pending_change && (
          <PendingChangeAlert pending={status.pending_change} busy={busy} onConfirm={confirm} onRevert={revert} />
        )}
        {error && <Alert severity="error" onClose={() => setError('')}>{error}</Alert>}
        {loadError && <Alert severity="warning">Unable to refresh host networking: {loadError}</Alert>}
        {status && !status.can_manage && (
          <Alert severity="warning">
            <AlertTitle>Read-only networking</AlertTitle>
            This backend lacks CAP_NET_ADMIN. Diagnostics are live, but bridge controls are disabled. The permission check under Backend diagnostics has the exact fix.
          </Alert>
        )}

        <SectionTitle>Linux bridges</SectionTitle>
        {bridges.length === 0 && !loading && (
          <Alert severity="info">
            No Linux bridges were detected. {status?.can_manage ? 'Create one here or configure one outside App Runner.' : 'Grant bridge modification permission or configure one outside App Runner.'}
          </Alert>
        )}
        {bridges.length > 0 && (
          <TableContainer sx={tableFrame}>
            <Table className="dense">
              <TableHead>
                <TableRow>
                  <TableCell>Bridge</TableCell>
                  <TableCell>State</TableCell>
                  <TableCell>Address</TableCell>
                  <TableCell>Members</TableCell>
                  <TableCell>Services</TableCell>
                  <TableCell>Guests</TableCell>
                  <TableCell align="right" />
                </TableRow>
              </TableHead>
              <TableBody>
                {bridges.map((bridge) => (
                  <BridgeRow
                    key={bridge.name}
                    bridge={bridge}
                    disabled={mutationsDisabled}
                    configurationDisabled={mutationsDisabled}
                    canAttach={attachableInterfaces.length > 0}
                    onApply={apply}
                    onRestore={() => void restoreMissingBridge(bridge.name)}
                    onAttach={() => {
                      setAttachBridge(bridge.name)
                      setAttachInterface(attachableInterfaces[0]?.name ?? '')
                    }}
                  />
                ))}
              </TableBody>
            </Table>
          </TableContainer>
        )}

        <SectionTitle>Host interfaces</SectionTitle>
        <TableContainer sx={tableFrame}>
          <Table className="dense">
            <TableHead><TableRow><TableCell>Interface</TableCell><TableCell>State</TableCell><TableCell>Master</TableCell><TableCell>Addresses</TableCell><TableCell>MAC</TableCell><TableCell align="right">MTU</TableCell></TableRow></TableHead>
            <TableBody>
              {interfaces.map((networkInterface) => (
                <TableRow key={networkInterface.name} hover>
                  <TableCell>
                    <Mono sx={{ fontWeight: 500 }}>{networkInterface.name}</Mono>
                    {networkInterface.is_bridge && <Box component="span" sx={{ color: 'text.secondary', fontSize: 12, ml: 1 }}>bridge</Box>}
                  </TableCell>
                  <TableCell><StatusDot tone={networkInterface.is_up ? 'ok' : 'off'} label={networkInterface.is_up ? 'Up' : 'Down'} /></TableCell>
                  <TableCell>{networkInterface.master ? <Mono>{networkInterface.master}</Mono> : <Muted>—</Muted>}</TableCell>
                  <TableCell>{(networkInterface.addresses ?? []).length ? <Mono>{(networkInterface.addresses ?? []).join(', ')}</Mono> : <Muted>—</Muted>}</TableCell>
                  <TableCell>{networkInterface.hardware_address ? <Mono muted>{networkInterface.hardware_address}</Mono> : <Muted>—</Muted>}</TableCell>
                  <TableCell align="right">{networkInterface.mtu}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </TableContainer>

        <SectionTitle>Backend diagnostics</SectionTitle>
        <DiagnosticTable diagnostics={status?.diagnostics ?? []} />
      </Box>

      <Dialog open={createOpen} onClose={() => setCreateOpen(false)} fullWidth maxWidth="xs">
        <DialogTitle>Create Linux bridge</DialogTitle>
        <DialogContent>
          <TextField fullWidth autoFocus label="Bridge name" value={bridgeName} onChange={(event) => setBridgeName(event.target.value)} helperText="1–15 letters, numbers, dots, underscores, or hyphens" sx={{ mt: 1 }} />
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setCreateOpen(false)}>Cancel</Button>
          <Button variant="contained" disabled={!bridgeName.trim() || busy} onClick={() => void apply({ type: 'NETWORK_CHANGE_TYPE_CREATE_BRIDGE', bridge_name: bridgeName.trim() })}>Create with rollback</Button>
        </DialogActions>
      </Dialog>

      <Dialog open={Boolean(attachBridge)} onClose={() => setAttachBridge('')} fullWidth maxWidth="sm">
        <DialogTitle>Attach interface to {attachBridge}</DialogTitle>
        <DialogContent>
          <Alert severity="warning" sx={{ mt: 1, mb: 2 }}>
            Attaching the interface carrying this browser's connection can interrupt connectivity. The backend will revert automatically unless you confirm within 15 seconds.
          </Alert>
          <TextField select fullWidth label="Host interface" value={attachInterface} onChange={(event) => setAttachInterface(event.target.value)}>
            {attachableInterfaces.map((networkInterface) => (
              <MenuItem key={networkInterface.name} value={networkInterface.name}>
                {networkInterface.name}{(networkInterface.addresses ?? []).length ? ` · ${(networkInterface.addresses ?? []).join(', ')}` : ''}
              </MenuItem>
            ))}
          </TextField>
          <FormControlLabel
            sx={{ mt: 1.5 }}
            control={<Checkbox checked={migrateAddresses} onChange={(event) => setMigrateAddresses(event.target.checked)} />}
            label="Move global IP addresses and non-kernel routes from the interface to the bridge"
          />
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setAttachBridge('')}>Cancel</Button>
          <Button
            variant="contained"
            disabled={!attachInterface || busy}
            onClick={() => void apply({
              type: 'NETWORK_CHANGE_TYPE_ATTACH_INTERFACE', bridge_name: attachBridge,
              interface_name: attachInterface, migrate_addresses: migrateAddresses,
            })}
          >
            Attach with rollback
          </Button>
        </DialogActions>
      </Dialog>
    </>
  )
}

function IdentitySummary({ status }: { status: NetworkingStatus }) {
  const groups = (status.user.groups ?? []).join(', ') || 'none reported'
  return (
    <Stack direction="row" spacing={2.5} sx={{ px: 2.5, py: 1.25, alignItems: 'center', flexWrap: 'wrap', rowGap: 1, borderBottom: 1, borderColor: 'divider', fontSize: 12.5 }}>
      <Box component="span"><Muted>Backend runs as</Muted> <Mono>{status.user.username}</Mono> <Muted>· UID {status.user.uid}</Muted></Box>
      <Tooltip title={`Groups: ${groups}`}><Box component="span" sx={{ color: 'text.secondary', cursor: 'default' }}>{(status.user.groups ?? []).length} groups</Box></Tooltip>
      <StatusDot tone={status.can_manage ? 'ok' : 'warn'} label={status.can_manage ? 'Can modify bridges' : 'Diagnostics only'} />
      <StatusDot tone={status.user.has_cap_net_admin ? 'ok' : 'off'} label={status.user.has_cap_net_admin ? 'CAP_NET_ADMIN' : 'No CAP_NET_ADMIN'} />
    </Stack>
  )
}

function SectionTitle({ children }: { children: string }) {
  return <Typography component="h2" sx={{ fontSize: 13, fontWeight: 600, mt: 1 }}>{children}</Typography>
}

function Muted({ children }: { children: ReactNode }) {
  return <Box component="span" sx={{ color: 'text.secondary' }}>{children}</Box>
}

const tableFrame = { border: 1, borderColor: 'divider', borderRadius: '8px' } as const

function ServiceChip({ label, running }: { label: string, running: boolean }) {
  return (
    <Tooltip title={`${label.toUpperCase()} ${running ? 'running' : 'enabled but not running'}`}>
      <Chip color={running ? 'success' : 'warning'} label={label} />
    </Tooltip>
  )
}

function BridgeRow({ bridge, disabled, configurationDisabled, canAttach, onApply, onRestore, onAttach }: {
  bridge: import('./api').NetworkBridge
  disabled: boolean
  configurationDisabled: boolean
  canAttach: boolean
  onApply: (change: NetworkChangeRequest) => Promise<void>
  onRestore: () => void
  onAttach: () => void
}) {
  const members = bridge.member_interfaces ?? []
  const workloads = bridge.workloads ?? []
  const dhcp = bridge.dhcp
  const issues = (bridge.diagnostics ?? []).filter((diagnostic) =>
    diagnostic.status === 'DIAGNOSTIC_STATUS_FAIL' || diagnostic.status === 'DIAGNOSTIC_STATUS_WARNING')
  const bridgeMissing = (bridge.diagnostics ?? []).some((diagnostic) => diagnostic.key === 'bridge_missing')
  const deleteBridge = () => {
    if (!window.confirm(`Delete bridge ${bridge.name}? The change will still require confirmation.`)) return
    void onApply({ type: 'NETWORK_CHANGE_TYPE_DELETE_BRIDGE', bridge_name: bridge.name })
  }

  const addresses = bridge.addresses ?? []
  return (
    <TableRow hover>
        <TableCell>
          <Tooltip title={`MTU ${bridge.mtu} · ${bridge.hardware_address || 'no hardware address'}`} placement="top-start">
            <span><Mono sx={{ fontWeight: 500 }}>{bridge.name}</Mono></span>
          </Tooltip>
          {bridge.description && <Box component="span" sx={{ color: 'text.secondary', fontSize: 12, ml: 1 }}>{bridge.description}</Box>}
        </TableCell>
        <TableCell>
          <Stack direction="row" spacing={0.75} sx={{ alignItems: 'center' }}>
            <StatusDot tone={bridge.is_up ? 'ok' : 'off'} label={bridge.is_up ? 'Up' : 'Down'} />
            {issues.map((diagnostic) => (
              <Tooltip key={diagnostic.key} title={diagnostic.detail}>
                <Chip color={diagnostic.status === 'DIAGNOSTIC_STATUS_FAIL' ? 'error' : 'warning'} label={diagnostic.label} />
              </Tooltip>
            ))}
            {!bridge.usable_by_qemu && issues.length === 0 && <Chip color="warning" label="Diagnostics required" />}
          </Stack>
        </TableCell>
        <TableCell>
          {addresses.length === 0 ? <Muted>—</Muted> : (
            <Tooltip title={addresses.length > 1 ? addresses.join(', ') : ''}>
              <span><Mono>{addresses[0]}</Mono>{addresses.length > 1 && <Muted> +{addresses.length - 1}</Muted>}</span>
            </Tooltip>
          )}
        </TableCell>
        <TableCell>
          {members.length === 0 && <Muted>None</Muted>}
          <Stack direction="row" spacing={0.75} sx={{ alignItems: 'center' }}>
            {members.map((member) => (
              <Stack key={member} direction="row" sx={{ alignItems: 'center' }}>
                <Mono>{member}</Mono>
                <Tooltip title={`Detach ${member}`}>
                  <span>
                    <IconButton
                      aria-label={`Detach ${member} from ${bridge.name}`}
                      disabled={disabled}
                      onClick={() => void onApply({ type: 'NETWORK_CHANGE_TYPE_DETACH_INTERFACE', bridge_name: bridge.name, interface_name: member })}
                      sx={{ p: 0.25, ml: 0.25, '& svg': { fontSize: 14 } }}
                    >
                      <LinkOffRounded />
                    </IconButton>
                  </span>
                </Tooltip>
              </Stack>
            ))}
          </Stack>
        </TableCell>
        <TableCell>
          {!dhcp?.enabled && !dhcp?.gateway_only && <Muted>None</Muted>}
          {(dhcp?.enabled || dhcp?.gateway_only) && (
            <Stack direction="row" spacing={0.5} sx={{ alignItems: 'center' }}>
              {dhcp.gateway_only
                ? <Tooltip title="App Runner assigns the gateway address; an external DHCP server serves this bridge"><Chip label="gateway only" /></Tooltip>
                : <ServiceChip label="dhcp" running={dhcp.running} />}
              {dhcp.nat_enabled && <ServiceChip label="nat" running={dhcp.nat_running} />}
              {dhcp.enabled && dhcp.dns_enabled && <ServiceChip label="dns" running={dhcp.dns_running} />}
              <Tooltip title={dhcp.gateway_only ? `Gateway ${dhcp.server_address}` : `${dhcp.active_leases} active lease${dhcp.active_leases === 1 ? '' : 's'}`}>
                <span><Mono muted sx={{ ml: 0.5, fontSize: 11.5 }}>{dhcp.cidr}</Mono></span>
              </Tooltip>
              {dhcp.last_error && <Tooltip title={dhcp.last_error}><ErrorOutlineRounded sx={{ fontSize: 15, color: 'error.main' }} /></Tooltip>}
            </Stack>
          )}
        </TableCell>
        <TableCell>
          {workloads.length === 0 && <Muted>None</Muted>}
          <Stack direction="row" sx={{ gap: 0.5, overflow: 'hidden' }}>
            {workloads.slice(0, 3).map((workload) => (
              <Chip
                key={`${workload.workload_type}-${workload.id}`}
                component={workload.workload_type === 'virtual_machine' ? Link : 'div'}
                to={workload.workload_type === 'virtual_machine' ? '/compute/virtual-machines' : undefined}
                clickable={workload.workload_type === 'virtual_machine'}
                color={workload.running ? 'success' : 'default'}
                label={workload.name}
                sx={{ fontFamily: monoFont, fontSize: 11 }}
              />
            ))}
            {workloads.length > 3 && (
              <Tooltip title={workloads.slice(3).map((workload) => workload.name).join(', ')}><Chip label={`+${workloads.length - 3}`} /></Tooltip>
            )}
          </Stack>
        </TableCell>
        <TableCell align="right" sx={{ whiteSpace: 'nowrap', '& .MuiButtonGroup-root .MuiButton-root': { minWidth: 30, px: 0.75 }, '& .MuiButtonGroup-root svg': { fontSize: 16 } }}>
          {bridgeMissing && (
            <Tooltip title={`Create the missing ${bridge.name} bridge on this host`}>
              <span>
                <Button variant="contained" color="primary" size="small" disabled={disabled} onClick={onRestore} sx={{ mr: 1 }}>
                  Restore bridge
                </Button>
              </span>
            </Tooltip>
          )}
          <ButtonGroup size="small" variant="outlined" color="inherit" aria-label={`Actions for bridge ${bridge.name}`}>
            <Button
              aria-label={`Bring ${bridge.name} ${bridge.is_up ? 'down' : 'up'}`}
              disabled={disabled}
              onClick={() => void onApply({ type: bridge.is_up ? 'NETWORK_CHANGE_TYPE_SET_BRIDGE_DOWN' : 'NETWORK_CHANGE_TYPE_SET_BRIDGE_UP', bridge_name: bridge.name })}
            >
              <Tooltip title={`Bring ${bridge.name} ${bridge.is_up ? 'down' : 'up'}`}><span>{bridge.is_up ? <ArrowDownwardRounded /> : <ArrowUpwardRounded />}</span></Tooltip>
            </Button>
            <Button aria-label={`Attach interface to ${bridge.name}`} disabled={disabled || !canAttach} onClick={onAttach}>
              <Tooltip title="Attach interface"><span><CableRounded /></span></Tooltip>
            </Button>
            <Button component={Link} to={`/configuration/networking/bridges/${encodeURIComponent(bridge.name)}`} aria-label={`Configure settings for ${bridge.name}`} disabled={configurationDisabled}>
              <Tooltip title="Settings"><span><SettingsEthernetRounded /></span></Tooltip>
            </Button>
            <Button aria-label={`Delete bridge ${bridge.name}`} color="error" disabled={disabled || members.length > 0 || workloads.length > 0 || dhcp?.enabled || dhcp?.gateway_only} onClick={deleteBridge}>
              <Tooltip title="Delete bridge"><span><DeleteOutlineRounded /></span></Tooltip>
            </Button>
          </ButtonGroup>
        </TableCell>
    </TableRow>
  )
}

function DiagnosticTable({ diagnostics }: { diagnostics: NetworkDiagnostic[] }) {
  if (diagnostics.length === 0) return <Typography color="text.secondary">No diagnostics reported.</Typography>

  return (
    <TableContainer sx={tableFrame}>
      <Table size="small" sx={{ '& td': { py: 1, height: 'auto' } }}>
        <TableHead>
          <TableRow>
            <TableCell>Status</TableCell>
            <TableCell>Check</TableCell>
            <TableCell>Diagnostic result</TableCell>
            <TableCell>Remediation</TableCell>
          </TableRow>
        </TableHead>
        <TableBody>
          {diagnostics.map((diagnostic) => {
            const presentation = diagnostic.status === 'DIAGNOSTIC_STATUS_FAIL'
              ? { color: 'error' as const, icon: <ErrorOutlineRounded />, label: 'Failed' }
              : diagnostic.status === 'DIAGNOSTIC_STATUS_WARNING'
                ? { color: 'warning' as const, icon: <WarningAmberRounded />, label: 'Warning' }
                : diagnostic.status === 'DIAGNOSTIC_STATUS_PASS'
                  ? { color: 'success' as const, icon: <CheckCircleRounded />, label: 'Passed' }
                  : { color: 'default' as const, icon: undefined, label: 'Unknown' }

            return (
              <TableRow key={diagnostic.key} hover>
                <TableCell sx={{ verticalAlign: 'top', whiteSpace: 'nowrap' }}>
                  <Chip size="small" color={presentation.color} icon={presentation.icon} label={presentation.label} />
                </TableCell>
                <TableCell sx={{ verticalAlign: 'top', fontWeight: 500, whiteSpace: 'nowrap' }}>{diagnostic.label}</TableCell>
                <TableCell sx={{ verticalAlign: 'top' }}><DiagnosticText text={diagnostic.detail} /></TableCell>
                <TableCell sx={{ verticalAlign: 'top' }}>
                  {diagnostic.remediation ? <DiagnosticText text={diagnostic.remediation} /> : <Typography component="span" color="text.secondary">—</Typography>}
                </TableCell>
              </TableRow>
            )
          })}
        </TableBody>
      </Table>
    </TableContainer>
  )
}

function DiagnosticText({ text }: { text: string }) {
  const segments = splitDiagnosticText(text)
  return (
    <Stack spacing={0.75}>
      {segments.map((segment, index) => {
        if (segment.terminal) {
          return (
            <Box
              key={`${index}-${segment.text}`}
              component="pre"
              aria-label="Terminal command"
              sx={{
                m: 0,
                px: 1,
                py: 0.75,
                borderRadius: 1,
                bgcolor: 'background.default',
                border: 1,
                borderColor: 'divider',
                color: 'text.primary',
                fontFamily: monoFont,
                fontSize: '0.78rem',
                lineHeight: 1.5,
                overflowX: 'auto',
                whiteSpace: 'pre-wrap',
              }}
            >
              {segment.text}
            </Box>
          )
        }
        return <Typography key={`${index}-${segment.text}`} variant="body2">{formatInlineCode(segment.text)}</Typography>
      })}
    </Stack>
  )
}

function splitDiagnosticText(text: string): Array<{ text: string; terminal: boolean }> {
  const segments: Array<{ text: string; terminal: boolean }> = []
  for (const rawLine of text.split('\n')) {
    const line = rawLine.trim()
    if (!line) continue
    if (line.startsWith('$ ') || line.startsWith('allow ') || line.startsWith('deny ')) {
      segments.push({ text: line, terminal: true })
      continue
    }

    // Older backends returned this shell command inline after the remediation prose.
    const commandIndex = line.indexOf('sudo setcap ')
    if (commandIndex >= 0) {
      const prose = line.slice(0, commandIndex).trimEnd()
      if (prose) segments.push({ text: prose, terminal: false })
      segments.push({ text: `$ ${line.slice(commandIndex).replace(/\.$/, '')}`, terminal: true })
      continue
    }
    segments.push({ text: line, terminal: false })
  }
  return segments
}

function formatInlineCode(text: string) {
  const normalized = text.replace(/'((?:allow|deny)\s+[^']+)'/g, '`$1`')
  const codePattern = /(`[^`]+`|(?:\.{0,2}\/|\/)(?:[\w.-]+\/)*[\w.-]+|\bCAP_NET_(?:ADMIN|BIND_SERVICE|RAW)\b|\b(?:executable|setuid|file-capabilities)=(?:true|false)\b|\b[\w.-]+:[\w.-]+\b|\b0?[0-7]{3,4}\b)/g
  return normalized.split(codePattern).filter(Boolean).map((part, index) => {
    const explicitlyMarked = part.startsWith('`') && part.endsWith('`')
    if (explicitlyMarked || codePattern.test(part)) {
      codePattern.lastIndex = 0
      return (
        <Box
          key={`${index}-${part}`}
          component="code"
          sx={{ px: 0.5, py: 0.125, borderRadius: 0.75, bgcolor: 'action.hover', fontFamily: monoFont, fontSize: '0.9em' }}
        >
          {explicitlyMarked ? part.slice(1, -1) : part}
        </Box>
      )
    }
    codePattern.lastIndex = 0
    return part
  })
}

function PendingChangeAlert({ pending, busy, onConfirm, onRevert }: {
  pending: PendingNetworkChange
  busy: boolean
  onConfirm: (pending: PendingNetworkChange) => Promise<void>
  onRevert: (pending: PendingNetworkChange) => Promise<void>
}) {
  const [now, setNow] = useState(Date.now())
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 200)
    return () => window.clearInterval(timer)
  }, [])
  const remaining = useMemo(() => Math.max(0, Math.ceil((Date.parse(pending.expires_at) - now) / 1000)), [now, pending.expires_at])
  const progress = Math.max(0, Math.min(100, (remaining / 15) * 100))

  return (
    <Alert
      severity="warning"
      icon={<WarningAmberRounded />}
      action={
        <Stack direction="row" spacing={1}>
          <Button color="primary" variant="contained" disabled={busy || remaining === 0} onClick={() => void onConfirm(pending)}>Keep changes</Button>
          <Button color="inherit" disabled={busy} onClick={() => void onRevert(pending)}>Revert now</Button>
        </Stack>
      }
    >
      <AlertTitle>{pending.description}</AlertTitle>
      Backend rollback in {remaining} second{remaining === 1 ? '' : 's'} unless this browser confirms connectivity.
      <LinearProgress color="warning" variant="determinate" value={progress} sx={{ mt: 1, maxWidth: 420 }} />
    </Alert>
  )
}
