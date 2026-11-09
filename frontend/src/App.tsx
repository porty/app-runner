import { lazy, Suspense, type ReactNode } from 'react'
import {
  Box,
  Button,
  ButtonBase,
  Card,
  CardContent,
  CircularProgress,
  IconButton,
  MenuItem,
  Select,
  Stack,
  Tooltip,
  Typography,
} from '@mui/material'
import {
  AlbumOutlined,
  SdStorageOutlined,
  CloudQueueOutlined,
  CloudSyncOutlined,
  DarkModeOutlined,
  DnsOutlined,
  GridViewOutlined,
  Inventory2Outlined,
  LanOutlined,
  LightModeOutlined,
  StorageOutlined,
  TuneOutlined,
} from '@mui/icons-material'
import { Navigate, NavLink, Route, Routes, useLocation } from 'react-router-dom'

import CloudInitPage from './CloudInitPage'
import BridgeSettingsPage from './BridgeSettingsPage'
import CreateVirtualMachinePage from './CreateVirtualMachinePage'
import HostWarnings from './HostWarnings'
import NetworkingPage from './NetworkingPage'
import StoragePage from './StoragePage'
import VirtualMachineSettingsPage from './VirtualMachineSettingsPage'
import VirtualMachinesPage from './VirtualMachinesPage'
import { refreshIntervals, type RefreshSpeed } from './refreshSettings'
import { PageHeader } from './ui'

const ConsolePage = lazy(() => import('./ConsolePage'))

const sidebarWidth = 232

interface AppProps {
  mode: 'light' | 'dark'
  onToggleMode: () => void
  refreshSpeed: RefreshSpeed
  onRefreshSpeedChange: (speed: RefreshSpeed) => void
}

interface NavigationItem {
  label: string
  path: string
  icon: ReactNode
  disabled?: boolean
  children?: NavigationItem[]
}

const navigation: Array<{ label?: string; items: NavigationItem[] }> = [
  { items: [{ label: 'Overview', path: '/', icon: <GridViewOutlined /> }] },
  {
    label: 'Compute',
    items: [
      { label: 'Virtual machines', path: '/compute/virtual-machines', icon: <DnsOutlined /> },
      { label: 'Containers', path: '/compute/containers', icon: <Inventory2Outlined />, disabled: true },
    ],
  },
  {
    label: 'Infrastructure',
    items: [
      { label: 'Networking', path: '/configuration/networking', icon: <LanOutlined /> },
      {
        label: 'Storage',
        path: '/configuration/storage',
        icon: <StorageOutlined />,
        children: [
          { label: 'ISO images', path: '/configuration/storage/iso', icon: <AlbumOutlined /> },
          { label: 'Disk images', path: '/configuration/storage/disks', icon: <SdStorageOutlined /> },
        ],
      },
      { label: 'Cloud-init templates', path: '/configuration/cloud-init', icon: <CloudSyncOutlined /> },
      { label: 'Preferences', path: '/configuration/preferences', icon: <TuneOutlined />, disabled: true },
    ],
  },
]

function isActive(pathname: string, path: string) {
  return path === '/' ? pathname === '/' : pathname === path || pathname.startsWith(`${path}/`)
}

function NavItem({ item, nested }: { item: NavigationItem; nested?: boolean }) {
  const location = useLocation()
  if (item.children) {
    return (
      <>
        <Box sx={(theme) => ({ height: 32, px: 1.25, gap: 1.25, display: 'flex', alignItems: 'center', fontSize: 13, color: theme.tokens.muted, '& svg': { fontSize: 17, color: theme.tokens.faint } })}>
          {item.icon}
          <span>{item.label}</span>
        </Box>
        {item.children.map((child) => <NavItem key={child.path} item={child} nested />)}
      </>
    )
  }
  const active = isActive(location.pathname, item.path)
  return (
    <ButtonBase
      component={NavLink}
      to={item.path}
      disabled={item.disabled}
      aria-current={active ? 'page' : undefined}
      sx={(theme) => ({
        height: 32,
        width: '100%',
        pl: nested ? '38px' : 1.25,
        pr: 1.25,
        gap: 1.25,
        justifyContent: 'flex-start',
        borderRadius: '6px',
        fontSize: 13,
        fontFamily: 'inherit',
        color: active ? theme.tokens.text : theme.tokens.muted,
        background: active ? theme.tokens.panel : 'transparent',
        boxShadow: active ? `inset 0 0 0 1px ${theme.tokens.border}` : 'none',
        '& svg': { fontSize: 17, color: active ? theme.tokens.accent : theme.tokens.faint, display: nested ? 'none' : 'block' },
        '&:hover': { color: theme.tokens.text, background: active ? theme.tokens.panel : theme.tokens.hover },
        '&.Mui-disabled': { opacity: 0.45 },
      })}
    >
      {item.icon}
      <Box component="span" sx={{ flex: 1, textAlign: 'left' }}>{item.label}</Box>
      {item.disabled && <Box component="span" sx={{ fontSize: 11, color: 'text.disabled' }}>Later</Box>}
    </ButtonBase>
  )
}

function Sidebar({ mode, onToggleMode, refreshSpeed, onRefreshSpeedChange }: AppProps) {
  return (
    <Box
      component="nav"
      sx={{
        width: { xs: '100%', md: sidebarWidth },
        flexShrink: 0,
        display: 'flex',
        flexDirection: 'column',
        py: 1,
        px: 0.5,
        position: { md: 'sticky' },
        top: { md: 8 },
        height: { md: 'calc(100vh - 16px)' },
      }}
    >
      <Stack direction="row" spacing={1.25} sx={{ alignItems: 'center', px: 1, height: 40, mb: 1.5 }}>
        <Box
          sx={(theme) => ({
            width: 26,
            height: 26,
            borderRadius: '6px',
            display: 'grid',
            placeItems: 'center',
            fontSize: 11,
            fontWeight: 700,
            color: theme.tokens.accent,
            background: theme.palette.mode === 'dark' ? '#252A3D' : '#E3E9FF',
          })}
        >
          AR
        </Box>
        <Box sx={{ minWidth: 0 }}>
          <Typography sx={{ fontSize: 13, fontWeight: 600, lineHeight: 1.2 }}>App Runner</Typography>
          <Typography sx={{ fontSize: 11.5, color: 'text.secondary', lineHeight: 1.3 }} noWrap>{window.location.hostname}</Typography>
        </Box>
      </Stack>
      <Box sx={{ display: 'flex', flexDirection: { xs: 'row', md: 'column' }, flexWrap: 'wrap', gap: 0.25 }}>
        {navigation.map((group, index) => (
          <Box key={group.label ?? index} sx={{ width: { md: '100%' }, mb: { md: 1.5 } }}>
            {group.label && (
              <Typography sx={{ fontSize: 11.5, color: 'text.secondary', px: 1.25, mb: 0.5, display: { xs: 'none', md: 'block' } }}>{group.label}</Typography>
            )}
            {group.items.map((item) => <NavItem key={item.path} item={item} />)}
          </Box>
        ))}
      </Box>
      <Stack direction="row" spacing={0.75} sx={{ mt: 'auto', px: 0.5, pt: 1, alignItems: 'center' }}>
        <Tooltip title="Automatic update speed">
          <Select
            size="small"
            value={refreshSpeed}
            onChange={(event) => onRefreshSpeedChange(event.target.value as RefreshSpeed)}
            inputProps={{ 'aria-label': 'Automatic update speed' }}
            sx={{ flex: 1, height: 28, fontSize: 12 }}
          >
            <MenuItem value="pause">⏸️ Paused</MenuItem>
            <MenuItem value="turtle">🐢 Turtle</MenuItem>
            <MenuItem value="llama">🦙 Llama</MenuItem>
            <MenuItem value="cheetah">🐆 Cheetah</MenuItem>
          </Select>
        </Tooltip>
        <Tooltip title={`Use ${mode === 'dark' ? 'light' : 'dark'} mode`}>
          <IconButton onClick={onToggleMode} aria-label={`Use ${mode === 'dark' ? 'light' : 'dark'} mode`}>
            {mode === 'dark' ? <LightModeOutlined /> : <DarkModeOutlined />}
          </IconButton>
        </Tooltip>
      </Stack>
    </Box>
  )
}

function Overview() {
  const destinations = [
    { label: 'Virtual machines', description: 'Create, start and manage QEMU/KVM guests.', path: '/compute/virtual-machines', icon: <DnsOutlined /> },
    { label: 'Networking', description: 'Bridges, diagnostics and managed DHCP, NAT and DNS.', path: '/configuration/networking', icon: <LanOutlined /> },
    { label: 'Storage', description: 'Installer ISOs, cloud images and guest disks.', path: '/configuration/storage/iso', icon: <StorageOutlined /> },
    { label: 'Cloud-init templates', description: 'Reusable first-boot user data.', path: '/configuration/cloud-init', icon: <CloudSyncOutlined /> },
  ]

  return (
    <>
      <PageHeader title="Overview" />
      <Box sx={{ p: 2.5, display: 'grid', gap: 1.5, gridTemplateColumns: { xs: '1fr', md: 'repeat(2, minmax(0, 1fr))', xl: 'repeat(4, minmax(0, 1fr))' } }}>
        {destinations.map((destination) => (
          <Card key={destination.path}>
            <CardContent>
              <Stack direction="row" spacing={1} sx={{ alignItems: 'center', mb: 0.75, '& svg': { fontSize: 17, color: 'primary.main' } }}>
                {destination.icon}
                <Typography sx={{ fontSize: 13, fontWeight: 600 }}>{destination.label}</Typography>
              </Stack>
              <Typography variant="body2" color="text.secondary" sx={{ mb: 1.5 }}>{destination.description}</Typography>
              <Button component={NavLink} to={destination.path}>Open</Button>
            </CardContent>
          </Card>
        ))}
      </Box>
    </>
  )
}

function PlaceholderPage({ title, description }: { title: string; description: string }) {
  return (
    <>
      <PageHeader title={title} context={description} />
      <Box sx={{ minHeight: 240, display: 'grid', placeItems: 'center', textAlign: 'center', color: 'text.secondary' }}>
        <Box>
          <CloudQueueOutlined sx={{ fontSize: 28, color: 'text.disabled' }} />
          <Typography sx={{ fontSize: 13, color: 'text.primary', mt: 1 }}>Not available yet</Typography>
          <Typography variant="body2" color="text.secondary">This page will gain controls as the backend grows.</Typography>
        </Box>
      </Box>
    </>
  )
}

// Pages that have not moved to the panel layout yet keep their own headings,
// so give them the padding they used to get from the old shell.
function Padded({ children }: { children: ReactNode }) {
  return <Box sx={{ p: { xs: 2, md: 3 }, maxWidth: 1280 }}>{children}</Box>
}

const loading = <Box sx={{ minHeight: 320, display: 'grid', placeItems: 'center' }}><CircularProgress size={22} /></Box>

export default function App(props: AppProps) {
  const refreshInterval = refreshIntervals[props.refreshSpeed]

  return (
    <Box sx={{ display: 'flex', flexDirection: { xs: 'column', md: 'row' }, gap: 1, p: 1, minHeight: '100vh' }}>
      <Sidebar {...props} />
      <Box
        component="main"
        sx={(theme) => ({
          flex: 1,
          minWidth: 0,
          display: 'flex',
          flexDirection: 'column',
          background: theme.tokens.panel,
          border: `1px solid ${theme.tokens.border}`,
          borderRadius: '10px',
          overflow: 'hidden',
          minHeight: { md: 'calc(100vh - 16px)' },
        })}
      >
        <HostWarnings />
        <Routes>
          <Route path="/" element={<Overview />} />
          <Route path="/compute/virtual-machines" element={<VirtualMachinesPage refreshInterval={refreshInterval} />} />
          <Route path="/compute/virtual-machines/new" element={<Padded><CreateVirtualMachinePage /></Padded>} />
          <Route path="/compute/virtual-machines/:id/settings" element={<Padded><VirtualMachineSettingsPage /></Padded>} />
          <Route path="/compute/virtual-machines/:id/console" element={<Padded><Suspense fallback={loading}><ConsolePage /></Suspense></Padded>} />
          <Route path="/compute/containers" element={<PlaceholderPage title="Containers" description="Docker, Podman and system containers" />} />
          <Route path="/configuration/storage" element={<Navigate to="/configuration/storage/iso" replace />} />
          <Route path="/configuration/storage/iso" element={<StoragePage key="iso" root="iso" />} />
          <Route path="/configuration/storage/disks" element={<StoragePage key="disk" root="disk" />} />
          <Route path="/configuration/cloud-init" element={<Padded><CloudInitPage /></Padded>} />
          <Route path="/configuration/networking" element={<NetworkingPage refreshInterval={refreshInterval} />} />
          <Route path="/configuration/networking/bridges/:bridgeName" element={<Padded><BridgeSettingsPage refreshInterval={refreshInterval} /></Padded>} />
          <Route path="/configuration/preferences" element={<PlaceholderPage title="Preferences" description="Tune the App Runner experience" />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
      </Box>
    </Box>
  )
}
